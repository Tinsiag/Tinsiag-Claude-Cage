namespace Cage.Companion;

/// <summary>How the glow looks at one moment.</summary>
public sealed record AmbientLook(
    Color A, Color B, Color C,
    double EdgeOpacity,   // the fine outer line, 0–1
    double GlowOpacity,   // the soft inner glow at its brightest, 0–1
    double BreatheDepth,  // 0 is steady
    double FlowRate)      // 0 is still; 1 is the configured flow period
{
    public static readonly Color Blue = Color.FromArgb(0xA8, 0xCE, 0xFF);
    public static readonly Color Lavender = Color.FromArgb(0xC9, 0xBC, 0xFF);
    public static readonly Color Aqua = Color.FromArgb(0xA9, 0xEC, 0xE8);

    public static AmbientLook For(AmbientMode mode) => mode switch
    {
        AmbientMode.Observe => new(Blue, Color.FromArgb(0xB7, 0xC8, 0xFF), Aqua, 0.50, 0.17, 0.16, 1.0),
        AmbientMode.Think => new(Lavender, Color.FromArgb(0xB9, 0xC6, 0xFF), Color.FromArgb(0xD8, 0xC8, 0xFF), 0.46, 0.15, 0.30, 0.6),
        AmbientMode.Pointer => new(Blue, Lavender, Color.FromArgb(0x9F, 0xBE, 0xFF), 0.52, 0.17, 0.14, 1.6),
        AmbientMode.Typing => new(Aqua, Color.FromArgb(0xA4, 0xE2, 0xF2), Blue, 0.50, 0.16, 0.16, 1.0),
        AmbientMode.Loading => new(Blue, Color.FromArgb(0xB8, 0xD2, 0xF2), Blue, 0.34, 0.10, 0.24, 0.5),
        AmbientMode.Approval => new(Color.FromArgb(0xFF, 0xD9, 0x8E), Color.FromArgb(0xFF, 0xE7, 0xB0), Color.FromArgb(0xF7, 0xCD, 0x86), 0.54, 0.18, 0.34, 0.5),
        AmbientMode.Paused => new(Color.FromArgb(0xB4, 0xC2, 0xD6), Color.FromArgb(0xC3, 0xCD, 0xDE), Color.FromArgb(0xA9, 0xB9, 0xCF), 0.40, 0.11, 0.0, 0.0),
        AmbientMode.Success => new(Color.FromArgb(0xA6, 0xE8, 0xB4), Color.FromArgb(0xC2, 0xF0, 0xCB), Aqua, 0.52, 0.18, 0.10, 1.0),
        AmbientMode.Failure => new(Color.FromArgb(0xFF, 0xAE, 0xA0), Color.FromArgb(0xFF, 0xC6, 0xBA), Color.FromArgb(0xFF, 0xA3, 0x94), 0.52, 0.17, 0.10, 0.6),
        _ => new(Blue, Lavender, Aqua, 0, 0, 0, 0),
    };

    public static AmbientLook Lerp(AmbientLook from, AmbientLook to, double t)
    {
        t = Math.Clamp(t, 0, 1);
        static Color Mix(Color a, Color b, double t) =>
            Color.FromArgb((int)Math.Round(a.R + (b.R - a.R) * t), (int)Math.Round(a.G + (b.G - a.G) * t), (int)Math.Round(a.B + (b.B - a.B) * t));
        static double M(double a, double b, double t) => a + (b - a) * t;
        return new(Mix(from.A, to.A, t), Mix(from.B, to.B, t), Mix(from.C, to.C, t),
            M(from.EdgeOpacity, to.EdgeOpacity, t), M(from.GlowOpacity, to.GlowOpacity, t),
            M(from.BreatheDepth, to.BreatheDepth, t), M(from.FlowRate, to.FlowRate, t));
    }
}

/// <summary>
/// Renders one strip of the screen edge glow. Every value is a function of the
/// pixel's position on the whole monitor, so the four strips meet without
/// seams. Distance to the edge uses a smooth minimum, which rounds and slightly
/// brightens the corners instead of creasing them.
/// </summary>
public sealed class AmbientRenderer
{
    private const int LutSize = 1024;
    private readonly float[] lineMask;
    private readonly float[] glowMask;
    private readonly ushort[] hue;
    private readonly uint[] lut = new uint[LutSize];

    /// <param name="strip">The strip in monitor-relative physical pixels.</param>
    /// <param name="monitor">The monitor size in physical pixels.</param>
    /// <param name="line">Edge line width in physical pixels.</param>
    /// <param name="glow">Soft glow width in physical pixels.</param>
    public AmbientRenderer(Rectangle strip, Size monitor, double line, double glow)
    {
        Strip = strip;
        var count = strip.Width * strip.Height;
        lineMask = new float[count];
        glowMask = new float[count];
        hue = new ushort[count];
        var k = Math.Max(3.0, glow * 0.45); // corner rounding
        var falloff = glow * 0.42;
        var cx = (monitor.Width - 1) / 2.0;
        var cy = (monitor.Height - 1) / 2.0;
        var i = 0;
        for (var y = strip.Top; y < strip.Bottom; y++)
        {
            for (var x = strip.Left; x < strip.Right; x++, i++)
            {
                double px = x + 0.5, py = y + 0.5;
                var dx = Math.Min(px, monitor.Width - px);
                var dy = Math.Min(py, monitor.Height - py);
                var d = SoftMin(dx, dy, k);
                // Anti-aliased line: full inside, one pixel ramp at its edge.
                lineMask[i] = (float)Math.Clamp(line - Math.Max(d, 0) + 0.5, 0, 1);
                // Glow: exponential falloff, faded to nothing before the strip ends.
                var g = Math.Exp(-Math.Max(d, -k) / falloff);
                g *= 1 - SmoothStep(glow * 0.55, glow, d);
                glowMask[i] = (float)Math.Clamp(g, 0, 1.3);
                // Position around the screen, 0–1, continuous across strips.
                var angle = Math.Atan2((py - cy) / monitor.Height, (px - cx) / monitor.Width);
                hue[i] = (ushort)((angle / (2 * Math.PI) + 0.5) * LutSize % LutSize);
            }
        }
    }

    public Rectangle Strip { get; }

    internal float LineAt(int x, int y) => lineMask[(y - Strip.Top) * Strip.Width + (x - Strip.Left)];
    internal float GlowAt(int x, int y) => glowMask[(y - Strip.Top) * Strip.Width + (x - Strip.Left)];

    private static double SoftMin(double a, double b, double k)
    {
        var m = Math.Min(a, b);
        return m - k * Math.Log(Math.Exp(-(a - m) / k) + Math.Exp(-(b - m) / k));
    }

    private static double SmoothStep(double edge0, double edge1, double x)
    {
        var t = Math.Clamp((x - edge0) / (edge1 - edge0), 0, 1);
        return t * t * (3 - 2 * t);
    }

    /// <summary>A three-stop cyclic gradient, repeated twice around the screen.</summary>
    private void BuildLut(AmbientLook look)
    {
        Color[] stops = [look.A, look.B, look.C];
        for (var i = 0; i < LutSize; i++)
        {
            var u = i / (double)LutSize * 3; // stop space 0..3
            var s = (int)u % 3;
            var t = u - Math.Floor(u);
            t = t * t * (3 - 2 * t);
            var a = stops[s];
            var b = stops[(s + 1) % 3];
            var r = (uint)Math.Round(a.R + (b.R - a.R) * t);
            var g = (uint)Math.Round(a.G + (b.G - a.G) * t);
            var bl = (uint)Math.Round(a.B + (b.B - a.B) * t);
            lut[i] = (r << 16) | (g << 8) | bl;
        }
    }

    /// <summary>
    /// Writes premultiplied BGRA pixels. phase moves the gradient around the
    /// screen (0–1); alpha scales everything (fade, breathing, brightness).
    /// </summary>
    public void Render(Span<uint> pixels, AmbientLook look, double phase, double alpha)
    {
        BuildLut(look);
        var shift = (int)((phase - Math.Floor(phase)) * LutSize);
        var edge = (float)(look.EdgeOpacity * alpha);
        var glow = (float)(look.GlowOpacity * alpha);
        for (var i = 0; i < pixels.Length && i < hue.Length; i++)
        {
            var l = lineMask[i];
            var g = glowMask[i];
            if (l <= 0 && g <= 0.002f) { pixels[i] = 0; continue; }
            var la = l * edge;
            var a = la + (1 - la) * g * glow;
            if (a <= 0.002f) { pixels[i] = 0; continue; }
            if (a > 1) a = 1;
            // Twice around the perimeter, moving with the phase.
            var c = lut[(hue[i] * 2 + shift) & (LutSize - 1)];
            var ab = (uint)(a * 255 + 0.5f);
            var r = ((c >> 16) & 255) * ab / 255;
            var gg = ((c >> 8) & 255) * ab / 255;
            var b = (c & 255) * ab / 255;
            pixels[i] = (ab << 24) | (r << 16) | (gg << 8) | b;
        }
    }
}
