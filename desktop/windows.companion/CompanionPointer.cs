namespace Cage.Companion;

/// <summary>
/// Shows where Claude points and clicks: a second arrow drawn over the
/// desktop. It is a picture, not an input device. It neither moves the
/// system's pointer nor delays a call: it follows the calls the host reports,
/// and a click is marked only after the host says that it was carried out.
/// The system pointer's position is read only while such a call runs.
/// </summary>
public sealed class CompanionPointer : IDisposable
{
    private sealed class Call(long id, PointerAction action, PointerPlan plan)
    {
        public long Id => id;
        public PointerAction Action => action;
        public PointerPlan Plan => plan;
        /// <summary>The system pointer was seen at the target during the call.</summary>
        public bool Confirmed { get; set; }
    }

    private sealed class Leg(PointF from, PointF to, long start, int duration, bool drag)
    {
        public PointF From => from;
        public PointF To => to;
        public long Start => start;
        public int Duration { get; set; } = duration;
        public bool Drag => drag;
        public double T(long now) => Duration <= 0 ? 1 : Math.Clamp((now - start) / (double)Duration, 0, 1);
        public PointF At(long now) { var t = Ease(T(now), drag); return new((float)(from.X + (to.X - from.X) * t), (float)(from.Y + (to.Y - from.Y) * t)); }
        private static double Ease(double t, bool even) => even ? t : 1 - Math.Pow(1 - t, 3);
    }

    private sealed class Effect(EffectKind kind, Point at, long start, int duration, int down = 0, int right = 0)
    {
        public EffectKind Kind => kind;
        public Point At => at;
        public long Start { get; set; } = start;
        public int Duration => duration;
        public int Down => down;
        public int Right => right;
        public long Until { get; set; } = duration == 0 ? long.MaxValue : start + duration;
        public PointerEffectWindow? Window { get; set; }
    }

    private sealed record Segment(PointF From, PointF To, double Passed) { public PointerSegmentWindow? Window { get; set; } }

    internal const int FrameMs = 15, RestMs = 5000, FadeMs = 260, RaiseMs = 100, RippleMs = 430, SecondClickMs = 110, SettleMs = 80;
    private const int TailMs = 110, TraceFadeMs = 450;

    private readonly DisplayManager displays;
    private readonly CompanionSettings settings;
    private readonly Func<long> clock;
    private readonly Func<Point> cursor;
    private readonly System.Windows.Forms.Timer timer = new() { Interval = FrameMs };
    private readonly Dictionary<long, Call> calls = [];
    private readonly Queue<long> finished = new();
    private readonly List<Effect> effects = [];
    private readonly List<Segment> segments = [];
    private readonly List<(PointF At, long Time)> tail = [];
    private readonly Stack<PointerEffectWindow> spare = new();
    private readonly List<(long At, Action Run)> script = [];
    private PointerArrowWindow? arrow;
    private PointerTailWindow? tailWindow;
    private Leg? leg, nextLeg;
    private PointF? tip;
    private double fade, fadeTarget;
    private long raised, lastTick, lastUse, typingUntil, traceFrom = -1;
    private bool pressed, dragging, previewing, excluded;

    public CompanionPointer(DisplayManager displays, CompanionSettings settings, Func<long> clock, Func<Point>? cursor = null)
    {
        this.displays = displays;
        this.settings = settings;
        this.clock = clock;
        this.cursor = cursor ?? (() => OverlayNativeMethods.GetCursorPos(out var p) ? new Point(p.X, p.Y) : Point.Empty);
        timer.Tick += (_, _) => Tick();
    }

    public bool Visible => fade > 0;
    public bool Animating => timer.Enabled && timer.Interval == FrameMs;
    /// <summary>The tip, in physical desktop pixels.</summary>
    public Point? Tip => tip is { } p ? new Point((int)Math.Round(p.X), (int)Math.Round(p.Y)) : null;
    public Rectangle Bounds => arrow?.Bounds ?? Rectangle.Empty;
    /// <summary>The effects on screen now, for tests and the harness.</summary>
    public IReadOnlyList<(string Kind, Point At)> Effects => effects.Select(e => (e.Kind.ToString(), e.At)).ToList();
    public int Segments => segments.Count;
    public long FramesDrawn { get; private set; }
    public double LastFrameMs { get; private set; }
    /// <summary>What was carried out: the action, the target worked out here, and where the system pointer was.</summary>
    public event Action<string, Point, Point>? Confirmed;

    internal IEnumerable<IntPtr> Handles => new LayeredWindow?[] { arrow, tailWindow }.Concat(effects.Select(e => (LayeredWindow?)e.Window))
        .Concat(segments.Select(s => (LayeredWindow?)s.Window)).OfType<LayeredWindow>().Select(w => w.Handle);

    public bool ExcludeFromCapture
    {
        get => excluded;
        set
        {
            excluded = value;
            foreach (var window in new LayeredWindow?[] { arrow, tailWindow }.Concat(effects.Select(e => (LayeredWindow?)e.Window))
                .Concat(segments.Select(s => (LayeredWindow?)s.Window)).Concat(spare)) if (window != null) window.ExcludeFromCapture = value;
        }
    }

    // ---------------------------------------------------------------- calls

    /// <summary>The host let a call through and it runs: the arrow sets off for its target. Nothing is marked yet.</summary>
    public void Begin(long id, PointerAction action, PointerPlan plan)
    {
        if (!settings.PointerEnabled || calls.ContainsKey(id) || finished.Contains(id)) return; // repeated, or after its end
        if (previewing) Stop();
        calls[id] = new Call(id, action, plan);
        var now = clock();
        if (action.Action is "type" or "key") { typingUntil = long.MaxValue; if (tip != null) Use(now); Run(); return; }
        if (plan.Start is not { } start) { Run(); return; } // a press or release: where, the pointer says when it is done
        ClearTrace();
        Travel(start, now);
        if (action.Action == "drag" && plan.End is { } end)
        {
            // The plugin presses at the start and is at the end about a quarter second later.
            leg!.Duration = Math.Min(leg.Duration, 110);
            nextLeg = new Leg(start, end, leg.Start + leg.Duration, 240, drag: true);
            Trace(start, end);
        }
        Run();
    }

    /// <summary>The host says the call was carried out: the arrow is at the target and the effect plays.</summary>
    public void Complete(long id, PointerAction action, PointerPlan plan)
    {
        if (!settings.PointerEnabled || finished.Contains(id)) return;
        calls.Remove(id);
        Finished(id);
        Perform(action, plan, real: true);
        Run();
    }

    private void Perform(PointerAction action, PointerPlan plan, bool real)
    {
        var now = clock();
        if (action.Action is "type" or "key")
        {
            typingUntil = calls.Values.Any(c => c.Action.Action is "type" or "key") ? long.MaxValue : now + 700;
            if (tip != null) Use(now);
            return;
        }
        var where = plan.End ?? plan.Start ?? cursor();
        if (real) Confirmed?.Invoke(action.Action, where, cursor());
        long arrived;
        if (action.Action == "drag" && plan.Start is { } start)
        {
            var there = tip is { } p && Math.Abs(p.X - where.X) < 1 && Math.Abs(p.Y - where.Y) < 1;
            if (nextLeg == null && leg is not { Drag: true } && !there) { Travel(start, now); nextLeg = new Leg(start, where, now, 120, drag: true); if (segments.Count == 0) Trace(start, where); }
            arrived = HurryDrag(now, where);
            dragging = true;
        }
        else arrived = Settle(where, now);
        Use(now);
        raised = 0; // what the click opens, such as the taskbar, may have come to the top
        var kind = action.Button switch { "right" => EffectKind.RightClick, "middle" => EffectKind.MiddleClick, _ => EffectKind.Click };
        switch (action.Action)
        {
            case "click" when settings.PointerRipple:
                for (var i = 0; i < Math.Clamp(action.Count, 1, 3); i++) Add(new Effect(kind, where, arrived + i * SecondClickMs, RippleMs));
                break;
            case "down":
                pressed = true;
                if (settings.PointerRipple) Add(new Effect(EffectKind.Press, where, arrived, 0));
                break;
            case "up":
                EndPress(arrived);
                if (settings.PointerRipple) Add(new Effect(EffectKind.Release, where, arrived, RippleMs));
                break;
            case "drag":
                if (settings.PointerRipple) Add(new Effect(EffectKind.Release, where, arrived, RippleMs));
                traceFrom = arrived + 250;
                foreach (var e in effects.Where(e => e.Kind == EffectKind.DragStart)) e.Until = traceFrom + TraceFadeMs;
                break;
            case "scroll" when settings.PointerScroll && (action.Down != 0 || action.Right != 0):
                Add(new Effect(EffectKind.Scroll, where, arrived, 620, action.Down, action.Right));
                break;
        }
    }

    /// <summary>The call failed or was stopped: its target goes away without a mark.</summary>
    public void Abort(long id)
    {
        if (!calls.Remove(id)) return;
        Finished(id);
        typingUntil = Math.Min(typingUntil, clock());
        ClearTrace();
        leg = nextLeg = null;
        dragging = false;
        if (calls.Count == 0) Leave();
    }

    /// <summary>Control of the desktop ended: fades out.</summary>
    public void Leave()
    {
        calls.Clear();
        typingUntil = 0;
        EndPress(clock());
        fadeTarget = 0;
        if (fade > 0 || effects.Count > 0 || segments.Count > 0) Run();
    }

    /// <summary>The user paused or took over: everything is gone at once, and a call still running marks nothing.</summary>
    public void Stop()
    {
        foreach (var id in calls.Keys.ToList()) Finished(id);
        calls.Clear();
        script.Clear();
        previewing = pressed = dragging = false;
        typingUntil = 0;
        leg = nextLeg = null;
        tip = null;
        fade = fadeTarget = 0;
        Release();
        timer.Stop();
    }

    public void ApplySettings() { if (!settings.PointerEnabled) Stop(); else if (Visible) Run(); }

    /// <summary>Plays each enabled effect in the middle of a monitor. The tag says that this is a preview.</summary>
    public void Preview(DisplayInfo display)
    {
        Stop();
        if (!settings.PointerEnabled) return;
        previewing = true;
        var now = clock();
        var c = new Point(display.Bounds.X + display.Bounds.Width / 2, display.Bounds.Y + display.Bounds.Height / 2);
        int D(int logical) => (int)(logical * display.Scale);
        tip = new PointF(c.X - D(320), c.Y + D(120));
        void At(int ms, string action, Point to, string button = "left", int count = 1, int down = 0, Point? end = null)
        {
            var a = new PointerAction(action, 0, Button: button, Count: count, Down: down, Desktop: true);
            script.Add((now + ms, () =>
            {
                Travel(to, clock());
                if (end is { } e) { nextLeg = new Leg(to, e, leg!.Start + leg.Duration, 380, drag: true); Trace(to, e); }
            }));
            script.Add((now + ms + (end == null ? 330 : 730), () => Perform(a, new PointerPlan(to, end), real: false)));
        }
        At(50, "click", new(c.X - D(160), c.Y - D(80)));
        At(950, "click", new(c.X, c.Y - D(110)), count: 2);
        At(1950, "click", new(c.X + D(160), c.Y - D(80)), button: "right");
        At(2850, "scroll", new(c.X + D(190), c.Y + D(60)), down: 3);
        At(3850, "drag", new(c.X + D(130), c.Y + D(130)), end: new(c.X - D(150), c.Y + D(110)));
        script.Add((now + 6000, () => { previewing = false; Leave(); }));
        Use(now);
        Run();
    }

    // --------------------------------------------------------------- motion

    /// <summary>80–150 ms nearby, up to 250 across part of a screen, 250–350 far away or to another monitor.</summary>
    internal static int TravelMs(double logicalDistance, bool otherDisplay) => otherDisplay || logicalDistance > 900
        ? (int)Math.Min(350, 250 + Math.Max(0, logicalDistance - 900) / 12)
        : logicalDistance > 200 ? (int)(150 + (logicalDistance - 200) / 7) : (int)(80 + logicalDistance * 0.35);

    private void Travel(Point target, long now)
    {
        // A pointer not on screen sets off from where the system's one is.
        var from = tip is { } shown && (fade > 0 || previewing) ? shown : cursor();
        var a = displays.FromPoint(Point.Round(from));
        var b = displays.FromPoint(target);
        var distance = Math.Sqrt(Math.Pow(target.X - from.X, 2) + Math.Pow(target.Y - from.Y, 2));
        // A new target replaces the old one from the place shown now; nothing piles up.
        foreach (var waiting in effects.Where(e => e.Start > now && e.Kind != EffectKind.Scroll)) { var by = waiting.Start - now; waiting.Start = now; if (waiting.Duration > 0) waiting.Until -= by; }
        leg = new Leg(from, target, now, distance < 1 ? 0 : TravelMs(distance / b.Scale, a.Device != b.Device), drag: false);
        nextLeg = null;
        dragging = false;
        tip = from;
        Use(now);
    }

    /// <summary>The action is done: what is left of the way takes no longer than SettleMs. Returns when it arrives.</summary>
    private long Settle(Point target, long now)
    {
        if (leg == null || nextLeg != null || leg.Drag || Math.Abs(leg.To.X - target.X) > 0.5 || Math.Abs(leg.To.Y - target.Y) > 0.5)
        {
            var from = tip is { } shown && fade > 0 ? shown : target;
            leg = new Leg(from, target, now, from == target ? 0 : SettleMs, drag: false);
            nextLeg = null;
            tip = from;
        }
        else if (leg.Start + leg.Duration > now + SettleMs)
        {
            var from = leg.At(now);
            leg = new Leg(from, target, now, SettleMs, drag: false);
        }
        dragging = false;
        return Math.Max(now, leg.Start + leg.Duration);
    }

    private long HurryDrag(long now, Point end)
    {
        if (nextLeg != null)
        {
            leg!.Duration = (int)Math.Min(leg.Duration, Math.Max(0, now + 40 - leg.Start));
            var start = leg.Start + leg.Duration;
            nextLeg = new Leg(nextLeg.From, end, start, 120, drag: true);
            return start + 120;
        }
        return leg == null ? now : Math.Max(now, leg.Start + leg.Duration);
    }

    private void Use(long now) { lastUse = now; fadeTarget = 1; }

    private void Finished(long id) { finished.Enqueue(id); while (finished.Count > 64) finished.Dequeue(); }

    // -------------------------------------------------------------- effects

    private void Add(Effect effect)
    {
        while (effects.Count >= 12) Remove(effects[0]);
        effects.Add(effect);
    }

    private void Remove(Effect effect)
    {
        effects.Remove(effect);
        if (effect.Window is not { } window) return;
        window.Hide();
        spare.Push(window);
        effect.Window = null;
    }

    private void EndPress(long at)
    {
        pressed = false;
        foreach (var e in effects.Where(e => e.Kind == EffectKind.Press)) e.Until = Math.Min(e.Until, at);
    }

    private void Trace(Point start, Point end)
    {
        ClearTrace();
        if (!settings.PointerDrag) return;
        var scale = displays.FromPoint(start).Scale;
        var length = Math.Sqrt(Math.Pow(end.X - start.X, 2) + Math.Pow(end.Y - start.Y, 2));
        var count = (int)Math.Clamp(length / (70 * scale), 1, 32);
        PointF P(double t) => new((float)(start.X + (end.X - start.X) * t), (float)(start.Y + (end.Y - start.Y) * t));
        for (var i = 0; i < count; i++) segments.Add(new Segment(P(i / (double)count), P((i + 1) / (double)count), (i + 1) / (double)count));
    }

    private void ClearTrace()
    {
        foreach (var segment in segments) segment.Window?.Dispose();
        segments.Clear();
        traceFrom = -1;
        foreach (var e in effects.Where(e => e.Kind == EffectKind.DragStart).ToList()) Remove(e);
    }

    private T Window<T>(T window) where T : LayeredWindow { window.ExcludeFromCapture = excluded; return window; }

    private void Run()
    {
        if (timer.Interval != FrameMs) timer.Interval = FrameMs;
        if (!timer.Enabled) { lastTick = clock(); timer.Start(); }
        Tick();
    }

    /// <summary>One frame.</summary>
    internal void Tick()
    {
        var started = System.Diagnostics.Stopwatch.GetTimestamp();
        var now = clock();
        for (var i = 0; i < script.Count; i++) if (script[i].At <= now) { var run = script[i].Run; script.RemoveAt(i--); run(); }

        // Only while a call runs: did the system pointer get there?
        foreach (var call in calls.Values)
            if (!call.Confirmed && call.Plan.Start is { } expected) { var p = cursor(); call.Confirmed = Math.Abs(p.X - expected.X) <= 3 && Math.Abs(p.Y - expected.Y) <= 3; }

        if (leg != null)
        {
            tip = leg.At(now);
            if (leg.T(now) >= 1)
            {
                if (nextLeg != null)
                {
                    leg = nextLeg;
                    nextLeg = null;
                    if (settings.PointerDrag) Add(new Effect(EffectKind.DragStart, Point.Round(leg.From), leg.Start, 0));
                    tip = leg.At(now);
                }
                else { if (!leg.Drag || calls.Count == 0) leg = null; }
            }
            else if (leg.Drag) dragging = true;
        }
        if (calls.Count > 0) lastUse = now;
        if (fadeTarget > 0 && !previewing && !pressed && calls.Count == 0 && effects.Count == 0 && leg == null && now - lastUse > RestMs) fadeTarget = 0;
        var dt = Math.Clamp(now - lastTick, 0, 100);
        lastTick = now;
        fade = fade < fadeTarget ? Math.Min(fadeTarget, fade + dt / 120.0) : Math.Max(fadeTarget, fade - dt / (double)FadeMs);
        if (fadeTarget > 0 && fade <= 0) fade = 0.01;

        DrawArrow(now);
        DrawTail(now);
        DrawTrace(now);
        DrawEffects(now);
        FramesDrawn++;
        LastFrameMs = System.Diagnostics.Stopwatch.GetElapsedTime(started).TotalMilliseconds;

        if (fade <= 0 && effects.Count == 0 && segments.Count == 0 && script.Count == 0)
        {
            if (calls.Count == 0) { tip = null; leg = null; previewing = false; Release(); timer.Stop(); }
            return;
        }
        // Nothing moves: look again now and then, to fade out in time.
        var still = leg == null && calls.Count == 0 && effects.Count == 0 && segments.Count == 0 && script.Count == 0 && fade >= fadeTarget && fadeTarget > 0 && tail.Count == 0 && now > typingUntil;
        var interval = still ? 200 : FrameMs;
        if (timer.Interval != interval) timer.Interval = interval;
    }

    private void DrawArrow(long now)
    {
        if (tip is not { } at || fade <= 0) { arrow?.Hide(); return; }
        var display = displays.FromPoint(Point.Round(at));
        var typing = now < typingUntil;
        var label = typing ? "正在输入" : !settings.PointerLabel ? null : previewing ? "Claude · 预览" : "Claude";
        var fresh = arrow == null;
        arrow ??= Window(new PointerArrowWindow());
        var confirmedDrag = dragging && leg is { Drag: true } && (previewing || calls.Count == 0 || calls.Values.Any(c => c.Confirmed));
        arrow.Show(at, display.Bounds, settings.PointerSize, display.Scale, settings.PointerColor, label, pressed || confirmedDrag, (byte)Math.Round(255 * fade * settings.PointerOpacity));
        // The taskbar, menus and tooltips put themselves on top when they open.
        if (fresh || now - raised >= RaiseMs) { raised = now; arrow.BringToTop(); }
    }

    private void DrawTail(long now)
    {
        if (leg != null && tip is { } at && settings.PointerTrail) tail.Add((at, now));
        tail.RemoveAll(p => now - p.Time > TailMs);
        if (tail.Count < 2 || !settings.PointerTrail || fade <= 0)
        {
            if (leg == null) tail.Clear();
            tailWindow?.Hide();
            return;
        }
        var tipNow = tail[^1].At;
        var scale = displays.FromPoint(Point.Round(tipNow)).Scale;
        var reach = (PointerTailWindow.Reach - 8) * scale;
        // The tail keeps a short length, however far one frame moved.
        var points = new List<PointF>();
        foreach (var (p, _) in tail)
        {
            var d = Math.Sqrt(Math.Pow(p.X - tipNow.X, 2) + Math.Pow(p.Y - tipNow.Y, 2));
            var cut = d > reach ? reach / d : 1;
            points.Add(new PointF((float)(tipNow.X + (p.X - tipNow.X) * cut), (float)(tipNow.Y + (p.Y - tipNow.Y) * cut)));
        }
        tailWindow ??= Window(new PointerTailWindow());
        tailWindow.Draw(points, scale, settings.PointerColor, fade * settings.PointerOpacity);
    }

    private void DrawTrace(long now)
    {
        if (segments.Count == 0) return;
        var opacity = settings.PointerOpacity * (traceFrom < 0 ? 1 : 1 - Math.Clamp((now - traceFrom) / (double)TraceFadeMs, 0, 1));
        if (opacity <= 0 || fade <= 0 && fadeTarget <= 0) { ClearTrace(); return; }
        var progress = leg is { Drag: true } ? leg.T(now) : nextLeg != null ? 0 : 1;
        foreach (var segment in segments)
        {
            if (segment.Window != null) { if (traceFrom >= 0 && now >= traceFrom) segment.Window.Fade(opacity); continue; }
            if (segment.Passed > progress + 1e-6) continue;
            segment.Window = Window(new PointerSegmentWindow());
            segment.Window.Draw(segment.From, segment.To, displays.FromPoint(Point.Round(segment.From)).Scale, settings.PointerColor, opacity);
        }
        arrow?.BringToTop();
    }

    private void DrawEffects(long now)
    {
        foreach (var effect in effects.ToList())
        {
            if (now >= effect.Until || fadeTarget <= 0 && fade <= 0) { Remove(effect); continue; }
            if (now < effect.Start) continue;
            effect.Window ??= spare.Count > 0 ? spare.Pop() : Window(new PointerEffectWindow());
            var t = effect.Duration == 0 ? (now - effect.Start) % 1200 / 1200.0 : (now - effect.Start) / (double)effect.Duration;
            effect.Window.Draw(effect.Kind, t, effect.At, displays.FromPoint(effect.At).Scale, settings.PointerColor, settings.PointerOpacity, effect.Down, effect.Right);
        }
    }

    /// <summary>Frees every window and its memory; they are made again when needed.</summary>
    private void Release()
    {
        foreach (var effect in effects) effect.Window?.Dispose();
        effects.Clear();
        foreach (var segment in segments) segment.Window?.Dispose();
        segments.Clear();
        traceFrom = -1;
        tail.Clear();
        while (spare.Count > 0) spare.Pop().Dispose();
        arrow?.Dispose();
        tailWindow?.Dispose();
        arrow = null;
        tailWindow = null;
    }

    public void Dispose() { Stop(); timer.Dispose(); }
}
