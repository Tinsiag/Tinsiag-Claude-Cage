namespace Cage.Companion;

/// <summary>
/// Where companion events come from. The dev harness's simulated source and
/// Cage's real source (session hooks and host tool calls) implement this, and
/// both drive the same controller.
/// </summary>
public interface ICompanionEventSource : IDisposable
{
    /// <summary>Shown to the user.</summary>
    string Label { get; }
    /// <summary>True when nothing real is behind the events; the UI says so.</summary>
    bool IsSimulated { get; }
    /// <summary>Raised on any thread.</summary>
    event Action<CompanionEvent>? Received;
}

public enum DeliveryOutcome
{
    /// <summary>The session's channel took it; Claude has not necessarily read it yet.</summary>
    Accepted,
    /// <summary>Claude works; the session keeps it and hands it over at the next step, or when the turn ends.</summary>
    Held,
    /// <summary>The session is working and cannot keep it; try again when its turn ends.</summary>
    Busy,
    /// <summary>Nothing reached the session (a connection starting, another operation running); try again soon.</summary>
    Unavailable,
    /// <summary>It cannot be sent (session gone, refused).</summary>
    Failed,
}

/// <summary>The answer to sending a note.</summary>
public sealed record DeliveryResult(DeliveryOutcome Outcome, string Detail)
{
    /// <summary>How long the parts of the way took, for the diagnostics.</summary>
    public DeliveryTiming? Timing { get; init; }
    public static DeliveryResult Held(string detail) => new(DeliveryOutcome.Held, detail);
    public static DeliveryResult Unavailable(string detail) => new(DeliveryOutcome.Unavailable, detail);
    public static DeliveryResult Accepted(string detail) => new(DeliveryOutcome.Accepted, detail);
    public static DeliveryResult Busy(string detail) => new(DeliveryOutcome.Busy, detail);
    public static DeliveryResult Failed(string detail) => new(DeliveryOutcome.Failed, detail);
}

/// <summary>
/// Milliseconds, each measured by one process on its own monotonic clock:
/// the whole command here, the page's request, Cage's handler, its wait for
/// another operation, its round trip to the guest, and the session's channel.
/// Each contains the next ones.
/// </summary>
public sealed record DeliveryTiming(double Command, double Page, double Handler, double Lock, double Guest, double Channel);

/// <summary>
/// The way back to the sessions: notes from the user, and pause, resume and
/// takeover of desktop control. Desktop control is enforced by the host before
/// any desktop tool runs; the companion only asks.
/// </summary>
public interface ICompanionChannel
{
    bool IsSimulated { get; }
    string Label { get; }
    /// <summary>False while nothing can be sent anywhere (no Cage window bridge).</summary>
    bool CanSend { get; }
    /// <summary>True only when pause and takeover really stop desktop tools at the host.</summary>
    bool SupportsDesktopControl { get; }
    /// <summary>Sends a note to the session with this Cage session id, as a user message of that session.</summary>
    Task<DeliveryResult> SendAsync(string sessionId, string messageId, string text, CancellationToken cancellation);
    /// <summary>Asks the host for a desktop control state; it reports back with a DesktopControl event.</summary>
    Task<bool> RequestAsync(ControlState state, CancellationToken cancellation);
    /// <summary>
    /// Starts, renews or ends the host's hold on desktop tools while the user types (see <see cref="InputHold"/>).
    /// True only when the host applied this very request.
    /// </summary>
    Task<bool> SetInputHoldAsync(string owner, long seq, bool hold, CancellationToken cancellation);
    /// <summary>Brings Cage forward on this terminal (double click).</summary>
    void OpenSession(string? terminalId);
}

/// <summary>A channel with nothing behind it.</summary>
public sealed class UnboundChannel : ICompanionChannel
{
    public bool IsSimulated => false;
    public bool CanSend => false;
    public bool SupportsDesktopControl => false;
    public string Label => "未连接";
    public Task<DeliveryResult> SendAsync(string sessionId, string messageId, string text, CancellationToken cancellation) =>
        Task.FromResult(DeliveryResult.Failed("没有可发送的会话"));
    public Task<bool> RequestAsync(ControlState state, CancellationToken cancellation) => Task.FromResult(false);
    public Task<bool> SetInputHoldAsync(string owner, long seq, bool hold, CancellationToken cancellation) => Task.FromResult(true); // no host, nothing held
    public void OpenSession(string? terminalId) { }
}
