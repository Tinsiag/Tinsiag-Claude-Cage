using Cage.Companion;

namespace Cage.Companion.Dev;

/// <summary>
/// Simulated Cage sessions and host desktop calls, in the same protocol as the
/// real source (session snapshots, desktop call steps, control state). Nothing
/// here sends input to other programs or talks to Claude.
/// </summary>
public sealed class MockEventSource : ICompanionEventSource, ICompanionChannel
{
    /// <summary>One simulated session and its live snapshot.</summary>
    public sealed class Session
    {
        private readonly MockEventSource owner;
        internal Session(MockEventSource owner, string title, string workspace)
        {
            this.owner = owner;
            Info = new SessionInfo("term-" + Guid.NewGuid().ToString("N")[..8], Guid.NewGuid().ToString(), Guid.NewGuid().ToString(), Guid.NewGuid().ToString("N"), title, workspace);
        }
        public SessionInfo Info { get; }
        public ActivitySnapshot State { get; private set; } = new();
        public bool Busy => State.Busy;

        public void Update(Func<ActivitySnapshot, ActivitySnapshot> change)
        {
            lock (this) State = change(State) with { Seq = State.Seq + 1 };
            owner.Emit(new SessionActivity(Info, State));
        }

        public void Prompt(string? deliveredRequest = null) => Update(s => s with
        {
            Busy = true, PromptSeq = s.PromptSeq + 1, Tool = null, Display = "", DisplayId = "", Stopped = false, Failure = "",
            DeliveredRequest = deliveredRequest ?? s.DeliveredRequest,
        });

        public async Task Say(string text, CancellationToken ct)
        {
            var id = Guid.NewGuid().ToString("N");
            for (var i = 3; i <= text.Length + 2; i += 3)
            {
                var part = text[..Math.Min(i, text.Length)];
                Update(s => s with { DisplayId = id, Display = part, Tool = s.Tool is { Phase: "running" } ? s.Tool with { Phase = "done" } : s.Tool });
                await Task.Delay(55, ct);
            }
        }

        public async Task Tool(string name, string detail, int ms, CancellationToken ct, bool fail = false)
        {
            var id = "toolu_" + Guid.NewGuid().ToString("N")[..10];
            Update(s => s with { Tool = new ToolSnapshot(name, id, "running", detail) });
            await Task.Delay(ms, ct);
            Update(s => s with { Tool = new ToolSnapshot(name, id, fail ? "failed" : "done", detail) });
        }

        public void Approval(string tool, bool open) => Update(s => s with { Approvals = open ? 1 : 0, ApprovalTool = open ? tool : "" });

        public void Finish(bool success = true) => Update(s => s with
        {
            Busy = false, Tool = null, TurnDone = success ? s.TurnDone + 1 : s.TurnDone, Failure = success ? "" : "overloaded",
        });

        public void Stop() => Update(s => s with { Busy = false, Tool = null, Stopped = true });
        public void Close() => Update(s => s with { Busy = false, Tool = null, Closed = true });
    }

    private readonly List<Session> sessions = [];
    private long call;
    private CancellationTokenSource? workflow;
    private ControlState control = ControlState.Running;
    private bool hold;

    public string Label => "模拟会话";
    public bool IsSimulated => true;
    public bool CanSend => true;
    public bool SupportsDesktopControl => true;
    /// <summary>Makes sends answer "busy" even when idle, to see the queue.</summary>
    public bool SimulateBusy { get; set; }
    public event Action<CompanionEvent>? Received;
    public event Action<string>? Logged;
    public IReadOnlyList<Session> Sessions => sessions;
    public ControlState Control => control;

    public void Emit(CompanionEvent e) => Received?.Invoke(e);

    public Session AddSession(string title, string workspace)
    {
        var session = new Session(this, title, workspace);
        sessions.Add(session);
        session.Update(s => s); // its first, idle snapshot
        return session;
    }

    public Session Main => sessions.FirstOrDefault(s => !s.State.Closed) ?? AddSession("桌宠常驻逻辑", "Tinsiag-Claude-Cage");

    /// <summary>A desktop tool call as the host reports it, plus the session hook's view of it.</summary>
    public async Task Desktop(Session? session, string tool, int ms = 450, Point? target = null, bool fail = false, CancellationToken ct = default)
    {
        while (control == ControlState.Paused || hold) await Task.Delay(200, ct);
        if (control == ControlState.TakenOver)
        {
            Emit(new DesktopCall(Interlocked.Increment(ref call), "desktop-control", tool, "refused", false, "用户已接管电脑"));
            return;
        }
        var id = Interlocked.Increment(ref call);
        var toolId = "toolu_" + Guid.NewGuid().ToString("N")[..10];
        session?.Update(s => s with { Tool = new ToolSnapshot(ToolCatalog.HostServerPrefix + tool, toolId, "running", "") });
        Emit(new DesktopCall(id, "desktop-control", tool, "requested", false));
        var pointer = Pointer(tool, target);
        Emit(new DesktopCall(id, "desktop-control", tool, "started", false, "", pointer));
        await Task.Delay(ms, ct);
        Emit(new DesktopCall(id, "desktop-control", tool, fail ? "failed" : "completed", false, fail ? "模拟失败" : "", pointer));
        session?.Update(s => s with { Tool = new ToolSnapshot(ToolCatalog.HostServerPrefix + tool, toolId, fail ? "failed" : "done", "") });
    }

    /// <summary>What the host would say of the call, with the harness's point in desktop pixels.</summary>
    private static PointerAction? Pointer(string tool, Point? target)
    {
        if (tool is "type_text" or "press_key") return new PointerAction(tool == "type_text" ? "type" : "key", 0);
        if (target is not { } p) return null;
        return tool switch
        {
            "move_pointer" => new("move", 0, p.X, p.Y, Desktop: true),
            "drag" => new("drag", 0, p.X, p.Y, p.X + 420, p.Y + 180, "left", Desktop: true),
            "scroll" => new("scroll", 0, p.X, p.Y, Down: 3, Desktop: true),
            "mouse_down" => new("down", 0, p.X, p.Y, Button: "left", Desktop: true),
            "mouse_up" => new("up", 0, p.X, p.Y, Button: "left", Desktop: true),
            "click" => new("click", 0, p.X, p.Y, Button: "left", Desktop: true),
            _ => null,
        };
    }

    /// <summary>Kept for the 13 tool buttons: a desktop call in the main session.</summary>
    public Task Tool(string name, int ms = 450, Point? target = null, bool fail = false, CancellationToken cancellation = default) =>
        Desktop(Main.Busy ? Main : null, name, ms, target, fail, cancellation);

    // ------------------------------------------------------------- channel

    public async Task<DeliveryResult> SendAsync(string sessionId, string messageId, string text, CancellationToken cancellation)
    {
        await Task.Delay(300, cancellation);
        var session = sessions.FirstOrDefault(s => s.Info.SessionId == sessionId);
        if (session == null || session.State.Closed) return DeliveryResult.Failed("会话已结束（模拟）");
        if (SimulateBusy) return DeliveryResult.Busy("会话正在工作，本轮结束后发送（模拟）");
        if (session.Busy)
        {
            session.Update(s => s with { HeldRequests = [.. s.HeldRequests, messageId] });
            _ = Task.Delay(1500, CancellationToken.None).ContinueWith(_ => session.Update(s => s with { HeldRequests = [], DeliveredRequests = [messageId] }), TaskScheduler.Default);
            return DeliveryResult.Held("Claude 正在工作，完成当前步骤后收到（模拟）");
        }
        Logged?.Invoke($"模拟会话收到补充消息（{text.Length} 字），未发送给 Claude");
        _ = Reply(session, messageId);
        return DeliveryResult.Accepted("已交给会话（模拟）");
    }

    /// <summary>The session takes the note as a prompt and answers, as a real one would.</summary>
    private async Task Reply(Session session, string requestId)
    {
        await Task.Delay(700);
        session.Prompt(requestId);
        await Task.Delay(500);
        await session.Say("收到补充说明，我会按这个要求继续处理。", CancellationToken.None);
        await Task.Delay(600);
        session.Finish();
    }

    public async Task<bool> RequestAsync(ControlState state, CancellationToken cancellation)
    {
        await Task.Delay(120, cancellation);
        control = state;
        Logged?.Invoke($"模拟宿主：{state}（模拟中不拦截任何真实操作）");
        Emit(new DesktopControl(control, hold));
        return true;
    }

    public Task<bool> SetInputHoldAsync(string owner, long seq, bool next, CancellationToken cancellation)
    {
        hold = next;
        Emit(new DesktopControl(control, hold));
        return Task.FromResult(true);
    }

    public void OpenSession(string? terminalId) => Logged?.Invoke($"请求打开 Cage 会话 {terminalId ?? "（未绑定）"}（模拟）");

    // ------------------------------------------------------------- workflows

    public bool WorkflowRunning => workflow != null;
    public void StopWorkflow() => workflow?.Cancel();

    private async Task Run(Func<CancellationToken, Task> steps)
    {
        workflow?.Cancel();
        var cts = new CancellationTokenSource();
        workflow = cts;
        try { await steps(cts.Token); }
        catch (OperationCanceledException) { }
        finally { if (workflow == cts) workflow = null; cts.Dispose(); }
    }

    /// <summary>Ordinary coding work: no desktop control, so no glow.</summary>
    public Task RunCodingWorkflow() => Run(async ct =>
    {
        var s = Main;
        s.Prompt();
        await Task.Delay(900, ct);
        await s.Say("我先看看桌宠控制器现在是怎么管理显示状态的。", ct);
        await s.Tool("Read", "CompanionController.cs", 900, ct);
        await s.Tool("Grep", "", 700, ct);
        await s.Tool("Glob", "", 500, ct);
        await s.Say("找到了：常驻逻辑和桌面控制混在一起。我把它们拆开。", ct);
        await s.Tool("Edit", "CompanionController.cs", 1400, ct);
        await s.Tool("Write", "SessionModel.cs", 1100, ct);
        await s.Tool("Bash", "Build the companion library", 1800, ct);
        await s.Tool("Bash", "Run companion tests", 1800, ct);
        await s.Tool("WebSearch", "", 1000, ct);
        await s.Tool("WebFetch", "learn.microsoft.com", 900, ct);
        await s.Say("编译和测试都通过了，桌宠常驻功能已完成。", ct);
        await Task.Delay(500, ct);
        s.Finish();
    });

    /// <summary>Asking for approval, then controlling the computer, then writing code again.</summary>
    public Task RunFullWorkflow(Func<Point> screenCenter, Func<Point?> petCenter) => Run(async ct =>
    {
        var s = Main;
        s.Prompt();
        await Task.Delay(900, ct);
        await s.Say("我先读一下相关文件，再在浏览器里核对效果。", ct);
        await s.Tool("Read", "desktop-pet-settings.jsx", 900, ct);
        await s.Tool("Grep", "", 600, ct);
        s.Approval("Bash", true);
        await Task.Delay(2600, ct);
        s.Approval("Bash", false);
        await s.Tool("Bash", "Build the workbench UI", 1600, ct);
        await s.Say("现在打开浏览器看看设置页面。", ct);
        await Desktop(s, "list_displays", 350, ct: ct);
        await Desktop(s, "screenshot", 700, ct: ct);
        await s.Say("正在查看当前打开的浏览器窗口…", ct);
        var center = screenCenter();
        await Desktop(s, "move_pointer", 500, new Point(center.X - 180, center.Y - 120), ct: ct);
        await Desktop(s, "click", 350, new Point(center.X - 180, center.Y - 120), ct: ct);
        await Desktop(s, "type_text", 1200, ct: ct);
        await Desktop(s, "press_key", 300, ct: ct);
        await Desktop(s, "wait", 1200, ct: ct);
        await Desktop(s, "scroll", 600, new Point(center.X, center.Y + 100), ct: ct);
        // The target happens to be under the pet: it steps aside.
        var pet = petCenter() ?? new Point(center.X + 400, center.Y + 300);
        await Desktop(s, "move_pointer", 700, pet, ct: ct);
        await Desktop(s, "click", 400, pet, ct: ct);
        await Desktop(s, "screenshot", 600, ct: ct);
        // Desktop control ends; the session keeps writing code.
        await s.Say("页面看过了，我回去调整一下组件间距。", ct);
        await s.Tool("Edit", "desktop-pet-settings.jsx", 1400, ct);
        await s.Tool("Bash", "Run UI tests", 1500, ct);
        await s.Say("设置页面已经调整完成。", ct);
        await Task.Delay(500, ct);
        s.Finish();
    });

    /// <summary>Three sessions at once; the pet follows by its binding rules.</summary>
    public Task RunMultiSession() => Run(async ct =>
    {
        var a = Main;
        var b = sessions.FirstOrDefault(x => x != a && !x.State.Closed) ?? AddSession("前端设置页", "Tinsiag-Claude-Cage");
        var c = sessions.FirstOrDefault(x => x != a && x != b && !x.State.Closed) ?? AddSession("课表导出", "school-tools");
        a.Prompt(); b.Prompt();
        await Task.Delay(600, ct);
        var ta = Task.Run(async () =>
        {
            await a.Say("会话 A：正在修改前端组件。", ct);
            await a.Tool("Edit", "appearance-settings.jsx", 2500, ct);
            await a.Tool("Bash", "Run lint", 2000, ct);
            a.Finish();
        }, ct);
        var tb = Task.Run(async () =>
        {
            await b.Say("会话 B：正在运行测试。", ct);
            await b.Tool("Bash", "Run companion tests", 4500, ct);
            b.Finish(success: false);
        }, ct);
        await Task.Delay(1500, ct);
        c.Prompt();
        await c.Say("会话 C：我来操作电脑导出课表。", ct);
        await Desktop(c, "screenshot", 700, ct: ct);
        await Desktop(c, "click", 500, ct: ct);
        await Desktop(c, "screenshot", 600, ct: ct);
        c.Finish();
        await Task.WhenAll(ta, tb);
    });

    public void Dispose() => workflow?.Cancel();
}
