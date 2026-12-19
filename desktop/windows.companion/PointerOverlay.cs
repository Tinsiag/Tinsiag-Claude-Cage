namespace Cage.Companion;

/// <summary>
/// The windows Claude's pointer is drawn in: small, click-through, never
/// focused, and redrawn only when the picture changes. Moving the pointer
/// moves a window; it does not redraw one.
/// </summary>
internal sealed class PointerArrowWindow() : LayeredWindow(clickThrough: true)
{
    private string key = "";
    private Point offset;

    public void Show(PointF tip, Rectangle monitor, double size, double scale, PointerColor color, string? label, bool pressed, byte opacity)
    {
        // The tag goes to the lower right, and to the other side where it would be cut off.
        var probe = PointerRenderer.Measure(size, scale, label, false, false).Window;
        var left = !string.IsNullOrEmpty(label) && tip.X + probe.Right > monitor.Right;
        var up = !string.IsNullOrEmpty(label) && tip.Y + probe.Bottom > monitor.Bottom;
        var next = $"{size}|{scale}|{color}|{label}|{left}|{up}|{pressed}";
        int x = (int)Math.Round(tip.X), y = (int)Math.Round(tip.Y);
        if (Visible && next == key) { Place(x + offset.X, y + offset.Y, opacity); return; }
        key = next;
        var layout = PointerRenderer.Measure(size, scale, label, left, up);
        offset = layout.Window.Location;
        Surface.EnsureSize(layout.Window.Width, layout.Window.Height);
        Surface.Clear();
        PointerRenderer.DrawPointer(Surface.Bitmap!, layout, size, scale, color, label, pressed);
        Commit(x + offset.X, y + offset.Y, opacity);
    }
}

internal sealed class PointerEffectWindow() : LayeredWindow(clickThrough: true)
{
    public void Draw(EffectKind kind, double t, Point at, double scale, PointerColor color, double opacity, int down, int right)
    {
        var half = (int)Math.Ceiling(PointerRenderer.EffectReach * scale);
        Surface.EnsureSize(half * 2 + 1, half * 2 + 1); // odd: the target pixel is the middle one
        Surface.Clear();
        PointerRenderer.DrawEffect(Surface.Bitmap!, kind, t, scale, color, down, right);
        Commit(at.X - half, at.Y - half, (byte)Math.Round(255 * Math.Clamp(opacity, 0, 1)));
    }
}

internal sealed class PointerTailWindow() : LayeredWindow(clickThrough: true)
{
    internal const int Reach = 130;

    public void Draw(IReadOnlyList<PointF> points, double scale, PointerColor color, double opacity)
    {
        var half = (int)Math.Ceiling(Reach * scale);
        Surface.EnsureSize(half * 2, half * 2);
        Surface.Clear();
        var tip = points[^1];
        int left = (int)tip.X - half, top = (int)tip.Y - half;
        PointerRenderer.DrawTail(Surface.Bitmap!, points.Select(p => new PointF(p.X - left, p.Y - top)).ToList(), scale, color);
        Commit(left, top, (byte)Math.Round(255 * Math.Clamp(opacity, 0, 1)));
    }
}

/// <summary>One piece of a drag's line, drawn once. Pieces keep a line across a 4K screen from needing a window of that size.</summary>
internal sealed class PointerSegmentWindow() : LayeredWindow(clickThrough: true)
{
    public void Draw(PointF from, PointF to, double scale, PointerColor color, double opacity)
    {
        var margin = (float)(5 * scale);
        var left = (int)Math.Floor(Math.Min(from.X, to.X) - margin);
        var top = (int)Math.Floor(Math.Min(from.Y, to.Y) - margin);
        Surface.EnsureSize((int)Math.Ceiling(Math.Abs(from.X - to.X) + 2 * margin) + 1, (int)Math.Ceiling(Math.Abs(from.Y - to.Y) + 2 * margin) + 1);
        Surface.Clear();
        PointerRenderer.DrawSegment(Surface.Bitmap!, new PointF(from.X - left, from.Y - top), new PointF(to.X - left, to.Y - top), scale, color);
        Commit(left, top, (byte)Math.Round(255 * Math.Clamp(opacity, 0, 1)));
    }

    public void Fade(double opacity) => Place(Bounds.X, Bounds.Y, (byte)Math.Round(255 * Math.Clamp(opacity, 0, 1)));
}
