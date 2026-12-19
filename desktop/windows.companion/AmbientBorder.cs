using System.Diagnostics;

namespace Cage.Companion;

/// <summary>
/// The soft glow around the edges of the controlled monitor(s): four narrow
/// click-through windows per monitor, so only edge pixels are ever updated.
/// The timer runs only while the glow is visible.
/// </summary>
public sealed class AmbientBorder : IDisposable
{
    private sealed class Strip : LayeredWindow
    {
        public Strip(AmbientRenderer renderer, Point origin) : base(clickThrough: true) { Renderer = renderer; Origin = origin; }
        public AmbientRenderer Renderer { get; }
        public Point Origin { get; }

        public void Draw(AmbientLook look, double phase, double alpha)
        {
            var strip = Renderer.Strip;
            Surface.EnsureSize(strip.Width, strip.Height);
            Renderer.Render(Surface.Pixels, look, phase, alpha);
            Commit(Origin.X + strip.X, Origin.Y + strip.Y, 255);
        }
    }

    private sealed record Ring(DisplayInfo Display, Strip[] Strips);

    private readonly DisplayManager displays;
    private readonly CompanionSettings settings;
    private readonly System.Windows.Forms.Timer timer = new() { Interval = 33 }; // about 21 fps: the timer counts in steps of 15.6 ms
    private readonly Stopwatch clock = Stopwatch.StartNew();
    private readonly List<Ring> rings = [];
    private List<string> devices = [];
    private AmbientMode mode = AmbientMode.Off;
    private AmbientLook look = AmbientLook.For(AmbientMode.Observe);
    private AmbientLook from = AmbientLook.For(AmbientMode.Observe);
    private AmbientLook to = AmbientLook.For(AmbientMode.Observe);
    private long transitionStart;
    private double fade, fadeTarget, fadeInMs = 240, fadeOutMs = 520;
    private double phase, breathe;
    private long lastTick, raised;
    private bool excluded;
    private bool dirty = true;
    private double width, line;
    private AmbientStrength strength = (AmbientStrength)(-1);
    private string lastSignature = "";

    public AmbientBorder(DisplayManager displays, CompanionSettings settings)
    {
        this.displays = displays;
        this.settings = settings;
        timer.Tick += (_, _) => Tick();
        displays.Changed += OnDisplaysChanged;
    }

    public AmbientMode Mode => mode;
    public bool Visible => fade > 0;
    public double Fade => fade;
    /// <summary>Frames drawn, for the performance readout.</summary>
    public long FramesDrawn { get; private set; }
    public double LastFrameMs { get; private set; }
    public IReadOnlyList<string> Devices => devices;

    public bool ExcludeFromCapture
    {
        get => excluded;
        set
        {
            excluded = value;
            foreach (var ring in rings) foreach (var strip in ring.Strips) strip.ExcludeFromCapture = value;
        }
    }

    /// <summary>Which monitors glow, by device name.</summary>
    public void SetDisplays(IEnumerable<string> deviceNames)
    {
        var list = deviceNames.Distinct().ToList();
        if (list.SequenceEqual(devices)) return;
        devices = list;
        Rebuild();
    }

    /// <summary>Fades to the look of a mode, or out for Off. fast is for the user taking over.</summary>
    public void SetMode(AmbientMode next, bool fast = false)
    {
        if (!settings.AmbientEnabled) next = AmbientMode.Off;
        fadeOutMs = fast ? 140 : 520;
        if (next == AmbientMode.Off)
        {
            mode = next;
            fadeTarget = 0;
            Start();
            return;
        }
        var target = Styled(AmbientLook.For(next, settings.AmbientStrength));
        if (next != mode || target != to)
        {
            from = fade <= 0 ? target : look;
            to = target;
            transitionStart = clock.ElapsedMilliseconds;
        }
        mode = next;
        fadeTarget = 1;
        Start();
    }

    /// <summary>Settings changed: rebuild for a new width and restyle the current look.</summary>
    public void ApplySettings()
    {
        if (!settings.AmbientEnabled) { SetMode(AmbientMode.Off); return; }
        if (mode != AmbientMode.Off)
        {
            to = Styled(AmbientLook.For(mode, settings.AmbientStrength));
            from = look;
            transitionStart = clock.ElapsedMilliseconds;
        }
        // Colour, brightness and speed apply to the strips as they are.
        if (width != settings.AmbientWidth || line != settings.AmbientLineWidth || strength != settings.AmbientStrength) { strength = settings.AmbientStrength; Rebuild(); }
        dirty = true;
        if (mode != AmbientMode.Off || fade > 0) Start();
    }

    /// <summary>Hides everything at once and stops the timer.</summary>
    public void HideNow()
    {
        mode = AmbientMode.Off;
        fade = fadeTarget = 0;
        foreach (var ring in rings) foreach (var strip in ring.Strips) strip.Hide();
        timer.Stop();
    }

    private AmbientLook Styled(AmbientLook baseLook)
    {
        if (settings.AmbientColors is [var a, var b, var c]
            && CompanionSettings.TryParseColor(a, out var ca) && CompanionSettings.TryParseColor(b, out var cb) && CompanionSettings.TryParseColor(c, out var cc))
            return baseLook with { A = ca, B = cb, C = cc, D = cb };
        return settings.AmbientTheme switch
        {
            AmbientTheme.Blue => baseLook with { A = AmbientLook.Blue, B = AmbientLook.Sky, C = Color.FromArgb(0x3D, 0x86, 0xF5), D = AmbientLook.Sky },
            AmbientTheme.Lavender => baseLook with { A = AmbientLook.Lavender, B = Color.FromArgb(0xB7, 0x9B, 0xFF), C = Color.FromArgb(0x7F, 0x7B, 0xFF), D = Color.FromArgb(0xB7, 0x9B, 0xFF) },
            AmbientTheme.Aqua => baseLook with { A = AmbientLook.Aqua, B = Color.FromArgb(0x3F, 0xE0, 0xD2), C = Color.FromArgb(0x38, 0xB6, 0xE8), D = Color.FromArgb(0x3F, 0xE0, 0xD2) },
            _ => baseLook,
        };
    }

    private void OnDisplaysChanged(object? sender, EventArgs e) => Rebuild();

    private void Rebuild()
    {
        foreach (var ring in rings) foreach (var strip in ring.Strips) strip.Dispose();
        rings.Clear();
        dirty = true;
        foreach (var device in devices)
        {
            var display = displays.Displays.FirstOrDefault(d => d.Device == device);
            if (display == null) continue;
            width = settings.AmbientWidth;
            line = settings.AmbientLineWidth;
            var scale = display.Scale;
            var edge = line * scale;
            var glow = width * scale;
            var thickness = (int)Math.Ceiling(Math.Max(edge * (settings.AmbientStrength == AmbientStrength.Gentle ? 1 : 3.4), glow)) + 2;
            var size = display.Bounds.Size;
            Rectangle[] parts =
            [
                new(0, 0, size.Width, thickness),
                new(0, size.Height - thickness, size.Width, thickness),
                new(0, thickness, thickness, size.Height - 2 * thickness),
                new(size.Width - thickness, thickness, thickness, size.Height - 2 * thickness),
            ];
            var strips = parts.Select(part => new Strip(new AmbientRenderer(part, size, edge, glow), display.Bounds.Location) { ExcludeFromCapture = excluded }).ToArray();
            rings.Add(new Ring(display, strips));
        }
    }

    private void Start()
    {
        lastTick = clock.ElapsedMilliseconds;
        if (!timer.Enabled) timer.Start();
        Tick();
    }

    private void Tick()
    {
        var now = clock.ElapsedMilliseconds;
        var dt = Math.Clamp(now - lastTick, 0, 200);
        lastTick = now;

        if (fade < fadeTarget) fade = Math.Min(fadeTarget, fade + dt / fadeInMs);
        else if (fade > fadeTarget) fade = Math.Max(fadeTarget, fade - dt / fadeOutMs);
        var t = (now - transitionStart) / 480.0;
        look = t >= 1 ? to : AmbientLook.Lerp(from, to, t * t * (3 - 2 * t));
        phase += dt * look.FlowRate / (settings.FlowPeriodSeconds * 1000);
        breathe += dt / (settings.BreathePeriodSeconds * 1000);
        if (phase > 1e6) phase -= Math.Floor(phase);
        if (breathe > 1e6) breathe -= Math.Floor(breathe);

        if (fade <= 0 && fadeTarget <= 0)
        {
            foreach (var ring in rings) foreach (var strip in ring.Strips) strip.Hide();
            timer.Stop();
            lastSignature = "";
            return;
        }
        // The taskbar puts itself on top whenever it slides in.
        if (now - raised >= 300)
        {
            raised = now;
            foreach (var ring in rings) foreach (var strip in ring.Strips) strip.BringToTop();
        }
        var breath = 1 - look.BreatheDepth * (0.5 - 0.5 * Math.Cos(2 * Math.PI * breathe));
        var eased = fade * fade * (3 - 2 * fade);
        var alpha = eased * breath * settings.AmbientBrightness;
        // A still, steady, fully shown glow needs no new frames.
        var signature = $"{look}|{Math.Round(alpha, 3)}|{(look.FlowRate > 0 ? Math.Round(phase, 4) : 0)}";
        if (!dirty && signature == lastSignature) return;
        lastSignature = signature;
        dirty = false;
        var started = Stopwatch.GetTimestamp();
        foreach (var ring in rings) foreach (var strip in ring.Strips) strip.Draw(look, phase, alpha);
        LastFrameMs = Stopwatch.GetElapsedTime(started).TotalMilliseconds;
        FramesDrawn++;
    }

    public void Dispose()
    {
        timer.Stop();
        timer.Dispose();
        displays.Changed -= OnDisplaysChanged;
        foreach (var ring in rings) foreach (var strip in ring.Strips) strip.Dispose();
        rings.Clear();
    }
}
