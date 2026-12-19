using Cage.Companion.Pets;

namespace Cage.Companion;

/// <summary>
/// Chooses which pet frame shows when. Time is passed in, so the rules are
/// testable without a window:
/// - asking for the animation already looping changes nothing (no restart);
/// - a switch between looping animations waits until the current one has shown
///   for the dwell time and then happens on a frame boundary, and only the
///   latest request is kept, so rapid tool calls cannot make the pet flicker;
/// - a one-shot animation plays to its end, then the next request (or its
///   follow-up, or the animation it interrupted) continues;
/// - an urgent request (failure, moving, takeover) switches at once.
/// </summary>
public sealed class PetAnimator
{
    private readonly Func<string, PetAnimation?> lookup;
    private PetAnimation current;
    private bool once;
    private string? then;
    private string resume;
    private long startedAt;
    private long frameAt;
    private Pending? pending;

    private sealed record Pending(string Name, bool Once, string? Then, int Repeats);
    private int repeatsLeft;

    public PetAnimator(Func<string, PetAnimation?> lookup, long now = 0)
    {
        this.lookup = lookup;
        current = lookup(PetAnimations.Idle) ?? throw new ArgumentException("idle animation is required");
        resume = current.Name;
        startedAt = frameAt = now;
    }

    public string Current => current.Name;
    public int Frame { get; private set; }
    public bool PlayingOnce => once;
    public string? PendingName => pending?.Name;
    /// <summary>Playback rate; 1 is the pet's own timing.</summary>
    public double Speed { get; set; } = 1.0;
    /// <summary>Minimum time a looping animation shows before another looping one replaces it.</summary>
    public int DwellMs { get; set; } = 600;

    private int FrameMs(PetAnimation animation) => Math.Max(16, (int)Math.Round(animation.FrameDurationMs / Math.Clamp(Speed, 0.1, 5.0)));

    /// <summary>Asks for an animation. Returns true when the shown frame changed now.</summary>
    public bool Request(string name, long now, bool playOnce = false, string? thenName = null, bool urgent = false, int repeats = 1)
    {
        var animation = lookup(name) ?? lookup(PetAnimations.Idle)!;
        if (!playOnce && !once && animation.Name == current.Name)
        {
            pending = null; // going back to what already plays cancels a waiting switch
            return false;
        }
        if (playOnce && once && animation.Name == current.Name && !urgent) return false;
        var request = new Pending(animation.Name, playOnce, thenName, Math.Max(1, repeats));
        if (urgent) { Start(request, now); return true; }
        pending = request;
        return Tick(now);
    }

    /// <summary>Advances time. Returns true when the frame to show changed.</summary>
    public bool Tick(long now)
    {
        var changed = false;
        var guard = 0;
        while (now >= frameAt + FrameMs(current) && guard++ < 1000)
        {
            frameAt += FrameMs(current);
            var next = Frame + 1;
            if (next >= current.FrameCount)
            {
                if (once)
                {
                    if (--repeatsLeft > 0) { Frame = 0; changed = true; continue; }
                    // A one-shot ends: a newer request wins, then its follow-up, then what it interrupted.
                    var after = pending ?? new Pending(then ?? resume, false, null, 1);
                    pending = null;
                    Begin(after, frameAt);
                    changed = true;
                    continue;
                }
                next = 0;
            }
            // Between frames is where a waiting switch may happen.
            if (pending != null && !once && frameAt - startedAt >= DwellMs)
            {
                var request = pending;
                pending = null;
                Begin(request, frameAt);
                changed = true;
                continue;
            }
            Frame = next;
            changed = true;
        }
        if (guard >= 1000) frameAt = now; // a long stall (sleep, debugger) must not spin
        return changed;
    }

    /// <summary>Milliseconds until the frame may change, for timer scheduling.</summary>
    public int MillisecondsToNextFrame(long now) => (int)Math.Max(1, frameAt + FrameMs(current) - now);

    private void Start(Pending request, long now)
    {
        pending = null;
        Begin(request, now);
    }

    private void Begin(Pending request, long now)
    {
        var animation = lookup(request.Name) ?? lookup(PetAnimations.Idle)!;
        if (!once && request.Once) resume = current.Name; // the loop a one-shot interrupts
        current = animation;
        once = request.Once;
        then = request.Then;
        repeatsLeft = request.Repeats;
        Frame = 0;
        startedAt = frameAt = now;
        if (!once) resume = animation.Name;
    }
}
