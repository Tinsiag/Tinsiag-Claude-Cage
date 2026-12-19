namespace Cage.Companion;

/// <summary>What a Claude session is doing, as the pet shows it.</summary>
public enum WorkKind
{
    Idle,
    /// <summary>A new prompt was just submitted.</summary>
    Prompted,
    /// <summary>Waiting for the model: thinking or writing its reply.</summary>
    Waiting,
    Reading,
    Searching,
    Browsing,
    Writing,
    Running,
    /// <summary>Any other tool, MCP tools included.</summary>
    Tool,
    /// <summary>A desktop-control tool: looking at or acting on the computer.</summary>
    Desktop,
    Approval,
    Succeeded,
    Failed,
    /// <summary>The user stopped the turn; never shown as a failure.</summary>
    Cancelled,
    Closed,
}

/// <summary>Which session a snapshot belongs to. Every id is exact; none is guessed.</summary>
/// <param name="TerminalId">Cage's terminal tab.</param>
/// <param name="SessionId">Cage's conversation record (the one messages are sent to).</param>
/// <param name="CliSessionId">Claude Code's own session id.</param>
/// <param name="Connection">The session channel's connection id.</param>
public sealed record SessionInfo(string TerminalId, string SessionId, string CliSessionId, string Connection, string Title, string Workspace)
{
    public string Label => string.IsNullOrWhiteSpace(Title) ? (string.IsNullOrWhiteSpace(Workspace) ? "Claude" : Workspace)
        : string.IsNullOrWhiteSpace(Workspace) || Title.Contains(Workspace, StringComparison.OrdinalIgnoreCase) ? Title : $"{Title} · {Workspace}";
}

/// <summary>The current tool of a session: name, phase and a short safe detail (a file's base name, a command's own description, a host).</summary>
public sealed record ToolSnapshot(string Name, string Id, string Phase, string Detail);

/// <summary>A session's live state as the guest watcher reports it.</summary>
public sealed record ActivitySnapshot
{
    public long Seq { get; init; }
    public bool Busy { get; init; }
    public ToolSnapshot? Tool { get; init; }
    public string DisplayId { get; init; } = "";
    /// <summary>The tail of Claude's public reply being written.</summary>
    public string Display { get; init; } = "";
    public int Approvals { get; init; }
    public string ApprovalTool { get; init; } = "";
    public long TurnDone { get; init; }
    public long PromptSeq { get; init; }
    public bool Stopped { get; init; }
    public string Failure { get; init; } = "";
    public bool Closed { get; init; }
    public string PendingSend { get; init; } = "";
    public string DeliveredRequest { get; init; } = "";
    /// <summary>Notes the session keeps until Claude's next step.</summary>
    public IReadOnlyList<string> HeldRequests { get; init; } = [];
    /// <summary>The last notes Claude has.</summary>
    public IReadOnlyList<string> DeliveredRequests { get; init; } = [];
    /// <summary>From the channel to Claude's prompt, on the guest's clock, for the last note sent to an idle session.</summary>
    public long DeliveryMs { get; init; }
}

/// <summary>A session reported its state.</summary>
public sealed record SessionActivity(SessionInfo Session, ActivitySnapshot Activity) : CompanionEvent;

/// <summary>The terminal the user is looking at in Cage changed (null: none).</summary>
public sealed record SessionViewed(string? TerminalId) : CompanionEvent;

/// <summary>A step of a desktop plugin call, from the host's execution layer.</summary>
public sealed record DesktopCall(long Call, string Plugin, string Tool, string Phase, bool FromView, string Detail = "", PointerAction? Pointer = null) : CompanionEvent;

/// <summary>The host's pause, takeover and input hold for desktop plugins. Rev grows with each change (0: unknown).</summary>
public sealed record DesktopControl(ControlState State, bool Hold, long Rev = 0) : CompanionEvent;

/// <summary>The workbench page (re)loaded and takes requests; ones sent to the page before it are lost.</summary>
public sealed record ChannelReady : CompanionEvent;

/// <summary>The live event stream connected or dropped.</summary>
public sealed record SourceConnection(bool Connected, string Detail = "") : CompanionEvent;

/// <summary>Everything the pet knows about one session.</summary>
public sealed class SessionState
{
    public SessionState(SessionInfo info) { Info = info; }
    public SessionInfo Info { get; internal set; }
    public ActivitySnapshot Activity { get; internal set; } = new();
    public WorkKind Kind { get; internal set; } = WorkKind.Idle;
    /// <summary>Short status of what runs now, from the real tool or event.</summary>
    public string Status { get; internal set; } = "";
    /// <summary>Claude's public text of the current turn, cleaned for the desktop.</summary>
    public string Progress { get; internal set; } = "";
    public string? ApprovalSummary { get; internal set; }
    /// <summary>When the session last changed, for ordering.</summary>
    public long ChangedAt { get; internal set; }
    /// <summary>When a turn last ended, for the short completion notice.</summary>
    public long OutcomeAt { get; internal set; }
    public bool UsesDesktop { get; internal set; }
    public List<string> History { get; } = [];
    public bool Busy => Activity.Busy && Kind is not (WorkKind.Closed or WorkKind.Cancelled);
}

/// <summary>
/// Keeps each session's state from its snapshots. Pure and clock-driven, so the
/// rules are testable: snapshots older than the last one seen are dropped (a
/// late event cannot undo a newer state), a new Claude session id in the same
/// terminal starts afresh, and a stop by the user is a cancellation, not a
/// failure.
/// </summary>
public sealed class SessionTracker
{
    private readonly Dictionary<string, SessionState> sessions = new(StringComparer.Ordinal);

    public IReadOnlyCollection<SessionState> Sessions => sessions.Values;
    public SessionState? Find(string? terminalId) => terminalId != null && sessions.TryGetValue(terminalId, out var s) ? s : null;
    public event Action<SessionState, WorkKind>? Changed;

    /// <summary>Applies a snapshot. Returns the session, or null when the snapshot was stale.</summary>
    public SessionState? Apply(SessionActivity e, long now)
    {
        var info = e.Session;
        if (string.IsNullOrEmpty(info.TerminalId)) return null;
        var a = e.Activity;
        if (!sessions.TryGetValue(info.TerminalId, out var state))
        {
            state = new SessionState(info);
            sessions[info.TerminalId] = state;
        }
        else if (state.Info.CliSessionId != info.CliSessionId && info.CliSessionId.Length > 0
            || state.Info.Connection != info.Connection && info.Connection.Length > 0)
        {
            // The terminal now runs another Claude session (/clear, resume), or the same one
            // over a new connection, which counts its events from the start again.
            state = new SessionState(info);
            sessions[info.TerminalId] = state;
        }
        else if (a.Seq < state.Activity.Seq || (a.Seq == state.Activity.Seq && a.Display.Length < state.Activity.Display.Length && a.DisplayId == state.Activity.DisplayId))
        {
            return null; // a late event
        }
        var before = state.Activity;
        var previousKind = state.Kind;
        state.Info = info;
        state.Activity = a;
        state.ChangedAt = now;

        if (a.DisplayId != before.DisplayId && before.Display.Length > 0)
            Remember(state, state.Progress);
        if (a.Display.Length > 0) state.Progress = TextSanitizer.Clean(LastSentences(a.Display), 280);
        if (a.PromptSeq > before.PromptSeq) { if (state.Progress.Length > 0) Remember(state, state.Progress); state.Progress = ""; }

        WorkKind kind;
        string status;
        if (a.Closed) { kind = WorkKind.Closed; status = "会话已结束"; }
        else if (a.Approvals > 0)
        {
            kind = WorkKind.Approval;
            var what = a.ApprovalTool.Length > 0 ? ToolCatalog.Describe(a.ApprovalTool, "").Label : "";
            status = "等待你确认操作…";
            state.ApprovalSummary = what.Length > 0 ? $"Claude 请求：{what}" : "Claude 正在等待你的确认";
        }
        else if (a.Stopped && !a.Busy) { kind = WorkKind.Cancelled; status = "已停止"; }
        else if (a.Failure.Length > 0 && !a.Busy) { kind = WorkKind.Failed; status = FailureText(a.Failure); state.OutcomeAt = now; }
        else if (a.TurnDone > before.TurnDone && !a.Busy && before.Seq > 0) { kind = WorkKind.Succeeded; status = "本轮任务已完成"; state.OutcomeAt = now; }
        else if (!a.Busy)
        {
            // An idle snapshot right after an outcome keeps showing it briefly.
            kind = previousKind is WorkKind.Succeeded or WorkKind.Failed && now - state.OutcomeAt < 8000 ? previousKind : WorkKind.Idle;
            status = kind == WorkKind.Idle ? "" : state.Status;
        }
        else if (a.PromptSeq > before.PromptSeq && a.Tool == null) { kind = WorkKind.Prompted; status = "收到新消息"; }
        else if (a.Tool is { Phase: "running" } tool)
        {
            var d = ToolCatalog.Describe(tool.Name, tool.Detail);
            kind = d.Kind;
            status = d.Status;
            if (kind == WorkKind.Desktop) state.UsesDesktop = true;
        }
        else if (a.Tool is { Phase: "failed" } failed)
        {
            kind = WorkKind.Waiting;
            status = ToolCatalog.Describe(failed.Name, "").Label + "失败，正在调整…";
        }
        else { kind = WorkKind.Waiting; status = a.Display.Length > before.Display.Length ? "正在回复…" : "正在思考…"; }

        if (kind != WorkKind.Approval) state.ApprovalSummary = null;
        if (!a.Busy && kind is WorkKind.Idle or WorkKind.Succeeded or WorkKind.Failed or WorkKind.Cancelled or WorkKind.Closed) state.UsesDesktop = false;
        state.Kind = kind;
        state.Status = status;
        Changed?.Invoke(state, previousKind);
        return state;
    }

    /// <summary>Time passes: a shown outcome settles into idle.</summary>
    public bool Tick(long now)
    {
        var changed = false;
        foreach (var state in sessions.Values)
            if (state.Kind is WorkKind.Succeeded or WorkKind.Failed && !state.Activity.Busy && now - state.OutcomeAt >= 8000)
            {
                var previous = state.Kind;
                state.Kind = WorkKind.Idle;
                state.Status = "";
                changed = true;
                Changed?.Invoke(state, previous);
            }
        return changed;
    }

    public void Remove(string terminalId) => sessions.Remove(terminalId);

    private static void Remember(SessionState state, string text)
    {
        text = text.Replace('\n', ' ').Trim();
        if (text.Length == 0 || state.History.LastOrDefault() == text) return;
        state.History.Add(text);
        if (state.History.Count > 12) state.History.RemoveAt(0);
    }

    /// <summary>The last two sentences or so of a reply: what Claude is saying now.</summary>
    internal static string LastSentences(string text)
    {
        text = text.Replace("\r", "").Trim();
        // Drop code blocks and markdown noise from the desktop view.
        var fence = text.LastIndexOf("```", StringComparison.Ordinal);
        if (fence >= 0 && text[..fence].Split("```").Length % 2 == 0) text = text[..fence]; // an open block
        text = System.Text.RegularExpressions.Regex.Replace(text, "```[\\s\\S]*?```", " ");
        text = System.Text.RegularExpressions.Regex.Replace(text, @"[#*`>|]+", " ");
        var lines = text.Split('\n', StringSplitOptions.RemoveEmptyEntries | StringSplitOptions.TrimEntries).Where(l => l.Length > 1).ToList();
        var joined = string.Join(" ", lines.TakeLast(3));
        return joined.Length > 200 ? "…" + joined[^200..] : joined;
    }

    private static string FailureText(string failure) => failure switch
    {
        "rate_limit" => "已达到使用限额",
        "authentication_failed" or "auth" => "登录状态失效",
        "overloaded" => "服务繁忙，请稍后重试",
        _ => "本轮任务未能完成",
    };
}

/// <summary>How the pet chooses which session it follows and sends to.</summary>
public enum BindingMode { Auto, Viewing, Pinned }

/// <summary>
/// Chooses the bound session. Auto, in order: the session controlling this
/// computer, one waiting for approval, the session the user is viewing, the
/// most recently active busy one, the most recently changed one. A pinned
/// session is kept while it exists. While the user is typing the binding does
/// not change, so a message never goes somewhere other than shown.
/// </summary>
public sealed class SessionBinder
{
    public BindingMode Mode { get; set; } = BindingMode.Auto;
    public string? Pinned { get; set; }
    public string? Viewed { get; set; }
    /// <summary>When false, Auto keeps a still-busy bound session instead of jumping to another.</summary>
    public bool AllowSwitch { get; set; } = true;
    public bool Locked { get; set; }
    public string? Bound { get; private set; }

    /// <summary>Recomputes the bound session. Returns true when it changed.</summary>
    public bool Update(IReadOnlyCollection<SessionState> sessions)
    {
        if (Locked && Bound != null && sessions.Any(s => s.Info.TerminalId == Bound)) return false;
        var live = sessions.Where(s => s.Kind != WorkKind.Closed).ToList();
        string? next = Mode switch
        {
            BindingMode.Pinned => live.FirstOrDefault(s => s.Info.TerminalId == Pinned)?.Info.TerminalId,
            BindingMode.Viewing => live.FirstOrDefault(s => s.Info.TerminalId == Viewed)?.Info.TerminalId,
            _ => Auto(live),
        };
        if (next == Bound) return false;
        Bound = next;
        return true;
    }

    private string? Auto(List<SessionState> live)
    {
        var current = live.FirstOrDefault(s => s.Info.TerminalId == Bound);
        if (!AllowSwitch && current is { Busy: true }) return current.Info.TerminalId;
        return (live.FirstOrDefault(s => s.UsesDesktop && s.Busy)
                ?? live.FirstOrDefault(s => s.Kind == WorkKind.Approval)
                ?? live.FirstOrDefault(s => s.Info.TerminalId == Viewed)
                ?? live.Where(s => s.Busy).MaxBy(s => s.ChangedAt)
                ?? (current?.Busy == false && current.Kind != WorkKind.Closed ? current : null)
                ?? live.MaxBy(s => s.ChangedAt))?.Info.TerminalId;
    }
}
