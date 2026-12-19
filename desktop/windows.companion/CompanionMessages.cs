using System.Text.RegularExpressions;

namespace Cage.Companion;

/// <summary>
/// Queued: waiting here. Sending: handed to the channel. Held: Claude works,
/// and its session keeps the note until the next step takes it. Accepted: the
/// session's channel gave it to Claude. Delivered: the session confirmed that
/// Claude has it. Failed and Cancelled are final.
/// </summary>
public enum MessageStatus { Queued, Sending, Held, Accepted, Delivered, Failed, Cancelled }

/// <summary>A note the user typed for the session that is controlling the computer.</summary>
public sealed class CompanionMessage
{
    internal CompanionMessage(string id, string sessionId, string sessionLabel, string text, DateTimeOffset created)
    { Id = id; SessionId = sessionId; SessionLabel = sessionLabel; Text = text; Created = created; }
    /// <summary>A UUID v4, also the request id the session uses to drop a repeat.</summary>
    public string Id { get; }
    /// <summary>The session it was written for; it is never sent anywhere else.</summary>
    public string SessionId { get; }
    public string SessionLabel { get; }
    public string Text { get; }
    public DateTimeOffset Created { get; }
    public MessageStatus Status { get; internal set; } = MessageStatus.Queued;
    /// <summary>What the channel said about it, shown as the receipt.</summary>
    public string Detail { get; internal set; } = "等待发送";
    public int Attempts { get; internal set; }
    /// <summary>The session refused it because Claude works: not tried again before that changes.</summary>
    internal bool WaitsForIdle { get; set; }
    /// <summary>Not before this time (controller clock), after the channel could not be reached.</summary>
    internal long NotBefore { get; set; }
    /// <summary>The Claude session it was written to; another one in the same terminal does not get it.</summary>
    internal string CliSessionId { get; init; } = "";
    internal bool SeenHeld { get; set; }
    public MessageTrace Trace { get; } = new();
}

/// <summary>
/// When a note passed each point on its way, on this process's monotonic
/// clock, and how long the other processes say they took. Durations from
/// another process or the guest are never mixed with this clock. No text.
/// </summary>
public sealed class MessageTrace
{
    private readonly long start = System.Diagnostics.Stopwatch.GetTimestamp();
    private readonly Dictionary<string, double> marks = new(StringComparer.Ordinal);

    private double Elapsed => System.Diagnostics.Stopwatch.GetElapsedTime(start).TotalMilliseconds;
    /// <summary>Records a point the first time it is passed.</summary>
    public void Mark(string point) => marks.TryAdd(point, Elapsed);
    /// <summary>Records a point again, for the attempt that succeeded.</summary>
    public void Remark(string point) => marks[point] = Elapsed;
    public double? At(string point) => marks.TryGetValue(point, out var value) ? value : null;
    public double? Between(string from, string to) => At(from) is { } a && At(to) is { } b ? b - a : null;
}

/// <summary>
/// Notes wait here in order until the channel takes them. A note is never
/// sent twice: once taken it is Sending until the channel answers.
/// </summary>
public sealed class CompanionMessageQueue
{
    public const int TextLimit = 4000;
    public const int Capacity = 20;
    private readonly List<CompanionMessage> items = [];
    public event Action? Changed;

    public IReadOnlyList<CompanionMessage> Items => items;
    public int Waiting => items.Count(m => m.Status is MessageStatus.Queued or MessageStatus.Sending);
    /// <summary>Notes for a session that Claude does not have yet, wherever they wait.</summary>
    public int Pending(string sessionId) => items.Count(m => m.SessionId == sessionId && m.Status is MessageStatus.Queued or MessageStatus.Sending or MessageStatus.Held);

    public CompanionMessage Enqueue(string text, DateTimeOffset now) => Enqueue("", "", text, now);

    public CompanionMessage Enqueue(string sessionId, string sessionLabel, string text, DateTimeOffset now, string cliSessionId = "")
    {
        text = (text ?? "").Replace("\r\n", "\n").Trim();
        if (text.Length == 0) throw new ArgumentException("消息为空");
        if (text.Length > TextLimit) throw new ArgumentException($"消息超过 {TextLimit} 字");
        if (Waiting >= Capacity) throw new InvalidOperationException("待发送的消息太多，请稍后再试");
        var message = new CompanionMessage(Guid.NewGuid().ToString(), sessionId, sessionLabel, text, now) { CliSessionId = cliSessionId };
        items.Add(message);
        // Keep the history short; finished notes go first.
        while (items.Count > 50 && items.FindIndex(m => m.Status is MessageStatus.Delivered or MessageStatus.Failed or MessageStatus.Cancelled) is var i and >= 0) items.RemoveAt(i);
        Changed?.Invoke();
        return message;
    }

    /// <summary>The oldest queued note, now marked Sending; null when one is already in flight or none waits.</summary>
    public CompanionMessage? TakeNext() => TakeNext(_ => true);

    /// <summary>
    /// The oldest queued note that may go now. Notes keep their order per
    /// session, one in flight each; a session that does not answer does not
    /// hold up another one's notes.
    /// </summary>
    public CompanionMessage? TakeNext(Func<CompanionMessage, bool> ready)
    {
        var next = items.Where(m => m.Status is MessageStatus.Queued or MessageStatus.Sending).GroupBy(m => m.SessionId)
            .Select(g => g.Any(m => m.Status == MessageStatus.Sending) ? null : g.First())
            .OfType<CompanionMessage>().Where(ready).MinBy(m => m.Created);
        if (next == null) return null;
        next.Status = MessageStatus.Sending;
        next.Attempts++;
        next.Detail = "正在发送";
        Changed?.Invoke();
        return next;
    }

    /// <summary>The channel took it; it is not yet confirmed as read by Claude.</summary>
    public void Accepted(string id, string detail) => Update(id, MessageStatus.Accepted, detail);

    /// <summary>The session keeps it until Claude's next step.</summary>
    public void Held(string id, string detail) => Update(id, MessageStatus.Held, detail);

    /// <summary>Claude has it (the session reported this request id).</summary>
    public CompanionMessage? Confirm(string sessionId, string requestId)
    {
        var message = items.FirstOrDefault(m => m.Id == requestId && m.SessionId == sessionId
            && m.Status is MessageStatus.Accepted or MessageStatus.Sending or MessageStatus.Held);
        if (message == null) return null;
        message.Status = MessageStatus.Delivered;
        message.Detail = "已确认送达";
        Changed?.Invoke();
        return message;
    }

    /// <summary>
    /// What a session says it still keeps. A held note that left its list
    /// without being confirmed went out with the end of the turn; one written
    /// to a Claude session the terminal no longer runs did not arrive.
    /// </summary>
    public void Reconcile(string sessionId, string cliSessionId, IReadOnlyCollection<string> held)
    {
        var any = false;
        foreach (var message in items.Where(m => m.SessionId == sessionId && m.Status == MessageStatus.Held))
        {
            if (message.CliSessionId.Length > 0 && cliSessionId.Length > 0 && message.CliSessionId != cliSessionId)
            {
                message.Status = MessageStatus.Failed;
                message.Detail = "会话已切换，Claude 未收到";
                any = true;
            }
            else if (held.Contains(message.Id)) message.SeenHeld = true;
            else if (message.SeenHeld)
            {
                message.Status = MessageStatus.Accepted;
                message.Detail = "已交给 Claude";
                any = true;
            }
        }
        if (any) Changed?.Invoke();
    }

    /// <summary>Something changed for the better, such as a turn that ended: notes that were put off may try at once.</summary>
    public void Wake(string? sessionId = null)
    {
        foreach (var message in items.Where(m => m.Status == MessageStatus.Queued && (sessionId == null || m.SessionId == sessionId)))
        {
            message.WaitsForIdle = false;
            message.NotBefore = 0;
        }
    }

    /// <summary>When the next put-off note may try again, or null.</summary>
    public long? NextTry => items.Where(m => m.Status == MessageStatus.Queued && !m.WaitsForIdle && m.NotBefore > 0).Min(m => (long?)m.NotBefore);

    /// <summary>Cancels a note not yet handed to the channel.</summary>
    public bool Cancel(string id)
    {
        var message = items.FirstOrDefault(m => m.Id == id && m.Status == MessageStatus.Queued);
        if (message == null) return false;
        message.Status = MessageStatus.Cancelled;
        message.Detail = "已取消";
        Changed?.Invoke();
        return true;
    }

    /// <summary>A session went away: its unsent notes fail instead of going elsewhere.</summary>
    public void SessionGone(string sessionId)
    {
        var any = false;
        foreach (var message in items.Where(m => m.SessionId == sessionId && m.Status is MessageStatus.Queued or MessageStatus.Held))
        {
            message.Status = MessageStatus.Failed;
            message.Detail = "会话已结束，Claude 未收到";
            any = true;
        }
        if (any) Changed?.Invoke();
    }

    public void Delivered(string id, string detail) => Update(id, MessageStatus.Delivered, detail);

    /// <summary>The channel could not take it now; it waits again at the front.</summary>
    public void Deferred(string id, string detail) => Update(id, MessageStatus.Queued, detail);

    public void Failed(string id, string detail) => Update(id, MessageStatus.Failed, detail);

    public bool Retry(string id)
    {
        var message = items.FirstOrDefault(m => m.Id == id && m.Status == MessageStatus.Failed);
        if (message == null) return false;
        message.Status = MessageStatus.Queued;
        message.Detail = "等待重新发送";
        message.Attempts = 0;
        message.WaitsForIdle = message.SeenHeld = false;
        message.NotBefore = 0;
        Changed?.Invoke();
        return true;
    }

    public void Clear() { items.Clear(); Changed?.Invoke(); }

    private void Update(string id, MessageStatus status, string detail)
    {
        var message = items.FirstOrDefault(m => m.Id == id);
        if (message == null || message.Status != MessageStatus.Sending) return;
        message.Status = status;
        message.Detail = detail;
        Changed?.Invoke();
    }
}

/// <summary>
/// Keeps secrets and raw input out of the bubble: passwords, codes, keys and
/// long opaque strings are masked, and text is kept short.
/// </summary>
public static partial class TextSanitizer
{
    public const int Limit = 600;

    [GeneratedRegex(@"(?i)(密码|口令|password|passwd|pwd|验证码|校验码|otp|token|secret|api[_ -]?key|密钥)(\s*[:：=是为]\s*|\s+)(\S+)")]
    private static partial Regex LabelledSecret();

    [GeneratedRegex(@"\b(sk-[A-Za-z0-9_\-]{8,}|gh[pousr]_[A-Za-z0-9]{12,}|xox[abprs]-[A-Za-z0-9\-]{8,}|AKIA[0-9A-Z]{12,}|eyJ[A-Za-z0-9_\-]{10,}\.[A-Za-z0-9_\-.]+)")]
    private static partial Regex KnownKey();

    [GeneratedRegex(@"[A-Za-z0-9+/_\-]{32,}={0,2}")]
    private static partial Regex LongOpaque();

    [GeneratedRegex(@"[ \t]{2,}")]
    private static partial Regex Spaces();

    public static string Clean(string? text, int limit = Limit)
    {
        if (string.IsNullOrEmpty(text)) return "";
        var chars = text.Where(c => c == '\n' || !char.IsControl(c)).ToArray();
        var result = new string(chars);
        result = LabelledSecret().Replace(result, m => m.Groups[1].Value + m.Groups[2].Value + "•••");
        result = KnownKey().Replace(result, "•••");
        result = LongOpaque().Replace(result, "•••");
        result = Spaces().Replace(result, " ");
        if (result.Length > limit) result = result[..(limit - 1)].TrimEnd() + "…";
        return result;
    }
}
