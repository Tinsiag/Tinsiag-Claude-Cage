namespace Cage.Companion;

/// <summary>
/// The host's input hold as this controller wants it: on while the input panel
/// is open, off otherwise. Wanted and confirmed are separate: a release counts
/// only once the host has answered it, and is asked again until then.
///
/// Every request carries this controller's id and a growing number, and the
/// host drops a request overtaken by a newer one, so quick opening, sending
/// and reopening always ends in the newest wish whatever order requests arrive
/// in. At the host the hold is a lease renewed by <see cref="Renew"/>: one left
/// by a crashed window ends by itself. Used on the UI thread.
/// </summary>
public sealed class InputHold
{
    private readonly Func<ICompanionChannel> channel;
    private readonly Action<string> log;
    private readonly CancellationToken lifetime;
    private readonly int firstRetryMs;
    private long seq;
    private bool confirmed = true; // nothing is held before the first request
    private int failures;

    public InputHold(Func<ICompanionChannel> channel, Action<string> log, CancellationToken lifetime, int firstRetryMs = 250)
    {
        this.channel = channel;
        this.log = log;
        this.lifetime = lifetime;
        this.firstRetryMs = firstRetryMs;
    }

    /// <summary>Names this controller at the host, so that it never inherits or ends another's hold.</summary>
    public string Owner { get; } = Guid.NewGuid().ToString("N");
    /// <summary>The panel is open.</summary>
    public bool Wanted { get; private set; }
    /// <summary>The panel is closed and the host confirmed that it let go.</summary>
    public bool Released => !Wanted && confirmed;
    /// <summary>The host confirmed a change.</summary>
    public event Action? Confirmed;

    /// <summary>Starts or ends the hold. Repeating the current wish does nothing: a pending request retries by itself.</summary>
    public void Set(bool hold)
    {
        if (Wanted == hold) return;
        Wanted = hold;
        failures = 0;
        Push();
    }

    /// <summary>Keeps the lease while the panel is open.</summary>
    public void Renew() { if (Wanted && confirmed) Push(); }

    /// <summary>Tells the host again after a reload or reconnect, when earlier requests may be lost.</summary>
    public void Resync()
    {
        failures = 0;
        Push();
    }

    private void Push()
    {
        confirmed = false;
        _ = Send(++seq, Wanted);
    }

    private async Task Send(long number, bool hold)
    {
        bool accepted;
        try { accepted = await channel().SetInputHoldAsync(Owner, number, hold, lifetime); }
        catch (OperationCanceledException) when (lifetime.IsCancellationRequested) { return; }
        catch (Exception error) when (error is InvalidOperationException or OperationCanceledException) { accepted = false; }
        if (number != seq || lifetime.IsCancellationRequested) return; // a newer request speaks for us
        if (accepted)
        {
            if (failures > 0) log(hold ? "输入保护已重新同步" : "输入保护已确认解除");
            failures = 0;
            confirmed = true;
            Confirmed?.Invoke();
            return;
        }
        if (failures++ == 0) log(hold ? "输入保护尚未生效，正在重试" : "尚未确认解除输入保护，正在重试");
        try { await Task.Delay(Math.Min(firstRetryMs << Math.Min(failures - 1, 4), 4000), lifetime); }
        catch (OperationCanceledException) { return; }
        if (number == seq) Push();
    }
}
