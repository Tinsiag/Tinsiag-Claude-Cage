using System.Drawing.Drawing2D;
using System.Drawing.Imaging;
using System.Runtime.InteropServices;

namespace Cage.Companion.Pets;

/// <summary>A decoded pet: every used cell as its own premultiplied bitmap, plus a cache at display size.</summary>
public sealed class PetSprite : IDisposable
{
    private readonly Dictionary<string, Bitmap[]> frames;
    private readonly Dictionary<string, PetAnimation> animations;
    private Dictionary<string, Bitmap[]>? scaled;
    private Size scaledSize;

    internal PetSprite(PetDefinition definition, int cellWidth, int cellHeight, Dictionary<string, PetAnimation> animations,
        Dictionary<string, Bitmap[]> frames, RectangleF content, IReadOnlyList<string> warnings)
    {
        Definition = definition;
        CellWidth = cellWidth;
        CellHeight = cellHeight;
        this.animations = animations;
        this.frames = frames;
        ContentBounds = content;
        Warnings = warnings;
    }

    public PetDefinition Definition { get; }
    public int CellWidth { get; }
    public int CellHeight { get; }
    /// <summary>The part of a cell any frame draws into, as fractions of the cell.</summary>
    public RectangleF ContentBounds { get; }
    public IReadOnlyList<string> Warnings { get; }
    public IReadOnlyDictionary<string, PetAnimation> Animations => animations;
    public double AspectRatio => (double)CellHeight / CellWidth;

    public PetAnimation Animation(string name) => animations.TryGetValue(name, out var a) ? a : animations[PetAnimations.Idle];

    public Bitmap Frame(string animation, int index)
    {
        var list = frames.TryGetValue(animation, out var f) ? f : frames[PetAnimations.Idle];
        return list[Math.Clamp(index, 0, list.Length - 1)];
    }

    /// <summary>The frame resampled to the display size, cached until the size changes.</summary>
    public Bitmap ScaledFrame(string animation, int index, Size size)
    {
        if (scaled == null || scaledSize != size)
        {
            DisposeScaled();
            scaled = [];
            scaledSize = size;
        }
        if (!frames.ContainsKey(animation)) animation = PetAnimations.Idle;
        if (!scaled.TryGetValue(animation, out var list))
        {
            list = frames[animation].Select(frame => Resample(frame, size)).ToArray();
            scaled[animation] = list;
        }
        return list[Math.Clamp(index, 0, list.Length - 1)];
    }

    internal static Bitmap Resample(Bitmap source, Size size)
    {
        var result = new Bitmap(size.Width, size.Height, PixelFormat.Format32bppPArgb);
        result.SetResolution(96, 96);
        using var g = Graphics.FromImage(result);
        g.CompositingMode = CompositingMode.SourceCopy;
        g.InterpolationMode = InterpolationMode.HighQualityBicubic;
        g.PixelOffsetMode = PixelOffsetMode.HighQuality;
        g.SmoothingMode = SmoothingMode.HighQuality;
        using var attributes = new ImageAttributes();
        // Sample beyond the edge as a mirror, not as black, so borders stay clean.
        attributes.SetWrapMode(WrapMode.TileFlipXY);
        g.DrawImage(source, new Rectangle(0, 0, size.Width, size.Height), 0, 0, source.Width, source.Height, GraphicsUnit.Pixel, attributes);
        return result;
    }

    private void DisposeScaled()
    {
        if (scaled == null) return;
        foreach (var list in scaled.Values) foreach (var bitmap in list) bitmap.Dispose();
        scaled = null;
    }

    public void Dispose()
    {
        DisposeScaled();
        foreach (var list in frames.Values) foreach (var bitmap in list) bitmap.Dispose();
        frames.Clear();
    }
}

/// <summary>Turns a checked pet folder into a PetSprite, decoding the sheet once.</summary>
public static class SpriteSheetLoader
{
    /// <summary>A cell counts as used when at least this many pixels are visible.</summary>
    internal const int UsedPixelThreshold = 24;

    public static PetSprite Load(PetDefinition definition)
    {
        var image = WicImage.Decode(definition.SpritesheetPath);
        return FromPixels(definition, image.Width, image.Height, image.Pbgra);
    }

    internal static PetSprite FromPixels(PetDefinition definition, int width, int height, byte[] pbgra)
    {
        if (width % CodexLayout.Columns != 0 || height % CodexLayout.Rows != 0)
            throw new InvalidDataException($"精灵图 {width}×{height} 不是 {CodexLayout.Columns} 列 {CodexLayout.Rows} 行的布局");
        var cellWidth = width / CodexLayout.Columns;
        var cellHeight = height / CodexLayout.Rows;
        if (cellWidth is < 32 or > 512 || cellHeight is < 32 or > 512)
            throw new InvalidDataException($"单帧 {cellWidth}×{cellHeight} 超出支持范围");
        if (Math.Abs((double)cellHeight / cellWidth - (double)CodexLayout.CellHeight / CodexLayout.CellWidth) > 0.2)
            throw new InvalidDataException($"单帧 {cellWidth}×{cellHeight} 的比例与 Codex 桌宠布局不符");

        var warnings = new List<string>();
        var animations = new Dictionary<string, PetAnimation>();
        var frames = new Dictionary<string, Bitmap[]>();
        int minX = cellWidth, minY = cellHeight, maxX = 0, maxY = 0;
        try
        {
            for (var row = 0; row < CodexLayout.Rows; row++)
            {
                var (name, expected) = CodexLayout.Specs[row];
                var used = 0;
                while (used < CodexLayout.Columns && CountVisible(pbgra, width, used * cellWidth, row * cellHeight, cellWidth, cellHeight) >= UsedPixelThreshold) used++;
                for (var extra = used; extra < CodexLayout.Columns; extra++)
                    if (extra >= expected && CountVisible(pbgra, width, extra * cellWidth, row * cellHeight, cellWidth, cellHeight) >= UsedPixelThreshold)
                    { warnings.Add($"{name} 第 {extra + 1} 格超出该动画的有效帧数，已忽略"); break; }
                if (used == 0)
                {
                    if (name == PetAnimations.Idle) throw new InvalidDataException("idle 动画没有可见的帧");
                    warnings.Add($"{name} 没有可见帧，改用 idle");
                    continue;
                }
                if (used < expected) warnings.Add($"{name} 只有 {used} 帧可见（标准为 {expected} 帧）");
                var count = Math.Min(used, expected);
                var duration = definition.FrameDurationsMs.TryGetValue(name, out var ms) ? ms : CodexLayout.DefaultFrameDurationsMs[name];
                animations[name] = new PetAnimation(name, row, count, duration);
                var list = new Bitmap[count];
                for (var column = 0; column < count; column++)
                {
                    list[column] = Crop(pbgra, width, column * cellWidth, row * cellHeight, cellWidth, cellHeight);
                    var b = VisibleBounds(pbgra, width, column * cellWidth, row * cellHeight, cellWidth, cellHeight);
                    if (b.Width > 0) { minX = Math.Min(minX, b.Left); minY = Math.Min(minY, b.Top); maxX = Math.Max(maxX, b.Right); maxY = Math.Max(maxY, b.Bottom); }
                }
                frames[name] = list;
            }
        }
        catch
        {
            foreach (var list in frames.Values) foreach (var bitmap in list) bitmap?.Dispose();
            throw;
        }
        var content = maxX > minX
            ? new RectangleF((float)minX / cellWidth, (float)minY / cellHeight, (float)(maxX - minX) / cellWidth, (float)(maxY - minY) / cellHeight)
            : new RectangleF(0, 0, 1, 1);
        return new PetSprite(definition, cellWidth, cellHeight, animations, frames, content, warnings);
    }

    internal static int CountVisible(byte[] pixels, int stride4, int x0, int y0, int w, int h)
    {
        var count = 0;
        for (var y = y0; y < y0 + h; y++)
        {
            var offset = (y * stride4 + x0) * 4 + 3;
            for (var x = 0; x < w; x++, offset += 4) if (pixels[offset] > 8) count++;
        }
        return count;
    }

    private static Rectangle VisibleBounds(byte[] pixels, int stride4, int x0, int y0, int w, int h)
    {
        int minX = w, minY = h, maxX = -1, maxY = -1;
        for (var y = 0; y < h; y++)
        {
            var offset = ((y0 + y) * stride4 + x0) * 4 + 3;
            for (var x = 0; x < w; x++, offset += 4)
                if (pixels[offset] > 8) { if (x < minX) minX = x; if (x > maxX) maxX = x; if (y < minY) minY = y; if (y > maxY) maxY = y; }
        }
        return maxX < 0 ? Rectangle.Empty : Rectangle.FromLTRB(minX, minY, maxX + 1, maxY + 1);
    }

    private static Bitmap Crop(byte[] pixels, int stride4, int x0, int y0, int w, int h)
    {
        var bitmap = new Bitmap(w, h, PixelFormat.Format32bppPArgb);
        bitmap.SetResolution(96, 96);
        var data = bitmap.LockBits(new Rectangle(0, 0, w, h), ImageLockMode.WriteOnly, PixelFormat.Format32bppPArgb);
        try
        {
            for (var y = 0; y < h; y++)
                Marshal.Copy(pixels, ((y0 + y) * stride4 + x0) * 4, data.Scan0 + y * data.Stride, w * 4);
        }
        finally { bitmap.UnlockBits(data); }
        return bitmap;
    }
}
