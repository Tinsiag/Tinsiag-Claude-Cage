using System.Diagnostics;
using System.Drawing.Drawing2D;
using System.Drawing.Text;

namespace Cage.Companion;

/// <summary>What the bubble says. Body is public text from the session or, without it, the tool status.</summary>
public sealed record BubbleContent(
    string Title,
    string Badge,
    Color BadgeColor,
    string Body,
    ProgressSource BodySource,
    string Status,
    Color StatusColor,
    bool StatusActive,
    string? Footnote = null,
    IReadOnlyList<string>? History = null,
    bool Expanded = false);

public sealed record BubblePalette(Color Background, Color Border, Color Text, Color Secondary, Color Shadow, Color Divider)
{
    public static readonly BubblePalette Light = new(Color.FromArgb(250, 255, 255, 255), Color.FromArgb(22, 0, 0, 0),
        Color.FromArgb(31, 35, 40), Color.FromArgb(104, 112, 122), Color.FromArgb(40, 30, 40, 70), Color.FromArgb(18, 0, 0, 0));
    public static readonly BubblePalette Dark = new(Color.FromArgb(248, 40, 42, 48), Color.FromArgb(34, 255, 255, 255),
        Color.FromArgb(240, 242, 245), Color.FromArgb(160, 165, 174), Color.FromArgb(80, 0, 0, 0), Color.FromArgb(26, 255, 255, 255));

    public static bool SystemUsesDark()
    {
        using var key = Microsoft.Win32.Registry.CurrentUser.OpenSubKey(@"Software\Microsoft\Windows\CurrentVersion\Themes\Personalize");
        return key?.GetValue("AppsUseLightTheme") is int light && light == 0;
    }

    public static BubblePalette For(CompanionTheme theme) =>
        theme == CompanionTheme.Dark || (theme == CompanionTheme.System && SystemUsesDark()) ? Dark : Light;
}

/// <summary>
/// The progress bubble beside the pet: a rounded card with a small tail
/// pointing at the pet, a soft shadow and clear Chinese text. It never takes
/// focus and is click-through, so it cannot get in the way of the desktop.
/// </summary>
public sealed class CompanionBubble : IDisposable
{
    private sealed class Native : LayeredWindow
    {
        // Clickable (to expand the recent work) but never focused.
        public Native() : base(clickThrough: false) { }
        public LayeredSurface Canvas => Surface;
        public event Action? Clicked;
        public void Present(int x, int y, byte opacity) => Commit(x, y, opacity);
        protected override void WndProc(ref Message m)
        {
            if (m.Msg == OverlayNativeMethods.WM_LBUTTONUP) { Clicked?.Invoke(); m.Result = IntPtr.Zero; return; }
            if (m.Msg == OverlayNativeMethods.WM_SETCURSOR)
            {
                OverlayNativeMethods.SetCursor(OverlayNativeMethods.LoadCursor(IntPtr.Zero, OverlayNativeMethods.IDC_HAND));
                m.Result = new IntPtr(1);
                return;
            }
            base.WndProc(ref m);
        }
    }

    private readonly Native window = new();
    private readonly Stopwatch clock;
    private readonly System.Windows.Forms.Timer timer = new() { Interval = 16 };
    private BubbleContent? content;
    private BubblePalette palette = BubblePalette.Light;
    private double scale = 1;
    private Rectangle anchor;      // the pet's visible bounds
    private Rectangle area;        // the work area to stay inside
    private double opacity, opacityTarget, fadeFrom; private long fadeStart; private int fadeMs = 180;
    private long textChangedAt = -10_000; private string shownBody = "";
    private long lastRender; private bool renderPending;
    private bool below;
    private Rectangle cardBounds;

    public CompanionBubble(Stopwatch clock)
    {
        this.clock = clock;
        timer.Tick += (_, _) => Tick();
        window.Clicked += () => Clicked?.Invoke();
    }

    /// <summary>The user clicked the bubble (to expand or collapse recent work).</summary>
    public event Action? Clicked;
    public void SetClickThrough(bool through) => window.SetClickThrough(through);
    /// <summary>Whether the pointer is over the card now.</summary>
    public bool Hovered => Visible && OverlayNativeMethods.GetCursorPos(out var p) && cardBounds.Contains(p.X, p.Y);

    public bool Visible => window.Visible && opacityTarget > 0;
    public Rectangle Bounds => window.Bounds;
    /// <summary>The card itself, without shadow margins, in screen pixels.</summary>
    public Rectangle CardBounds => cardBounds;
    public bool ExcludeFromCapture { get => window.ExcludeFromCapture; set => window.ExcludeFromCapture = value; }
    public BubbleContent? Content => content;

    public void SetPalette(BubblePalette next) { palette = next; RequestRender(); }

    public void Show(BubbleContent next)
    {
        Update(next);
        if (opacityTarget < 1) FadeTo(1, 180);
    }

    public void Update(BubbleContent next)
    {
        var replaced = content == null || !next.Body.StartsWith(shownBody, StringComparison.Ordinal) || next.Body.Length == 0;
        if (next.Body != shownBody && replaced) textChangedAt = clock.ElapsedMilliseconds;
        shownBody = next.Body;
        content = next;
        RequestRender();
    }

    public void Hide(int ms = 160)
    {
        if (opacityTarget <= 0 && !window.Visible) return;
        FadeTo(0, ms);
    }

    public void HideNow()
    {
        opacity = opacityTarget = 0;
        window.Hide();
        timer.Stop();
    }

    /// <summary>Follows the pet; recomputes which side the bubble goes on.</summary>
    public void Follow(Rectangle petContent, Rectangle workArea, double dpiScale)
    {
        if (petContent == anchor && workArea == area && Math.Abs(dpiScale - scale) < 0.001) return;
        var rescale = Math.Abs(dpiScale - scale) > 0.001;
        anchor = petContent; area = workArea; scale = dpiScale;
        if (rescale) RequestRender(); else if (window.Visible) Reposition();
    }

    private void FadeTo(double target, int ms)
    {
        fadeFrom = opacity;
        opacityTarget = target;
        fadeStart = clock.ElapsedMilliseconds;
        fadeMs = ms;
        timer.Start();
        RequestRender();
    }

    private void RequestRender()
    {
        var now = clock.ElapsedMilliseconds;
        // Streaming text arrives faster than it can be read; 20 updates a second is plenty.
        if (now - lastRender >= 50) Render();
        else { renderPending = true; timer.Start(); }
    }

    private void Tick()
    {
        var now = clock.ElapsedMilliseconds;
        var animating = false;
        if (Math.Abs(opacity - opacityTarget) > 0.001)
        {
            var t = Math.Clamp((now - fadeStart) / (double)fadeMs, 0, 1);
            opacity = fadeFrom + (opacityTarget - fadeFrom) * (1 - Math.Pow(1 - t, 2));
            if (t >= 1) opacity = opacityTarget;
            animating = true;
        }
        var textFading = now - textChangedAt < 220;
        if (renderPending && now - lastRender >= 50 || textFading) Render();
        else if (animating && window.Visible) window.Place(window.Bounds.X, window.Bounds.Y, Alpha());
        if (opacityTarget <= 0 && opacity <= 0.001) { window.Hide(); timer.Stop(); return; }
        if (!animating && !textFading && !renderPending) timer.Stop();
    }

    private byte Alpha() => (byte)Math.Round(Math.Clamp(opacity, 0, 1) * 255);

    private int S(double logical) => (int)Math.Round(logical * scale);

    private void Render()
    {
        renderPending = false;
        lastRender = clock.ElapsedMilliseconds;
        if (content == null || (opacityTarget <= 0 && opacity <= 0.001)) return;
        var c = content;
        var pad = S(12);
        var shadow = S(10);
        var tail = S(8);
        var maxText = S(c.Expanded ? 300 : 260);
        using var titleFont = new Font("Microsoft YaHei UI", 9f * (float)scale, FontStyle.Bold, GraphicsUnit.Point);
        using var bodyFont = new Font("Microsoft YaHei UI", 9.5f * (float)scale, FontStyle.Regular, GraphicsUnit.Point);
        using var smallFont = new Font("Microsoft YaHei UI", 8.5f * (float)scale, FontStyle.Regular, GraphicsUnit.Point);
        using var format = new StringFormat(StringFormatFlags.LineLimit) { Trimming = StringTrimming.EllipsisCharacter };

        using var measureBitmap = new Bitmap(1, 1);
        measureBitmap.SetResolution(96, 96);
        using var measure = Graphics.FromImage(measureBitmap);
        measure.TextRenderingHint = TextRenderingHint.AntiAliasGridFit;
        // Bitmaps start at 96 dpi; fonts are already scaled, so measure in pixels.
        measure.PageUnit = GraphicsUnit.Pixel;

        var body = c.Body;
        var maxLines = c.Expanded ? 8 : 3;
        var lineHeight = (int)Math.Ceiling(bodyFont.GetHeight(measure));
        if (body.Length > 0) body = FitTail(measure, body, bodyFont, maxText, lineHeight * maxLines, format);
        var bodySize = body.Length > 0 ? Size.Ceiling(measure.MeasureString(body, bodyFont, maxText, format)) : Size.Empty;
        var history = c.Expanded && c.History is { Count: > 0 } ? c.History.TakeLast(5).ToList() : [];
        var historyHeights = history.Select(h => (int)Math.Ceiling(measure.MeasureString("· " + h, smallFont, maxText, format).Height)).ToList();
        var titleSize = Size.Ceiling(measure.MeasureString(c.Title, titleFont));
        var badgeSize = Size.Ceiling(measure.MeasureString(c.Badge, smallFont));
        var statusSize = Size.Ceiling(measure.MeasureString(c.Status, smallFont, maxText - S(14), format));
        var footSize = c.Footnote is { Length: > 0 } ? Size.Ceiling(measure.MeasureString(c.Footnote, smallFont, maxText, format)) : Size.Empty;

        var innerWidth = Math.Max(Math.Max(bodySize.Width, titleSize.Width + badgeSize.Width + S(26)), Math.Max(statusSize.Width + S(14), footSize.Width));
        if (body.Length > 0 || history.Count > 0) innerWidth = Math.Max(innerWidth, Math.Min(maxText, S(200)));
        innerWidth = Math.Min(innerWidth, maxText);
        var gap = S(6);
        var height = pad + titleSize.Height + gap;
        if (body.Length > 0) height += bodySize.Height + gap;
        if (history.Count > 0) height += S(6) + historyHeights.Sum() + gap;
        if (c.Status.Length > 0) height += statusSize.Height + gap;
        if (footSize.Height > 0) height += footSize.Height + gap;
        height += pad - gap;
        var cardWidth = innerWidth + pad * 2;
        var cardHeight = height;

        // Placement: above the pet, extending to its left; below when there is no room.
        var tailX = anchor.Left + anchor.Width / 2;
        var cardLeft = Math.Clamp(tailX + S(36) - cardWidth, area.Left + S(6), Math.Max(area.Left + S(6), area.Right - S(6) - cardWidth));
        var aboveTop = anchor.Top + S(6) - tail - cardHeight;
        below = aboveTop < area.Top + S(6);
        var cardTop = below ? Math.Min(anchor.Bottom - S(4) + tail, area.Bottom - S(6) - cardHeight) : aboveTop;
        tailX = Math.Clamp(tailX, cardLeft + S(16), cardLeft + cardWidth - S(16));

        var windowLeft = cardLeft - shadow;
        var windowTop = cardTop - shadow - (below ? tail : 0);
        var windowWidth = cardWidth + shadow * 2;
        var windowHeight = cardHeight + shadow * 2 + tail;
        var canvas = window.Canvas;
        canvas.EnsureSize(windowWidth, windowHeight);
        canvas.Clear();
        var card = new Rectangle(shadow, shadow + (below ? tail : 0), cardWidth, cardHeight);
        cardBounds = new Rectangle(windowLeft + card.X, windowTop + card.Y, card.Width, card.Height);
        using (var g = Graphics.FromImage(canvas.Bitmap!))
        {
            g.SmoothingMode = SmoothingMode.AntiAlias;
            g.PixelOffsetMode = PixelOffsetMode.HighQuality;
            g.TextRenderingHint = TextRenderingHint.AntiAliasGridFit;
            g.PageUnit = GraphicsUnit.Pixel;
            var radius = S(12);
            using var shape = Shape(card, radius, tail, tailX - windowLeft, below);
            // Soft shadow from a few widening, fading outlines.
            for (var i = shadow; i >= 1; i -= Math.Max(1, shadow / 5))
            {
                using var shadowShape = Shape(Rectangle.Inflate(new Rectangle(card.X, card.Y + S(2), card.Width, card.Height), i - 2, i - 2), radius + i, tail, tailX - windowLeft, below);
                using var brush = new SolidBrush(Color.FromArgb((int)(palette.Shadow.A * Math.Pow(1 - i / (double)(shadow + 1), 2) * 0.35), palette.Shadow));
                g.FillPath(brush, shadowShape);
            }
            using (var fill = new SolidBrush(palette.Background)) g.FillPath(fill, shape);
            using (var border = new Pen(palette.Border, Math.Max(1, S(1)))) g.DrawPath(border, shape);

            var textAlpha = Math.Clamp((clock.ElapsedMilliseconds - textChangedAt) / 200.0, 0, 1);
            var cx = card.X + pad;
            var cy = card.Y + pad;
            // A long session title ends in an ellipsis instead of running under the badge.
            using (var title = new SolidBrush(palette.Text))
            using (var titleFormat = new StringFormat(StringFormatFlags.NoWrap) { Trimming = StringTrimming.EllipsisCharacter })
                g.DrawString(c.Title, titleFont, title, new RectangleF(cx, cy, Math.Max(S(20), innerWidth - badgeSize.Width - S(20)), titleSize.Height + 2), titleFormat);
            // Badge pill on the right of the title row.
            var badge = new Rectangle(card.Right - pad - badgeSize.Width - S(12), cy + (titleSize.Height - badgeSize.Height - S(2)) / 2, badgeSize.Width + S(12), badgeSize.Height + S(2));
            using (var pill = Rounded(badge, badge.Height / 2))
            using (var pillFill = new SolidBrush(Color.FromArgb(38, c.BadgeColor)))
            using (var pillText = new SolidBrush(Darken(c.BadgeColor, palette == BubblePalette.Dark ? 1.25 : 0.72)))
            {
                g.FillPath(pillFill, pill);
                g.DrawString(c.Badge, smallFont, pillText, badge.X + S(6), badge.Y + S(1));
            }
            cy += titleSize.Height + gap;
            if (body.Length > 0)
            {
                var bodyColor = c.BodySource == ProgressSource.Simulated ? Mix(palette.Text, Color.FromArgb(0xB0, 0x6A, 0x10), 0.25) : palette.Text;
                using var brush = new SolidBrush(Color.FromArgb((int)(255 * textAlpha), bodyColor));
                g.DrawString(body, bodyFont, brush, new RectangleF(cx, cy, innerWidth + 2, bodySize.Height + 2), format);
                cy += bodySize.Height + gap;
            }
            if (history.Count > 0)
            {
                using (var divider = new Pen(palette.Divider, Math.Max(1, S(1)))) g.DrawLine(divider, cx, cy, cx + innerWidth, cy);
                cy += S(6);
                using var brush = new SolidBrush(palette.Secondary);
                for (var i = 0; i < history.Count; i++)
                {
                    g.DrawString("· " + history[i], smallFont, brush, new RectangleF(cx, cy, innerWidth + 2, historyHeights[i] + 2), format);
                    cy += historyHeights[i];
                }
                cy += gap;
            }
            if (c.Status.Length > 0)
            {
                var dot = S(7);
                var pulse = c.StatusActive ? 0.55 + 0.45 * (0.5 + 0.5 * Math.Sin(clock.ElapsedMilliseconds / 260.0)) : 1;
                using (var dotBrush = new SolidBrush(Color.FromArgb((int)(255 * pulse), c.StatusColor)))
                    g.FillEllipse(dotBrush, cx, cy + (statusSize.Height - dot) / 2f, dot, dot);
                using var brush = new SolidBrush(palette.Secondary);
                g.DrawString(c.Status, smallFont, brush, new RectangleF(cx + S(14), cy, innerWidth - S(14) + 2, statusSize.Height + 2), format);
                cy += statusSize.Height + gap;
            }
            if (footSize.Height > 0)
            {
                using var brush = new SolidBrush(Color.FromArgb(0xC2, 0x7A, 0x16));
                g.DrawString(c.Footnote, smallFont, brush, new RectangleF(cx, cy, innerWidth + 2, footSize.Height + 2), format);
            }
        }
        window.Present(windowLeft, windowTop, Alpha());
        // The status dot pulses while a tool runs.
        if (c.StatusActive) { renderPending = true; timer.Interval = 66; timer.Start(); }
        else timer.Interval = 16;
    }

    private void Reposition() => RequestRender();

    /// <summary>Keeps the most recent text when it is too long, starting at a sentence or word boundary.</summary>
    private static string FitTail(Graphics g, string text, Font font, int width, int height, StringFormat format)
    {
        bool Fits(string s) => g.MeasureString(s, font, width, format).Height <= height + 1;
        if (Fits(text)) return text;
        int lo = 0, hi = text.Length - 1;
        while (lo < hi)
        {
            var mid = (lo + hi) / 2;
            if (Fits("…" + text[mid..])) hi = mid; else lo = mid + 1;
        }
        var start = lo;
        // Prefer starting after punctuation within a few characters.
        for (var i = start; i < Math.Min(text.Length, start + 12); i++)
            if ("。！？；，,.!?;\n ".Contains(text[i])) { start = i + 1; break; }
        return "…" + text[Math.Min(start, text.Length - 1)..].TrimStart();
    }

    private static GraphicsPath Rounded(Rectangle r, int radius)
    {
        var path = new GraphicsPath();
        var d = Math.Max(1, Math.Min(radius * 2, Math.Min(r.Width, r.Height)));
        path.AddArc(r.X, r.Y, d, d, 180, 90);
        path.AddArc(r.Right - d, r.Y, d, d, 270, 90);
        path.AddArc(r.Right - d, r.Bottom - d, d, d, 0, 90);
        path.AddArc(r.X, r.Bottom - d, d, d, 90, 90);
        path.CloseFigure();
        return path;
    }

    /// <summary>A rounded card with a small rounded tail on the bottom (or top) edge.</summary>
    private static GraphicsPath Shape(Rectangle r, int radius, int tail, int tailX, bool tailOnTop)
    {
        var path = new GraphicsPath();
        var d = Math.Max(1, Math.Min(radius * 2, Math.Min(r.Width, r.Height)));
        var half = tail;
        tailX = Math.Clamp(tailX, r.X + d / 2 + half, r.Right - d / 2 - half);
        path.AddArc(r.X, r.Y, d, d, 180, 90);
        if (tailOnTop)
        {
            path.AddLine(tailX - half, r.Y, tailX - 2, r.Y - tail + 1);
            path.AddBezier(tailX - 2, r.Y - tail + 1, tailX - 1, r.Y - tail, tailX + 1, r.Y - tail, tailX + 2, r.Y - tail + 1);
            path.AddLine(tailX + 2, r.Y - tail + 1, tailX + half, r.Y);
        }
        path.AddArc(r.Right - d, r.Y, d, d, 270, 90);
        path.AddArc(r.Right - d, r.Bottom - d, d, d, 0, 90);
        if (!tailOnTop)
        {
            path.AddLine(tailX + half, r.Bottom, tailX + 2, r.Bottom + tail - 1);
            path.AddBezier(tailX + 2, r.Bottom + tail - 1, tailX + 1, r.Bottom + tail, tailX - 1, r.Bottom + tail, tailX - 2, r.Bottom + tail - 1);
            path.AddLine(tailX - 2, r.Bottom + tail - 1, tailX - half, r.Bottom);
        }
        path.AddArc(r.X, r.Bottom - d, d, d, 90, 90);
        path.CloseFigure();
        return path;
    }

    private static Color Darken(Color c, double f) =>
        Color.FromArgb(Math.Clamp((int)(c.R * f), 0, 255), Math.Clamp((int)(c.G * f), 0, 255), Math.Clamp((int)(c.B * f), 0, 255));

    private static Color Mix(Color a, Color b, double t) =>
        Color.FromArgb((int)(a.R + (b.R - a.R) * t), (int)(a.G + (b.G - a.G) * t), (int)(a.B + (b.B - a.B) * t));

    public void BringToTop() => window.BringToTop();

    public void Dispose()
    {
        timer.Stop();
        timer.Dispose();
        window.Dispose();
    }
}
