using System.Collections.Concurrent;
using System.Text.Json;

namespace Cage.Companion;

/// <summary>
/// The events of GET /api/companion/events, as the workbench page forwards
/// them: "activity" (a session's state from its hooks), "desktop" (a step of
/// a desktop plugin call at the host) and "desktop-control" (pause, takeover,
/// input hold). Anything else, or anything malformed, is ignored.
/// </summary>
public static class CompanionProtocol
{
    public static CompanionEvent? Parse(JsonElement e)
    {
        if (e.ValueKind != JsonValueKind.Object) return null;
        switch (Text(e, "kind"))
        {
            case "activity":
            {
                var terminal = Text(e, "terminal_id");
                if (terminal.Length == 0 || !e.TryGetProperty("activity", out var a) || a.ValueKind != JsonValueKind.Object) return null;
                var info = new SessionInfo(terminal, Text(e, "session_id"), Text(e, "cli_session_id"), Text(e, "connection"),
                    TextSanitizer.Clean(Text(e, "terminal_title"), 60), TextSanitizer.Clean(Text(e, "workspace_name"), 40));
                ToolSnapshot? tool = null;
                if (a.TryGetProperty("tool", out var t) && t.ValueKind == JsonValueKind.Object && Text(t, "name").Length > 0)
                    tool = new ToolSnapshot(Text(t, "name"), Text(t, "id"), Text(t, "phase"), Text(t, "detail"));
                return new SessionActivity(info, new ActivitySnapshot
                {
                    Seq = Number(a, "seq"),
                    Busy = Bool(a, "busy"),
                    Tool = tool,
                    DisplayId = Text(a, "display_id"),
                    Display = Text(a, "display"),
                    Approvals = (int)Number(a, "approvals"),
                    ApprovalTool = Text(a, "approval_tool"),
                    TurnDone = Number(a, "turn_done"),
                    PromptSeq = Number(a, "prompt_seq"),
                    Stopped = Bool(a, "stopped"),
                    Failure = Text(a, "failure"),
                    Closed = Bool(a, "closed"),
                    PendingSend = Text(a, "pending_send"),
                    DeliveredRequest = Text(a, "delivered_request"),
                    HeldRequests = Texts(a, "held_requests"),
                    DeliveredRequests = Texts(a, "delivered_requests"),
                    DeliveryMs = Number(a, "delivery_ms"),
                });
            }
            case "desktop":
            {
                var tool = Text(e, "tool");
                var phase = Text(e, "phase");
                if (tool.Length == 0 || phase.Length == 0) return null;
                return new DesktopCall(Number(e, "call"), Text(e, "plugin"), tool, phase, Bool(e, "from_view"), TextSanitizer.Clean(Text(e, "detail"), 160),
                    e.TryGetProperty("pointer", out var pointer) ? PointerAction.Parse(pointer) : null);
            }
            case "desktop-control":
                return new DesktopControl(Text(e, "state") switch
                {
                    "paused" => ControlState.Paused,
                    "taken_over" => ControlState.TakenOver,
                    _ => ControlState.Running,
                }, Bool(e, "hold"), Number(e, "rev"));
        }
        return null;
    }

    internal static string Text(JsonElement e, string name) =>
        e.ValueKind == JsonValueKind.Object && e.TryGetProperty(name, out var v) && v.ValueKind == JsonValueKind.String ? v.GetString() ?? "" : "";

    internal static long Number(JsonElement e, string name) =>
        e.TryGetProperty(name, out var v) && v.ValueKind == JsonValueKind.Number && v.TryGetInt64(out var n) ? n : 0;

    internal static double Real(JsonElement e, string name) => RealOrNull(e, name) ?? 0;

    internal static double? RealOrNull(JsonElement e, string name) =>
        e.ValueKind == JsonValueKind.Object && e.TryGetProperty(name, out var v) && v.ValueKind == JsonValueKind.Number && v.TryGetDouble(out var n) && double.IsFinite(n) ? n : null;

    private static IReadOnlyList<string> Texts(JsonElement e, string name) =>
        e.TryGetProperty(name, out var v) && v.ValueKind == JsonValueKind.Array
            ? v.EnumerateArray().Where(i => i.ValueKind == JsonValueKind.String).Select(i => i.GetString() ?? "").Take(32).ToList() : [];

    private static bool Bool(JsonElement e, string name) =>
        e.TryGetProperty(name, out var v) && v.ValueKind == JsonValueKind.True;
}

/// <summary>
/// The companion's link to Cage through the workbench page: events arrive by
/// <see cref="Receive"/>, and requests go out as JSON commands the page runs
/// with its own authenticated API, answered by id through <see cref="Reply"/>.
/// The shell holds no session credentials.
/// </summary>
public sealed class ShellBridge : ICompanionEventSource, ICompanionChannel
{
    private readonly Action<string> post;
    private readonly ConcurrentDictionary<string, TaskCompletionSource<JsonElement>> pending = new();
    private readonly TimeSpan timeout;
    private bool ready;

    /// <param name="post">Hands a command (JSON) to the page.</param>
    public ShellBridge(Action<string> post, TimeSpan? timeout = null)
    {
        this.post = post;
        this.timeout = timeout ?? TimeSpan.FromSeconds(20);
    }

    public string Label => "Cage";
    public bool IsSimulated => false;
    /// <summary>The page bridge is up: notes can be sent and desktop control is enforced at the host.</summary>
    public bool CanSend => ready;
    public bool SupportsDesktopControl => ready;
    public event Action<CompanionEvent>? Received;
    /// <summary>The terminal the user asked to open (double click); the shell also brings its window forward.</summary>
    public event Action<string?>? OpenRequested;

    /// <summary>One message from the page's "companion" native call.</summary>
    public void Receive(string operation, JsonElement message)
    {
        switch (operation)
        {
            case "ready":
                // A new page: what was asked of the one before will not be answered.
                FailPending();
                ready = true;
                Received?.Invoke(new ChannelReady());
                break;
            case "closed":
                Disconnected();
                break;
            case "connection":
                var connected = message.TryGetProperty("connected", out var c) && c.ValueKind == JsonValueKind.True;
                Received?.Invoke(new SourceConnection(connected));
                break;
            case "viewed":
                var id = CompanionProtocol.Text(message, "terminal_id");
                Received?.Invoke(new SessionViewed(id.Length > 0 ? id : null));
                break;
            case "event":
                if (message.TryGetProperty("event", out var payload) && CompanionProtocol.Parse(payload) is { } parsed) Received?.Invoke(parsed);
                break;
            case "reply":
                Reply(message);
                break;
        }
    }

    /// <summary>The page answered a command.</summary>
    public void Reply(JsonElement message)
    {
        var id = CompanionProtocol.Text(message, "id");
        if (!pending.TryRemove(id, out var waiting)) return;
        if (message.TryGetProperty("error", out var error) && error.ValueKind == JsonValueKind.String)
            waiting.TrySetException(new InvalidOperationException(error.GetString()));
        else
            waiting.TrySetResult(message.TryGetProperty("result", out var result) ? result.Clone() : default);
    }

    /// <summary>The page went away (reload, sign-out): nothing can be answered any more.</summary>
    public void Disconnected()
    {
        ready = false;
        FailPending();
        Received?.Invoke(new SourceConnection(false));
    }

    private void FailPending()
    {
        foreach (var id in pending.Keys)
            if (pending.TryRemove(id, out var waiting)) waiting.TrySetException(new InvalidOperationException("与 Cage 工作台的连接已断开"));
    }

    private async Task<JsonElement> Command(object command, CancellationToken cancellation, TimeSpan? within = null)
    {
        var id = Guid.NewGuid().ToString();
        var waiting = new TaskCompletionSource<JsonElement>(TaskCreationOptions.RunContinuationsAsynchronously);
        pending[id] = waiting;
        var json = JsonSerializer.Serialize(command);
        // Insert the id without a second serializer pass over the payload.
        post(json.Insert(1, $"\"id\":\"{id}\","));
        using var limit = CancellationTokenSource.CreateLinkedTokenSource(cancellation);
        limit.CancelAfter(within ?? timeout);
        try { return await waiting.Task.WaitAsync(limit.Token); }
        finally { pending.TryRemove(id, out _); }
    }

    public async Task<DeliveryResult> SendAsync(string sessionId, string messageId, string text, CancellationToken cancellation)
    {
        if (!ready) return DeliveryResult.Unavailable("正在连接 Cage");
        var started = System.Diagnostics.Stopwatch.GetTimestamp();
        JsonElement result;
        try { result = await Command(new { type = "send", session_id = sessionId, request_id = messageId, text }, cancellation); }
        catch (OperationCanceledException) when (!cancellation.IsCancellationRequested)
        {
            // No answer in time: the same request id is safe to send again.
            return DeliveryResult.Unavailable("Cage 暂未响应");
        }
        catch (InvalidOperationException error) { return DeliveryResult.Unavailable(error.Message); }
        var t = result.ValueKind == JsonValueKind.Object && result.TryGetProperty("timing", out var parts) ? parts : default;
        var timing = new DeliveryTiming(System.Diagnostics.Stopwatch.GetElapsedTime(started).TotalMilliseconds, CompanionProtocol.Real(result, "page_ms"),
            CompanionProtocol.Real(t, "total_ms"), CompanionProtocol.Real(t, "lock_ms"), CompanionProtocol.Real(t, "guest_ms"), CompanionProtocol.Real(t, "channel_ms"));
        var detail = CompanionProtocol.Text(result, "detail");
        return CompanionProtocol.Text(result, "outcome") switch
        {
            "accepted" => DeliveryResult.Accepted(detail.Length > 0 ? detail : "已交给 Claude"),
            "held" => DeliveryResult.Held(detail.Length > 0 ? detail : "Claude 正在工作，完成当前步骤后收到"),
            "busy" => DeliveryResult.Busy(detail.Length > 0 ? detail : "Claude 正在执行任务"),
            "unavailable" => DeliveryResult.Unavailable(detail.Length > 0 ? detail : "暂时无法连接会话"),
            _ => DeliveryResult.Failed(detail.Length > 0 ? detail : "发送失败"),
        } with { Timing = timing };
    }

    public async Task<bool> RequestAsync(ControlState state, CancellationToken cancellation)
    {
        if (!ready) return false;
        var name = state switch { ControlState.Paused => "paused", ControlState.TakenOver => "taken_over", _ => "running" };
        try
        {
            var result = await Command(new { type = "control", state = name }, cancellation);
            if (CompanionProtocol.Parse(result) is DesktopControl control) Received?.Invoke(control);
            return true;
        }
        catch (Exception error) when (error is InvalidOperationException or OperationCanceledException) { return false; }
    }

    public async Task<bool> SetInputHoldAsync(string owner, long seq, bool hold, CancellationToken cancellation)
    {
        if (!ready) return false;
        try
        {
            // Well inside the host's lease, so that a lost answer is retried before the hold lapses.
            var result = await Command(new { type = "hold", hold, owner, seq }, cancellation, HoldAnswer < timeout ? HoldAnswer : timeout);
            if (CompanionProtocol.Parse(result) is not DesktopControl control) return false;
            Received?.Invoke(control);
            return CompanionProtocol.Number(result, "hold_seq") == seq;
        }
        catch (Exception error) when (error is InvalidOperationException or OperationCanceledException) { return false; }
    }

    private static readonly TimeSpan HoldAnswer = TimeSpan.FromSeconds(4);

    public void OpenSession(string? terminalId)
    {
        OpenRequested?.Invoke(terminalId);
        if (ready && terminalId != null) _ = Command(new { type = "open", terminal_id = terminalId }, CancellationToken.None).ContinueWith(_ => { });
    }

    public void Dispose() => Disconnected();
}
