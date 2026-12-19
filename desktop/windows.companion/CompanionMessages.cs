using System.Text.RegularExpressions;

namespace Cage.Companion;

/// <summary>
/// Queued: waiting (the session is busy, or another note is in flight).
/// Sending: handed to the channel. Accepted: the session's channel took it.
/// Delivered: Claude took it as a prompt. Failed and Cancelled are final.
/// </summary>
public enum MessageStatus { Queued, Sending, Accepted, Delivered, Failed, Cancelled }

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
    public bool Busy => items.Any(m => m.Status == MessageStatus.Sending);

    public CompanionMessage Enqueue(string text, DateTimeOffset now) => Enqueue("", "", text, now);

    public CompanionMessage Enqueue(string sessionId, string sessionLabel, string text, DateTimeOffset now)
    {
        text = (text ?? "").Replace("\r\n", "\n").Trim();
        if (text.Length == 0) throw new ArgumentException("消息为空");
        if (text.Length > TextLimit) throw new ArgumentException($"消息超过 {TextLimit} 字");
        if (Waiting >= Capacity) throw new InvalidOperationException("待发送的消息太多，请稍后再试");
        var message = new CompanionMessage(Guid.NewGuid().ToString(), sessionId, sessionLabel, text, now);
        items.Add(message);
        // Keep the history short; finished notes go first.
        while (items.Count > 50 && items.FindIndex(m => m.Status is MessageStatus.Delivered or MessageStatus.Failed or MessageStatus.Cancelled) is var i and >= 0) items.RemoveAt(i);
        Changed?.Invoke();
        return message;
    }

    /// <summary>The oldest queued note, now marked Sending; null when one is already in flight or none waits.</summary>
    public CompanionMessage? TakeNext() => TakeNext(_ => true);

    /// <summary>The oldest queued note whose session may receive now. Notes keep their order per session.</summary>
    public CompanionMessage? TakeNext(Func<string, bool> sessionReady)
    {
        if (Busy) return null;
        var next = items.Where(m => m.Status == MessageStatus.Queued).GroupBy(m => m.SessionId)
            .Select(g => g.First()).Where(m => sessionReady(m.SessionId)).MinBy(m => m.Created);
        if (next == null) return null;
        next.Status = MessageStatus.Sending;
        next.Attempts++;
        next.Detail = "正在发送";
        Changed?.Invoke();
        return next;
    }

    /// <summary>The channel took it; it is not yet confirmed as read by Claude.</summary>
    public void Accepted(string id, string detail) => Update(id, MessageStatus.Accepted, detail);

    /// <summary>Claude took it as a prompt (the session reported this request id).</summary>
    public bool Confirm(string sessionId, string requestId)
    {
        var message = items.FirstOrDefault(m => m.Id == requestId && m.SessionId == sessionId && m.Status is MessageStatus.Accepted or MessageStatus.Sending);
        if (message == null) return false;
        message.Status = MessageStatus.Delivered;
        message.Detail = "Claude 已收到";
        Changed?.Invoke();
        return true;
    }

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
        foreach (var message in items.Where(m => m.SessionId == sessionId && m.Status == MessageStatus.Queued))
        {
            message.Status = MessageStatus.Failed;
            message.Detail = "会话已结束，未发送";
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
