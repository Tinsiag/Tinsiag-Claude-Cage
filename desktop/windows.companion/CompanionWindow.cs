using System.Diagnostics;
using System.Drawing.Drawing2D;
using Cage.Companion.Pets;
using static Cage.Companion.OverlayNativeMethods;

namespace Cage.Companion;

/// <summary>
/// The pet itself: a per-pixel transparent window, so clicks on empty pixels
/// reach what is underneath. It never takes focus. It plays the animator's
/// frames, fades and slides in and out, glides to new positions, and reports
/// clicks, double clicks, right clicks and drags.
/// </summary>
public sealed class CompanionWindow : IDisposable
{
    private sealed class Native : LayeredWindow
    {
        // Null while the base constructor creates the handle.
        private readonly CompanionWindow? owner;
        public Native(CompanionWindow owner) : base(clickThrough: false) { this.owner = owner; }
        public void Draw(Bitmap frame, int x, int y, byte opacity)
        {
            Surface.EnsureSize(frame.Width, frame.Height);
            Surface.Clear();
            using (var g = Graphics.FromImage(Surface.Bitmap!))
            {
                g.CompositingMode = CompositingMode.SourceCopy;
                g.DrawImage(frame, new Rectangle(0, 0, frame.Width, frame.Height));
            }
            Commit(x, y, opacity);
        }
        protected override void WndProc(ref Message m)
        {
            if (owner != null && owner.HandleMouse(ref m)) return;
            base.WndProc(ref m);
        }
    }

    private readonly Native window;
    private readonly Stopwatch clock;
    private readonly System.Windows.Forms.Timer timer = new() { Interval = 16 };
    private PetSprite? sprite;
    private PetAnimator? animator;
    private Size size;
    private double x, y;            // top-left, physical pixels
    private double moveFromX, moveFromY, moveToX, moveToY;
    private long moveStart, moveDuration;
    private bool moving;
    private double opacity, opacityTarget, slide; // slide: extra downward offset while entering/leaving
    private long fadeStart; private double fadeFrom; private int fadeMs = 320;
    private bool leaving;
    private Point pressPoint; private double pressX, pressY; private bool pressed, dragging;
    private long lastClickAt; private bool clickPending;
    private readonly System.Windows.Forms.Timer clickTimer = new();
    private string lookAnimation = PetAnimations.Idle;
    private PetStateMapper.Look look = new(PetAnimations.Idle);

    public CompanionWindow(Stopwatch clock)
    {
        this.clock = clock;
        window = new Native(this);
        timer.Tick += (_, _) => Tick();
        clickTimer.Interval = Math.Min(SystemInformation.DoubleClickTime, 280);
        clickTimer.Tick += (_, _) =>
        {
            clickTimer.Stop();
            if (clickPending) { clickPending = false; Clicked?.Invoke(); }
        };
    }

    public event Action? Clicked;
    public event Action? DoubleClicked;
    public event Action<Point>? ContextRequested;
    /// <summary>The user finished dragging; the new top-left in physical pixels.</summary>
    public event Action<Point>? Dragged;
    /// <summary>The window moved (drag, glide, size change); the bubble follows.</summary>
    public event Action? Moved;
    /// <summary>The pet finished leaving and is hidden.</summary>
    public event Action? Left;

    public bool Visible => window.Visible;
    public bool IsMoving => moving;
    public bool IsDragging => dragging;
    public Rectangle Bounds => new((int)Math.Round(x), (int)Math.Round(y + slide), size.Width, size.Height);
    public PetSprite? Sprite => sprite;
    public PetAnimator? Animator => animator;
    public double Speed { get => animator?.Speed ?? 1; set { if (animator != null) animator.Speed = value; } }
    public int DwellMs { get => animator?.DwellMs ?? 600; set { if (animator != null) animator.DwellMs = value; } }

    /// <summary>The visible pet inside the window, for anchoring the bubble and for avoidance.</summary>
    public Rectangle ContentBounds
    {
        get
        {
            var b = Bounds;
            var c = sprite?.ContentBounds ?? new RectangleF(0, 0, 1, 1);
            return Rectangle.Round(new RectangleF(b.X + c.X * b.Width, b.Y + c.Y * b.Height, c.Width * b.Width, c.Height * b.Height));
        }
    }

    public bool ExcludeFromCapture { get => window.ExcludeFromCapture; set => window.ExcludeFromCapture = value; }
    public void SetClickThrough(bool through) => window.SetClickThrough(through);
    /// <summary>The pet's own opacity (0.4–1), applied on top of fades.</summary>
    public double MaxOpacity { get; set; } = 1.0;
    public uint DisplayAffinity => window.QueryDisplayAffinity();

    public void SetSprite(PetSprite next, double speed, int dwellMs)
    {
        var now = clock.ElapsedMilliseconds;
        sprite = next;
        animator = new PetAnimator(name => next.Animations.TryGetValue(name, out var a) ? a : null, now) { Speed = speed, DwellMs = dwellMs };
        Apply(look, force: true);
        Render();
    }

    /// <summary>Sets the size from a logical width and the monitor's scale, keeping the bottom-right corner.</summary>
    public void SetSize(int logicalWidth, double scale)
    {
        if (sprite == null) return;
        var width = Math.Max(16, (int)Math.Round(logicalWidth * scale));
        var height = Math.Max(16, (int)Math.Round(width * sprite.AspectRatio));
        if (size.Width == width && size.Height == height) return;
        var right = x + size.Width;
        var bottom = y + size.Height;
        var hadSize = size.Width > 0;
        size = new Size(width, height);
        if (hadSize) { x = right - width; y = bottom - height; }
        Render();
        Moved?.Invoke();
    }

    public Size Size => size;

    /// <summary>Shows the pet in place.</summary>
    public void ShowAt(Point topLeft)
    {
        x = topLeft.X; y = topLeft.Y;
        leaving = false;
        slide = 0;
        FadeTo(1, 200);
    }

    /// <summary>Rises from below into place while fading in.</summary>
    public void Enter(Point topLeft)
    {
        x = topLeft.X; y = topLeft.Y;
        leaving = false;
        moving = false;
        if (!window.Visible) { opacity = 0; slide = size.Height * 0.45; }
        FadeTo(1, 340);
    }

    /// <summary>Fades out and sinks a little, then hides.</summary>
    public void Leave(int ms = 520)
    {
        if (!window.Visible) { Left?.Invoke(); return; }
        leaving = true;
        FadeTo(0, ms);
    }

    public void HideNow()
    {
        opacity = opacityTarget = 0;
        leaving = false;
        moving = false;
        window.Hide();
        timer.Stop();
    }

    /// <summary>Chooses the animation for a phase; moving overrides it until the pet arrives.</summary>
    public void Apply(PetStateMapper.Look next, bool force = false)
    {
        look = next;
        if (moving && !force) return;
        if (animator == null) return;
        var now = clock.ElapsedMilliseconds;
        if (animator.Request(next.Animation, now, next.Once, next.Then, next.Urgent || force, next.Repeats)) Render();
        lookAnimation = next.Animation;
        EnsureTimer();
    }

    /// <summary>Plays one animation now, for previews.</summary>
    public void Preview(string animation, bool once = false)
    {
        if (animator == null) return;
        look = new PetStateMapper.Look(animation);
        animator.Request(animation, clock.ElapsedMilliseconds, once, null, urgent: true);
        Render();
        EnsureTimer();
    }

    /// <summary>Glides to a new top-left, running left or right on the way.</summary>
    public void MoveTo(Point target, bool animate = true)
    {
        if (!animate || !window.Visible)
        {
            x = target.X; y = target.Y; moving = false;
            Render();
            Moved?.Invoke();
            return;
        }
        var distance = Math.Sqrt(Math.Pow(target.X - x, 2) + Math.Pow(target.Y - y, 2));
        if (distance < 2) return;
        moveFromX = x; moveFromY = y; moveToX = target.X; moveToY = target.Y;
        moveStart = clock.ElapsedMilliseconds;
        moveDuration = (long)Math.Clamp(distance / Math.Max(size.Width, 1) * 260, 380, 1100);
        moving = true;
        animator?.Request(target.X < x ? PetAnimations.RunningLeft : PetAnimations.RunningRight, moveStart, urgent: true);
        EnsureTimer(fast: true);
    }

    private void FadeTo(double target, int ms)
    {
        fadeFrom = opacity;
        opacityTarget = target;
        fadeStart = clock.ElapsedMilliseconds;
        fadeMs = Math.Max(1, ms);
        Render();
        EnsureTimer(fast: true);
    }

    private void EnsureTimer(bool fast = false)
    {
        if (sprite == null) return;
        var busy = fast || moving || Math.Abs(opacity - opacityTarget) > 0.001 || Math.Abs(slide) > 0.5;
        var now = clock.ElapsedMilliseconds;
        timer.Interval = busy ? 16 : Math.Clamp(animator?.MillisecondsToNextFrame(now) ?? 100, 15, 250);
        if (opacityTarget > 0 || busy) timer.Start();
    }

    private void Tick()
    {
        var now = clock.ElapsedMilliseconds;
        var changed = animator?.Tick(now) ?? false;
        var moved = false;
        if (Math.Abs(opacity - opacityTarget) > 0.001)
        {
            var t = Math.Clamp((now - fadeStart) / (double)fadeMs, 0, 1);
            var eased = 1 - Math.Pow(1 - t, 3);
            opacity = fadeFrom + (opacityTarget - fadeFrom) * eased;
            var rise = size.Height * 0.45;
            slide = opacityTarget > 0 ? rise * (1 - eased) * (fadeFrom < 0.05 ? 1 : 0) : rise * 0.35 * eased;
            if (t >= 1) { opacity = opacityTarget; slide = 0; }
            changed = true;
            moved = true;
        }
        if (moving)
        {
            var t = Math.Clamp((now - moveStart) / (double)moveDuration, 0, 1);
            var eased = t < 0.5 ? 4 * t * t * t : 1 - Math.Pow(-2 * t + 2, 3) / 2;
            x = moveFromX + (moveToX - moveFromX) * eased;
            y = moveFromY + (moveToY - moveFromY) * eased;
            moved = changed = true;
            if (t >= 1)
            {
                moving = false;
                Apply(look, force: true);
            }
        }
        if (changed) Render();
        if (moved) Moved?.Invoke();
        if (leaving && opacity <= 0.001)
        {
            leaving = false;
            window.Hide();
            timer.Stop();
            Left?.Invoke();
            return;
        }
        if (opacityTarget <= 0 && opacity <= 0.001) { timer.Stop(); return; }
        EnsureTimer();
    }

    private void Render()
    {
        if (sprite == null || animator == null || size.Width == 0) return;
        if (opacity <= 0.001 && opacityTarget <= 0) return;
        var frame = sprite.ScaledFrame(animator.Current, animator.Frame, size);
        window.Draw(frame, (int)Math.Round(x), (int)Math.Round(y + slide), (byte)Math.Round(Math.Clamp(opacity, 0, 1) * Math.Clamp(MaxOpacity, 0.1, 1) * 255));
    }

    public void BringToTop() => window.BringToTop();

    private bool HandleMouse(ref Message m)
    {
        switch (m.Msg)
        {
            case WM_SETCURSOR:
                SetCursor(LoadCursor(IntPtr.Zero, dragging ? IDC_SIZEALL : IDC_HAND));
                m.Result = new IntPtr(1);
                return true;
            case WM_LBUTTONDOWN:
            case WM_LBUTTONDBLCLK:
                GetCursorPos(out var p);
                pressPoint = new Point(p.X, p.Y);
                pressX = x; pressY = y;
                pressed = true; dragging = false;
                SetCapture(window.Handle);
                m.Result = IntPtr.Zero;
                return true;
            case WM_MOUSEMOVE:
                if (!pressed) return false;
                GetCursorPos(out var q);
                var dx = q.X - pressPoint.X; var dy = q.Y - pressPoint.Y;
                if (!dragging && Math.Abs(dx) + Math.Abs(dy) >= SystemInformation.DragSize.Width)
                {
                    dragging = true;
                    moving = false;
                    clickPending = false;
                    clickTimer.Stop();
                }
                if (dragging)
                {
                    x = pressX + dx; y = pressY + dy;
                    Render();
                    Moved?.Invoke();
                }
                return true;
            case WM_LBUTTONUP:
                if (!pressed) return false;
                pressed = false;
                ReleaseCapture();
                if (dragging)
                {
                    dragging = false;
                    Dragged?.Invoke(new Point((int)Math.Round(x), (int)Math.Round(y)));
                    return true;
                }
                var now = clock.ElapsedMilliseconds;
                if (clickPending && now - lastClickAt <= SystemInformation.DoubleClickTime)
                {
                    clickPending = false;
                    clickTimer.Stop();
                    DoubleClicked?.Invoke();
                }
                else
                {
                    clickPending = true;
                    lastClickAt = now;
                    clickTimer.Stop();
                    clickTimer.Start();
                }
                return true;
            case WM_CAPTURECHANGED:
                if (pressed && dragging) { dragging = false; Dragged?.Invoke(new Point((int)Math.Round(x), (int)Math.Round(y))); }
                pressed = false;
                return false;
            case WM_RBUTTONUP:
                GetCursorPos(out var r);
                ContextRequested?.Invoke(new Point(r.X, r.Y));
                return true;
        }
        return false;
    }

    public void Dispose()
    {
        timer.Stop();
        timer.Dispose();
        clickTimer.Dispose();
        window.Dispose();
    }
}
