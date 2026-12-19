using Cage.Companion.Pets;

namespace Cage.Companion;

/// <summary>How the screen edge glow looks for a phase.</summary>
public enum AmbientMode { Off, Observe, Think, Pointer, Typing, Loading, Approval, Paused, Success, Failure }

/// <summary>Phase timing. Defaults are tuned by watching the real desktop.</summary>
public sealed record CompanionTiming
{
    public int EnteringMs { get; init; } = 1300;
    /// <summary>Quiet time after a tool finishes before the pet shows it is waiting for the next decision.</summary>
    public int ThinkingDelayMs { get; init; } = 700;
    public int ToolFailedMs { get; init; } = 1600;
    public int SucceededMs { get; init; } = 2200;
    public int FailedMs { get; init; } = 2600;
    public int TakenOverMs { get; init; } = 2600;
    public int LeavingMs { get; init; } = 1700;
}

/// <summary>
/// The control phase for one desktop control session, driven by events and
/// the clock. It decides what the pet, glow and status line show; it never
/// touches windows.
/// </summary>
public sealed class CompanionStateMachine
{
    private readonly CompanionTiming timing;
    private long phaseSince;
    private long until;        // end of a timed phase, or 0
    private long lastToolEnd;  // 0 while a tool runs
    private CompanionPhase activity = CompanionPhase.Thinking; // where a timed phase returns to

    public CompanionStateMachine(CompanionTiming? timing = null) { this.timing = timing ?? new CompanionTiming(); }

    public CompanionPhase Phase { get; private set; } = CompanionPhase.Hidden;
    public ControlState Control { get; private set; } = ControlState.Running;
    public ToolCatalog.ToolInfo? Tool { get; private set; }
    /// <summary>The short line under the bubble text: the real tool status or the phase.</summary>
    public string Status { get; private set; } = "";
    public string SessionLabel { get; private set; } = "";
    public string? ApprovalSummary { get; private set; }
    public bool Visible => Phase != CompanionPhase.Hidden;
    public event Action<CompanionPhase, CompanionPhase>? PhaseChanged;

    public bool Apply(CompanionEvent e, long now)
    {
        var before = (Phase, Status);
        switch (e)
        {
            case ControlStarted started:
                SessionLabel = started.SessionLabel;
                Control = ControlState.Running;
                if (Phase is CompanionPhase.Hidden or CompanionPhase.Leaving) Enter(now);
                break;
            case ToolStarted tool:
                if (Phase is CompanionPhase.Hidden or CompanionPhase.Leaving) Enter(now);
                Tool = ToolCatalog.Lookup(tool.Tool);
                lastToolEnd = 0;
                if (Control != ControlState.Running || Phase == CompanionPhase.AwaitingApproval) break;
                Status = Tool.Status;
                activity = Tool.Kind switch
                {
                    ToolKind.Observe => CompanionPhase.Observing,
                    ToolKind.Keyboard => CompanionPhase.Typing,
                    ToolKind.Wait => CompanionPhase.Loading,
                    _ => CompanionPhase.Pointer,
                };
                if (Phase is not (CompanionPhase.Entering or CompanionPhase.Failed)) SetPhase(activity, now);
                break;
            case ToolCompleted:
                lastToolEnd = now;
                break;
            case ToolFailed failed:
                lastToolEnd = now;
                Status = ToolCatalog.Lookup(failed.Tool).Status.TrimEnd('…') + "失败";
                if (Control == ControlState.Running && Phase is not (CompanionPhase.Hidden or CompanionPhase.Leaving or CompanionPhase.AwaitingApproval))
                {
                    activity = CompanionPhase.Thinking;
                    SetPhase(CompanionPhase.Failed, now, timing.ToolFailedMs);
                }
                break;
            case ApprovalRequested approval:
                if (Phase is CompanionPhase.Hidden or CompanionPhase.Leaving) Enter(now);
                ApprovalSummary = approval.Summary;
                Status = "等待你确认操作…";
                if (Phase != CompanionPhase.Entering) SetPhase(CompanionPhase.AwaitingApproval, now);
                activity = CompanionPhase.AwaitingApproval;
                break;
            case ApprovalResolved resolved:
                ApprovalSummary = null;
                Status = resolved.Allowed ? "已确认，继续操作…" : "操作未获允许";
                activity = CompanionPhase.Thinking;
                if (Phase == CompanionPhase.AwaitingApproval) SetPhase(CompanionPhase.Thinking, now);
                break;
            case ControlStateChanged state:
                Control = state.State;
                switch (state.State)
                {
                    case ControlState.Paused:
                        Status = "已暂停桌面操作";
                        if (Phase != CompanionPhase.Hidden) SetPhase(CompanionPhase.Paused, now);
                        break;
                    case ControlState.Running:
                        Status = "已继续，正在确认下一步…";
                        activity = CompanionPhase.Thinking;
                        if (Phase is CompanionPhase.Paused or CompanionPhase.TakenOver) SetPhase(CompanionPhase.Thinking, now);
                        break;
                    case ControlState.TakenOver:
                        Status = "你已接管电脑";
                        if (Phase != CompanionPhase.Hidden) SetPhase(CompanionPhase.TakenOver, now, timing.TakenOverMs);
                        break;
                }
                break;
            case ControlFinished finished:
                if (Phase == CompanionPhase.Hidden) break;
                Status = finished.Success ? "已完成" : "操作遇到了问题";
                activity = CompanionPhase.Leaving;
                SetPhase(finished.Success ? CompanionPhase.Succeeded : CompanionPhase.Failed, now, finished.Success ? timing.SucceededMs : timing.FailedMs);
                break;
        }
        return before != (Phase, Status);
    }

    /// <summary>Moves timed phases on. Returns true when the phase changed.</summary>
    public bool Tick(long now)
    {
        var before = Phase;
        if (until != 0 && now >= until)
        {
            until = 0;
            switch (Phase)
            {
                case CompanionPhase.Entering:
                    SetPhase(Control == ControlState.Paused ? CompanionPhase.Paused : activity, now);
                    break;
                case CompanionPhase.Succeeded:
                case CompanionPhase.TakenOver:
                    SetPhase(CompanionPhase.Leaving, now, timing.LeavingMs);
                    break;
                case CompanionPhase.Failed:
                    SetPhase(activity == CompanionPhase.Leaving ? CompanionPhase.Leaving : CompanionPhase.Thinking, now,
                        activity == CompanionPhase.Leaving ? timing.LeavingMs : 0);
                    break;
                case CompanionPhase.Leaving:
                    SetPhase(CompanionPhase.Hidden, now);
                    Tool = null;
                    Status = "";
                    ApprovalSummary = null;
                    Control = ControlState.Running;
                    activity = CompanionPhase.Thinking;
                    break;
            }
        }
        // Between tools Claude is deciding the next step.
        if (lastToolEnd != 0 && now - lastToolEnd >= timing.ThinkingDelayMs && Control == ControlState.Running
            && Phase is CompanionPhase.Observing or CompanionPhase.Pointer or CompanionPhase.Typing or CompanionPhase.Loading)
        {
            lastToolEnd = 0;
            activity = CompanionPhase.Thinking;
            Status = "正在确认下一步操作…";
            SetPhase(CompanionPhase.Thinking, now);
        }
        return before != Phase;
    }

    /// <summary>Starts leaving at once, for the user hiding the pet.</summary>
    public void Dismiss(long now)
    {
        if (Phase is CompanionPhase.Hidden or CompanionPhase.Leaving) return;
        activity = CompanionPhase.Leaving;
        SetPhase(CompanionPhase.Leaving, now, timing.LeavingMs);
    }

    public long PhaseAge(long now) => now - phaseSince;

    private void Enter(long now)
    {
        Tool = null;
        Status = "我来看看你的电脑。";
        activity = CompanionPhase.Observing;
        SetPhase(CompanionPhase.Entering, now, timing.EnteringMs);
    }

    private void SetPhase(CompanionPhase phase, long now, int durationMs = 0)
    {
        until = durationMs > 0 ? now + durationMs : 0;
        if (phase == Phase) return;
        var previous = Phase;
        Phase = phase;
        phaseSince = now;
        PhaseChanged?.Invoke(previous, phase);
    }
}

/// <summary>Maps phases to the pet's existing animations and to the glow.</summary>
public static class PetStateMapper
{
    public sealed record Look(string Animation, bool Once = false, string? Then = null, bool Urgent = false, int Repeats = 1);

    public static Look ForPhase(CompanionPhase phase) => phase switch
    {
        CompanionPhase.Entering => new(PetAnimations.Waving, Urgent: true),
        CompanionPhase.Observing => new(PetAnimations.Review),
        CompanionPhase.Thinking => new(PetAnimations.Waiting),
        CompanionPhase.Pointer => new(PetAnimations.Running),
        CompanionPhase.Typing => new(PetAnimations.Running),
        CompanionPhase.Loading => new(PetAnimations.Waiting),
        CompanionPhase.AwaitingApproval => new(PetAnimations.Waving, Once: true, Then: PetAnimations.Waiting, Urgent: true, Repeats: 2),
        CompanionPhase.Paused => new(PetAnimations.Idle, Urgent: true),
        CompanionPhase.TakenOver => new(PetAnimations.Idle, Urgent: true),
        CompanionPhase.Succeeded => new(PetAnimations.Jumping, Urgent: true),
        CompanionPhase.Failed => new(PetAnimations.Failed, Urgent: true),
        CompanionPhase.Leaving => new(PetAnimations.Waving, Urgent: true),
        _ => new(PetAnimations.Idle),
    };

    /// <summary>The pet's animation for what a Claude session does (any work, not only desktop control).</summary>
    public static Look ForWork(WorkKind kind) => kind switch
    {
        WorkKind.Prompted => new(PetAnimations.Waving, Once: true, Then: PetAnimations.Waiting, Urgent: true),
        WorkKind.Waiting => new(PetAnimations.Waiting),
        WorkKind.Reading or WorkKind.Searching or WorkKind.Browsing => new(PetAnimations.Review),
        WorkKind.Writing or WorkKind.Running or WorkKind.Tool or WorkKind.Desktop => new(PetAnimations.Running),
        WorkKind.Approval => new(PetAnimations.Waving, Once: true, Then: PetAnimations.Waiting, Urgent: true, Repeats: 2),
        WorkKind.Succeeded => new(PetAnimations.Jumping, Once: true, Then: PetAnimations.Idle, Urgent: true, Repeats: 2),
        WorkKind.Failed => new(PetAnimations.Failed, Once: true, Then: PetAnimations.Idle, Urgent: true),
        // A stop by the user is calm, never a failure.
        _ => new(PetAnimations.Idle),
    };

    public static AmbientMode AmbientFor(CompanionPhase phase) => phase switch
    {
        CompanionPhase.Entering or CompanionPhase.Observing => AmbientMode.Observe,
        CompanionPhase.Thinking => AmbientMode.Think,
        CompanionPhase.Pointer => AmbientMode.Pointer,
        CompanionPhase.Typing => AmbientMode.Typing,
        CompanionPhase.Loading => AmbientMode.Loading,
        CompanionPhase.AwaitingApproval => AmbientMode.Approval,
        CompanionPhase.Paused => AmbientMode.Paused,
        CompanionPhase.Succeeded => AmbientMode.Success,
        CompanionPhase.Failed => AmbientMode.Failure,
        _ => AmbientMode.Off, // Hidden, Leaving, TakenOver
    };
}
