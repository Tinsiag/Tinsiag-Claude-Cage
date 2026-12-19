namespace Cage.Companion;

/// <summary>How strong the glow is. Gentle is the look of the first version.</summary>
public enum AmbientStrength { Gentle, Standard, Vivid }

/// <summary>How the glow looks at one moment.</summary>
public sealed record AmbientLook(
    Color A, Color B, Color C, Color D,
    double EdgeOpacity,   // the crisp outer line, 0–1
    double InnerOpacity,  // the highlight just inside it, 0–1
    double GlowOpacity,   // the soft glow at its brightest, 0–1
    double BreatheDepth,  // 0 is steady; what is left never falls below 1 - BreatheDepth
    double FlowRate)      // 0 is still; 1 is the configured flow period
{
    public static readonly Color Blue = Color.FromArgb(0x57, 0x9D, 0xFF);
    public static readonly Color Lavender = Color.FromArgb(0x98, 0x74, 0xFF);
    public static readonly Color Aqua = Color.FromArgb(0x49, 0xD7, 0xFF);
    public static readonly Color Sky = Color.FromArgb(0x83, 0xC5, 0xFF);

    private static Color Hex(int rgb) => Color.FromArgb((rgb >> 16) & 255, (rgb >> 8) & 255, rgb & 255);

    public static AmbientLook For(AmbientMode mode, AmbientStrength strength = AmbientStrength.Standard)
    {
        if (strength == AmbientStrength.Gentle) return Gentle(mode);
        var look = mode switch
        {
            AmbientMode.Observe => new AmbientLook(Blue, Sky, Aqua, Lavender, 0.84, 0.36, 0.30, 0.10, 1.0),
            AmbientMode.Think => new(Lavender, Hex(0x7C8CFF), Hex(0xB18CFF), Blue, 0.80, 0.34, 0.28, 0.20, 0.6),
            AmbientMode.Pointer => new(Blue, Lavender, Hex(0x6F8BFF), Hex(0xA884FF), 0.88, 0.40, 0.33, 0.08, 1.6),
            AmbientMode.Typing => new(Aqua, Hex(0x38C6E8), Sky, Hex(0x3FE0D2), 0.86, 0.38, 0.31, 0.10, 1.2),
            AmbientMode.Loading => new(Blue, Sky, Hex(0x6EA6F0), Sky, 0.75, 0.28, 0.22, 0.18, 0.6),
            AmbientMode.Approval => new(Hex(0xFFB93B), Hex(0xFFD56B), Hex(0xFFA726), Hex(0xFFC857), 0.90, 0.42, 0.34, 0.22, 0.5),
            AmbientMode.Paused => new(Hex(0x7F93B2), Hex(0x9AABC4), Hex(0x6F84A5), Hex(0x8C9DB8), 0.75, 0.26, 0.20, 0.0, 0.25),
            AmbientMode.Success => new(Hex(0x43D07A), Hex(0x7BE5A0), Hex(0x3CCFA4), Hex(0x62DB8C), 0.88, 0.40, 0.33, 0.06, 1.0),
            AmbientMode.Failure => new(Hex(0xFF7A66), Hex(0xFF9D8A), Hex(0xFF6B5E), Hex(0xFF8B75), 0.86, 0.38, 0.30, 0.06, 0.6),
            _ => new(Blue, Lavender, Aqua, Sky, 0, 0, 0, 0, 0),
        };
        return strength == AmbientStrength.Standard || mode == AmbientMode.Off ? look : look with
        {
            EdgeOpacity = Math.Min(0.96, look.EdgeOpacity + 0.07), InnerOpacity = look.InnerOpacity + 0.10, GlowOpacity = look.GlowOpacity + 0.10,
        };
    }

    private static AmbientLook Gentle(AmbientMode mode)
    {
        Color blue = Hex(0xA8CEFF), lavender = Hex(0xC9BCFF), aqua = Hex(0xA9ECE8);
        static AmbientLook L(Color a, Color b, Color c, double edge, double glow, double breathe, double flow) => new(a, b, c, b, edge, 0, glow, breathe, flow);
        return mode switch
        {
            AmbientMode.Observe => L(blue, Hex(0xB7C8FF), aqua, 0.50, 0.17, 0.16, 1.0),
            AmbientMode.Think => L(lavender, Hex(0xB9C6FF), Hex(0xD8C8FF), 0.46, 0.15, 0.30, 0.6),
            AmbientMode.Pointer => L(blue, lavender, Hex(0x9FBEFF), 0.52, 0.17, 0.14, 1.6),
            AmbientMode.Typing => L(aqua, Hex(0xA4E2F2), blue, 0.50, 0.16, 0.16, 1.0),
            AmbientMode.Loading => L(blue, Hex(0xB8D2F2), blue, 0.34, 0.10, 0.24, 0.5),
            AmbientMode.Approval => L(Hex(0xFFD98E), Hex(0xFFE7B0), Hex(0xF7CD86), 0.54, 0.18, 0.34, 0.5),
            AmbientMode.Paused => L(Hex(0xB4C2D6), Hex(0xC3CDDE), Hex(0xA9B9CF), 0.40, 0.11, 0.0, 0.0),
            AmbientMode.Success => L(Hex(0xA6E8B4), Hex(0xC2F0CB), aqua, 0.52, 0.18, 0.10, 1.0),
            AmbientMode.Failure => L(Hex(0xFFAEA0), Hex(0xFFC6BA), Hex(0xFFA394), 0.52, 0.17, 0.10, 0.6),
            _ => L(blue, lavender, aqua, 0, 0, 0, 0),
        };
    }

    public static AmbientLook Lerp(AmbientLook from, AmbientLook to, double t)
    {
        t = Math.Clamp(t, 0, 1);
        static Color Mix(Color a, Color b, double t) =>
            Color.FromArgb((int)Math.Round(a.R + (b.R - a.R) * t), (int)Math.Round(a.G + (b.G - a.G) * t), (int)Math.Round(a.B + (b.B - a.B) * t));
        static double M(double a, double b, double t) => a + (b - a) * t;
        return new(Mix(from.A, to.A, t), Mix(from.B, to.B, t), Mix(from.C, to.C, t), Mix(from.D, to.D, t),
            M(from.EdgeOpacity, to.EdgeOpacity, t), M(from.InnerOpacity, to.InnerOpacity, t), M(from.GlowOpacity, to.GlowOpacity, t),
            M(from.BreatheDepth, to.BreatheDepth, t), M(from.FlowRate, to.FlowRate, t));
    }
}

/// <summary>
/// Renders one strip of the screen edge glow: a crisp line at the very edge, a
/// highlight just inside it, and a soft glow that ends at nothing. Every value
/// is a function of the pixel's position on the whole monitor, so the four
/// strips meet without seams. Distance to the edge uses a smooth minimum,
/// which rounds the corners instead of creasing them, and colour follows the
/// position along the perimeter, so it flows evenly around the screen.
///
/// Each pixel only stores which distance and which colour it has (7 and 9
/// bits). A frame then computes those 65,536 combinations once and looks every
/// pixel up, which is what keeps a 4K screen cheap.
/// </summary>
public sealed class AmbientRenderer
{
    private const int DistanceBits = 7, Distances = 1 << DistanceBits, Hues = 512;
    private readonly ushort[] index;
    private readonly float[] lineMask = new float[Distances], innerMask = new float[Distances], glowMask = new float[Distances];
    private readonly uint[] table = new uint[Distances * Hues];

    /// <param name="strip">The strip in monitor-relative physical pixels.</param>
    /// <param name="monitor">The monitor size in physical pixels.</param>
    /// <param name="line">Edge line width in physical pixels.</param>
    /// <param name="glow">Soft glow width in physical pixels.</param>
    public AmbientRenderer(Rectangle strip, Size monitor, double line, double glow)
    {
        Strip = strip;
        index = new ushort[strip.Width * strip.Height];
        var k = Math.Max(3.0, glow * 0.3); // corner rounding
        var inner = line * 2.4;
        double near = -k * Math.Log(2), far = Math.Max(glow, line + inner) + 1;
        for (var i = 0; i < Distances; i++)
        {
            var d = near + (far - near) * i / (Distances - 1);
            var inside = Math.Max(d, 0);
            lineMask[i] = (float)Math.Clamp(line - inside + 0.5, 0, 1); // full inside, one pixel ramp at its edge
            innerMask[i] = (float)(1 - SmoothStep(line * 0.6, line + inner, inside));
            glowMask[i] = (float)(Math.Exp(-inside / (glow * 0.42)) * (1 - SmoothStep(glow * 0.5, glow, inside)));
        }
        double w = monitor.Width, h = monitor.Height, round = 2 * (w + h);
        var n = 0;
        for (var y = strip.Top; y < strip.Bottom; y++)
        {
            for (var x = strip.Left; x < strip.Right; x++, n++)
            {
                double px = x + 0.5, py = y + 0.5;
                double dx = Math.Min(px, w - px), dy = Math.Min(py, h - py);
                var level = (int)Math.Round((SoftMin(dx, dy, k) - near) / (far - near) * (Distances - 1));
                // Along the perimeter, clockwise from the top left. The skew by the
                // distance from the edge makes neighbouring sides agree on the diagonal.
                double along;
                if (dy <= dx) along = py < h / 2 ? px + dy * (2 * px / w - 1) : w + h + (w - px) + dy * (1 - 2 * px / w);
                else along = px > w / 2 ? w + py + dx * (2 * py / h - 1) : 2 * w + h + (h - py) + dx * (1 - 2 * py / h);
                var hue = (int)Math.Floor((along / round - Math.Floor(along / round)) * Hues) & (Hues - 1);
                index[n] = (ushort)(hue << DistanceBits | Math.Clamp(level, 0, Distances - 1));
            }
        }
    }

    public Rectangle Strip { get; }

    private int Level(int x, int y) => index[(y - Strip.Top) * Strip.Width + (x - Strip.Left)] & (Distances - 1);
    internal float LineAt(int x, int y) => lineMask[Level(x, y)];
    internal float GlowAt(int x, int y) => glowMask[Level(x, y)];
    internal int HueAt(int x, int y) => index[(y - Strip.Top) * Strip.Width + (x - Strip.Left)] >> DistanceBits;
    internal const int HueCount = Hues;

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

    /// <summary>
    /// Writes premultiplied BGRA pixels. phase moves the colours around the
    /// screen (0–1); alpha scales everything (fade, breathing, brightness).
    /// </summary>
    public void Render(Span<uint> pixels, AmbientLook look, double phase, double alpha)
    {
        var alphas = new float[Distances];
        for (var i = 0; i < Distances; i++)
        {
            // The layers cover each other, so together they stay below opaque.
            var left = (1 - lineMask[i] * look.EdgeOpacity) * (1 - innerMask[i] * look.InnerOpacity) * (1 - glowMask[i] * look.GlowOpacity);
            alphas[i] = (float)Math.Clamp((1 - left) * alpha, 0, 1);
        }
        Color[] stops = [look.A, look.B, look.C, look.D];
        for (var i = 0; i < Hues; i++)
        {
            // Four colours in a circle, twice around the screen.
            var u = i / (double)Hues * 2 - phase;
            u = (u - Math.Floor(u)) * stops.Length;
            var s = (int)u % stops.Length;
            var t = u - Math.Floor(u);
            t = t * t * (3 - 2 * t);
            Color a = stops[s], b = stops[(s + 1) % stops.Length];
            float r = (float)(a.R + (b.R - a.R) * t), g = (float)(a.G + (b.G - a.G) * t), bl = (float)(a.B + (b.B - a.B) * t);
            var row = i << DistanceBits;
            for (var d = 0; d < Distances; d++)
            {
                var o = alphas[d];
                table[row | d] = o < 0.002f ? 0 : (uint)(o * 255 + 0.5f) << 24 | (uint)(r * o + 0.5f) << 16 | (uint)(g * o + 0.5f) << 8 | (uint)(bl * o + 0.5f);
            }
        }
        var count = Math.Min(pixels.Length, index.Length);
        for (var i = 0; i < count; i++) pixels[i] = table[index[i]];
    }
}
