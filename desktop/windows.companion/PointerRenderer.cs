using System.Drawing.Drawing2D;
using System.Drawing.Text;

namespace Cage.Companion;

public enum PointerColor { Violet, Blue, Aqua, Coral }

internal enum EffectKind { Click, RightClick, MiddleClick, Press, Release, DragStart, Scroll }

/// <summary>Draws Claude's pointer and its effects. Sizes in the code are logical pixels times the monitor's scale.</summary>
internal static class PointerRenderer
{
    public static (Color From, Color To) Colors(PointerColor color) => color switch
    {
        PointerColor.Blue => (Color.FromArgb(0x3B, 0x9B, 0xFF), Color.FromArgb(0x2F, 0x6B, 0xF2)),
        PointerColor.Aqua => (Color.FromArgb(0x2C, 0xC9, 0xDC), Color.FromArgb(0x1F, 0x8F, 0xD6)),
        PointerColor.Coral => (Color.FromArgb(0xFF, 0x8A, 0x5C), Color.FromArgb(0xE8, 0x4F, 0x7A)),
        _ => (Color.FromArgb(0x4F, 0x8D, 0xFF), Color.FromArgb(0x93, 0x5C, 0xFF)),
    };

    private static readonly Color RightColor = Color.FromArgb(0xFF, 0x9A, 0x2E), MiddleColor = Color.FromArgb(0x1F, 0xC2, 0xB0);

    // Tip first, in units of the pointer's size.
    private static readonly PointF[] Arrow = [new(0, 0), new(0.34f, 0.95f), new(0.49f, 0.55f), new(0.89f, 0.40f)];

    /// <summary>Where things go around the tip, relative to it.</summary>
    internal sealed record Layout(Rectangle Window, RectangleF Label);

    public static Layout Measure(double size, double scale, string? label, bool left, bool up)
    {
        var s = (float)(size * scale);
        var k = (float)scale;
        var margin = 7 * k;
        var body = RectangleF.FromLTRB(-margin, -margin, s * 0.9f + margin, s + margin);
        var tag = RectangleF.Empty;
        if (!string.IsNullOrEmpty(label))
        {
            using var font = LabelFont(k);
            var text = TextRenderer.MeasureText(label, font, new Size(1000, 100), TextFormatFlags.NoPadding | TextFormatFlags.SingleLine);
            float w = text.Width + 14 * k, h = text.Height + 5 * k;
            tag = new RectangleF(left ? -w - 2 * k : s * 0.62f, up ? -h - 3 * k : s * 0.86f, w, h);
            body = RectangleF.Union(body, RectangleF.Inflate(tag, margin, margin));
        }
        return new Layout(Rectangle.FromLTRB((int)Math.Floor(body.Left), (int)Math.Floor(body.Top), (int)Math.Ceiling(body.Right), (int)Math.Ceiling(body.Bottom)), tag);
    }

    private static Font LabelFont(float k) => new("Microsoft YaHei UI", 11.5f * k, FontStyle.Bold, GraphicsUnit.Pixel);

    private static Graphics Prepare(Bitmap bitmap)
    {
        var g = Graphics.FromImage(bitmap);
        g.SmoothingMode = SmoothingMode.AntiAlias;
        g.PixelOffsetMode = PixelOffsetMode.Half;
        g.TextRenderingHint = TextRenderingHint.AntiAliasGridFit;
        return g;
    }

    /// <summary>The arrow and its name tag. The outline's outermost point is the tip.</summary>
    public static void DrawPointer(Bitmap bitmap, Layout layout, double size, double scale, PointerColor color, string? label, bool pressed)
    {
        using var g = Prepare(bitmap);
        var k = (float)scale;
        var s = (float)(size * scale);
        var stroke = 1.8f * k;
        // Half a pixel to the middle of the target pixel, and the outline's own reach.
        var inset = stroke / 2 * 0.7071f + 0.5f;
        g.TranslateTransform(-layout.Window.Left + inset, -layout.Window.Top + inset);
        var (from, to) = Colors(color);
        using var path = new GraphicsPath();
        path.AddPolygon(Arrow.Select(p => new PointF(p.X * s, p.Y * s)).ToArray());
        for (var i = 4; i >= 1; i--) // soft shadow
        {
            using var shadow = new Pen(Color.FromArgb(13, 12, 18, 48), stroke + i * 1.7f * k) { LineJoin = LineJoin.Round };
            var state = g.Save();
            g.TranslateTransform(0.6f * k, 1.5f * k);
            g.DrawPath(shadow, path);
            g.Restore(state);
        }
        using (var fill = new LinearGradientBrush(new RectangleF(-1, -1, s + 2, s + 2), pressed ? ControlPaint.Light(from, 0.5f) : from, to, 50f)) g.FillPath(fill, path);
        using (var outline = new Pen(Color.White, stroke) { LineJoin = LineJoin.Round }) g.DrawPath(outline, path);
        if (layout.Label.Width <= 0 || string.IsNullOrEmpty(label)) return;
        g.TranslateTransform(-inset, -inset);
        var tag = layout.Label;
        for (var i = 3; i >= 1; i--)
        {
            using var shadow = new SolidBrush(Color.FromArgb(14, 12, 18, 48));
            using var around = Rounded(RectangleF.Inflate(new RectangleF(tag.X, tag.Y + 1.2f * k, tag.Width, tag.Height), i * k, i * k), tag.Height / 2 + i * k);
            g.FillPath(shadow, around);
        }
        using var pill = Rounded(tag, tag.Height / 2);
        using (var fill = new LinearGradientBrush(RectangleF.Inflate(tag, 1, 1), from, to, 0f)) g.FillPath(fill, pill);
        using (var edge = new Pen(Color.FromArgb(150, 255, 255, 255), k)) g.DrawPath(edge, pill);
        using var font = LabelFont(k);
        using var format = new StringFormat(StringFormat.GenericTypographic) { Alignment = StringAlignment.Center, LineAlignment = StringAlignment.Center, FormatFlags = StringFormatFlags.NoWrap };
        g.DrawString(label, font, Brushes.White, tag, format);
    }

    private static GraphicsPath Rounded(RectangleF r, float radius)
    {
        var d = Math.Min(radius * 2, Math.Min(r.Width, r.Height));
        var path = new GraphicsPath();
        path.AddArc(r.X, r.Y, d, d, 180, 90);
        path.AddArc(r.Right - d, r.Y, d, d, 270, 90);
        path.AddArc(r.Right - d, r.Bottom - d, d, d, 0, 90);
        path.AddArc(r.X, r.Bottom - d, d, d, 90, 90);
        path.CloseFigure();
        return path;
    }

    /// <summary>Half the side of an effect's window, in logical pixels.</summary>
    public const int EffectReach = 46;

    /// <summary>One frame of an effect centred in the bitmap. t runs from 0 to 1.</summary>
    public static void DrawEffect(Bitmap bitmap, EffectKind kind, double t, double scale, PointerColor color, int down, int right)
    {
        using var g = Prepare(bitmap);
        var k = (float)scale;
        var c = new PointF(bitmap.Width / 2f, bitmap.Height / 2f);
        var (blue, violet) = Colors(color);
        var main = kind switch { EffectKind.RightClick => RightColor, EffectKind.MiddleClick => MiddleColor, _ => violet };
        var second = kind switch { EffectKind.RightClick => Color.FromArgb(0xFF, 0x6B, 0x4A), EffectKind.MiddleClick => blue, _ => blue };
        var ease = (float)(1 - Math.Pow(1 - t, 3));
        var fade = (float)(1 - t);
        switch (kind)
        {
            case EffectKind.Scroll:
            {
                var vertical = down != 0;
                var sign = vertical ? Math.Sign(down) : Math.Sign(right);
                for (var i = 0; i < 3; i++)
                {
                    var local = (float)Math.Clamp(t * 1.8 - i * 0.22, 0, 1);
                    var a = (float)Math.Sin(local * Math.PI);
                    if (a <= 0.01f) continue;
                    var offset = (10 + i * 9 + local * 5) * k * sign;
                    var p = vertical ? new PointF(c.X, c.Y + offset) : new PointF(c.X + offset, c.Y);
                    var w = 8 * k;
                    var h = 5 * k * sign;
                    PointF[] chevron = vertical ? [new(p.X - w, p.Y - h), p, new(p.X + w, p.Y - h)] : [new(p.X - h, p.Y - w), p, new(p.X - h, p.Y + w)];
                    Stroke(g, chevron, main, a, k);
                }
                break;
            }
            case EffectKind.Press or EffectKind.DragStart:
            {
                // Stays while the button is down: t only breathes.
                var pulse = (float)(0.5 + 0.5 * Math.Sin(t * Math.PI * 2));
                Ring(g, c, (kind == EffectKind.Press ? 11 + 2 * pulse : 9) * k, 2.4f * k, main, 0.9f, k);
                Dot(g, c, 4.5f * k, second, 0.95f);
                break;
            }
            default:
            {
                var reach = (kind == EffectKind.Release ? 26 : 36) * k;
                var radius = 6 * k + (reach - 6 * k) * ease;
                using (var wash = new SolidBrush(Alpha(main, 0.20f * fade))) g.FillEllipse(wash, c.X - radius, c.Y - radius, radius * 2, radius * 2);
                Ring(g, c, radius, (3.4f - 1.6f * ease) * k, main, fade, k);
                if (kind == EffectKind.RightClick) Ring(g, c, radius * 0.62f, 1.8f * k, second, fade * 0.9f, k); // told apart without colour
                if (kind == EffectKind.MiddleClick) Dot(g, c, radius * 0.4f, second, fade * 0.5f);
                var flash = (float)Math.Clamp(1 - t * 1.6, 0, 1); // the centre lights up first
                if (flash > 0) Dot(g, c, (5 + 4 * ease) * k, second, flash);
                break;
            }
        }
    }

    private static Color Alpha(Color c, float a) => Color.FromArgb((int)Math.Clamp(a * 255, 0, 255), c);

    private static void Ring(Graphics g, PointF c, float radius, float width, Color color, float a, float k)
    {
        using var halo = new Pen(Color.FromArgb((int)(150 * a), 255, 255, 255), width + 2 * k); // seen on dark and on coloured ground
        g.DrawEllipse(halo, c.X - radius, c.Y - radius, radius * 2, radius * 2);
        using var pen = new Pen(Alpha(color, a), width);
        g.DrawEllipse(pen, c.X - radius, c.Y - radius, radius * 2, radius * 2);
    }

    private static void Dot(Graphics g, PointF c, float radius, Color color, float a)
    {
        using var brush = new SolidBrush(Alpha(color, a));
        g.FillEllipse(brush, c.X - radius, c.Y - radius, radius * 2, radius * 2);
        using var core = new SolidBrush(Color.FromArgb((int)(220 * a), 255, 255, 255));
        g.FillEllipse(core, c.X - radius * 0.42f, c.Y - radius * 0.42f, radius * 0.84f, radius * 0.84f);
    }

    private static void Stroke(Graphics g, PointF[] points, Color color, float a, float k)
    {
        using var halo = new Pen(Color.FromArgb((int)(190 * a), 255, 255, 255), 5.6f * k) { LineJoin = LineJoin.Round, StartCap = LineCap.Round, EndCap = LineCap.Round };
        g.DrawLines(halo, points);
        using var pen = new Pen(Alpha(color, a), 3.2f * k) { LineJoin = LineJoin.Round, StartCap = LineCap.Round, EndCap = LineCap.Round };
        g.DrawLines(pen, points);
    }

    /// <summary>The short tail behind a moving pointer. Points are relative to the bitmap, oldest first.</summary>
    public static void DrawTail(Bitmap bitmap, IReadOnlyList<PointF> points, double scale, PointerColor color)
    {
        using var g = Prepare(bitmap);
        var (blue, violet) = Colors(color);
        for (var i = 1; i < points.Count; i++)
        {
            var u = i / (float)(points.Count - 1);
            var mix = Color.FromArgb((int)(violet.R + (blue.R - violet.R) * u), (int)(violet.G + (blue.G - violet.G) * u), (int)(violet.B + (blue.B - violet.B) * u));
            using var pen = new Pen(Alpha(mix, 0.55f * u * u), (float)((1 + 4.5 * u) * scale)) { StartCap = LineCap.Round, EndCap = LineCap.Round };
            g.DrawLine(pen, points[i - 1], points[i]);
        }
    }

    /// <summary>One piece of a drag's line.</summary>
    public static void DrawSegment(Bitmap bitmap, PointF from, PointF to, double scale, PointerColor color)
    {
        using var g = Prepare(bitmap);
        Stroke(g, [from, to], Colors(color).To, 0.85f, (float)scale);
    }
}
