using System.Diagnostics;
using System.Text.Json;

namespace Cage.Windows;

/// <summary>
/// The desktop pet without the Cage window, for <c>cage claude</c> in a
/// terminal (<c>Cage.exe --companion</c>). It shows while such a terminal is
/// open and its switch is on, and steps aside while the Cage window runs,
/// which shows the same pet itself. Events and requests go through
/// <c>cage.exe companion-bridge</c> in place of the workbench page.
/// </summary>
internal sealed class TerminalCompanion : ApplicationContext
{
    // Set by internal/workbench/host_cli_pet_windows.go: the name of an object
    // that exists while a terminal of this profile runs cage claude.
    private const string TerminalsVariable = "CAGE_COMPANION_TERMINALS";
    private const int WatchMs = 500, BridgeRestartMs = 5000;

    private readonly string terminals, desktop;
    // Never shown: it owns dialogs and gives this thread its message queue.
    private readonly Form owner = new() { ShowInTaskbar = false };
    private readonly System.Windows.Forms.Timer watch = new() { Interval = WatchMs };
    private CompanionHost? host;
    private Process? bridge;
    private long bridgeStarted;

    /// <param name="key">This user's and profile's instance key; the Cage window holds the mutex named after it.</param>
    public static int Run(string key)
    {
        var terminals = Environment.GetEnvironmentVariable(TerminalsVariable);
        // Not inherited by a Cage window opened from the pet.
        Environment.SetEnvironmentVariable(TerminalsVariable, null);
        // A terminal over SSH has no desktop to show the pet on.
        if (string.IsNullOrEmpty(terminals) || !Environment.UserInteractive) return 2;
        using var single = new Mutex(false, @"Local\Cage-companion-" + key);
        try
        {
            // The pet that runs also serves this terminal, unless it was just
            // leaving with the last one: then it is gone well within this time.
            if (!single.WaitOne(TimeSpan.FromMilliseconds(WatchMs * 6))) return 0;
        }
        catch (AbandonedMutexException) { }
        using (var context = new TerminalCompanion(terminals, @"Local\Cage-" + key)) Application.Run(context);
        single.ReleaseMutex(); // after the pet has gone from the screen
        return 0;
    }

    private TerminalCompanion(string terminals, string desktop)
    {
        this.terminals = terminals;
        this.desktop = desktop;
        _ = owner.Handle;
        watch.Tick += (_, _) => Watch();
        watch.Start();
    }

    private void Watch()
    {
        if (!TerminalOpen(terminals)) { ExitThread(); return; }
        if (WindowRuns(desktop)) { Leave(); return; }
        if (host == null)
        {
            var next = new CompanionHost(owner, Send, OpenCage);
            next.EnabledChanged += enabled => { if (!enabled) ExitThread(); };
            host = next;
            next.Start();
            if (!next.Enabled) { ExitThread(); return; }
        }
        if ((bridge == null || bridge.HasExited) && (bridgeStarted == 0 || Environment.TickCount64 - bridgeStarted >= BridgeRestartMs)) StartBridge();
    }

    // Another elevation's object cannot be opened, but it is there.
    private static bool TerminalOpen(string name)
    {
        try
        {
            if (!EventWaitHandle.TryOpenExisting(name, out var found)) return false;
            found.Dispose();
            return true;
        }
        catch (UnauthorizedAccessException) { return true; }
    }

    private static bool WindowRuns(string name)
    {
        try
        {
            if (!Mutex.TryOpenExisting(name, out var found)) return false;
            found.Dispose();
            return true;
        }
        catch (UnauthorizedAccessException) { return true; }
    }

    private void StartBridge()
    {
        bridgeStarted = Environment.TickCount64;
        bridge?.Dispose();
        bridge = null;
        var start = Backend.StartInfo(Backend.Executable, "companion-bridge");
        start.RedirectStandardInput = true;
        try { bridge = Process.Start(start); }
        catch (System.ComponentModel.Win32Exception error) { _ = Backend.Report("companion bridge: " + error.Message); }
        if (bridge != null) _ = Follow(bridge);
    }

    /// <summary>Hands the bridge's messages to the pet, on the UI thread, until the bridge ends.</summary>
    private async Task Follow(Process process)
    {
        try
        {
            _ = Backend.Drain(process.StandardError, CancellationToken.None);
            while (await process.StandardOutput.ReadLineAsync() is { } line)
            {
                // Read a bridge that was let go to its end, or it could not finish.
                if (!ReferenceEquals(process, bridge)) continue;
                using var message = JsonDocument.Parse(line);
                host?.Handle(message.RootElement);
            }
        }
        catch (Exception error) when (error is IOException or JsonException or ObjectDisposedException or InvalidOperationException)
        {
            _ = Backend.Report("companion bridge: " + error.Message);
        }
        if (!ReferenceEquals(process, bridge)) return;
        using var closed = JsonDocument.Parse("""{"operation":"closed"}""");
        host?.Handle(closed.RootElement);
    }

    private void Send(string command)
    {
        // An unanswered request times out in the pet, which then tries again.
        try { bridge?.StandardInput.WriteLine(command); }
        catch (Exception error) when (error is IOException or InvalidOperationException) { }
    }

    /// <summary>A double click on the pet: opens the Cage window, whose own pet takes over.</summary>
    private static void OpenCage()
    {
        try { using var _ = Process.Start(new ProcessStartInfo(Environment.ProcessPath!) { UseShellExecute = false, WorkingDirectory = AppContext.BaseDirectory }); }
        catch (System.ComponentModel.Win32Exception error) { _ = Backend.Report("companion open: " + error.Message); }
    }

    /// <summary>Removes the pet. The bridge finishes the last requests, such as releasing an input hold, and ends with its input.</summary>
    private void Leave()
    {
        host?.Dispose();
        host = null;
        var last = bridge;
        bridge = null;
        bridgeStarted = 0;
        if (last == null) return;
        try { last.StandardInput.Close(); }
        catch (Exception error) when (error is IOException or InvalidOperationException) { }
        last.Dispose();
    }

    protected override void Dispose(bool disposing)
    {
        if (disposing) { watch.Dispose(); Leave(); owner.Dispose(); }
        base.Dispose(disposing);
    }
}
