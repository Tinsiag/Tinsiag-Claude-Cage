using System.Diagnostics;
using Cage.Companion.Pets;

namespace Cage.Companion;

/// <summary>
/// Runs the companion. Its state is kept in separate parts that never stand in
/// for each other:
/// <list type="bullet">
/// <item>whether the pet may show: <see cref="CompanionSettings.Enabled"/>, the user's switch, and nothing else;</item>
/// <item>what each session does: <see cref="SessionTracker"/>, from the sessions' hooks;</item>
/// <item>which session the pet follows and sends to: <see cref="SessionBinder"/>;</item>
/// <item>whether this computer is being looked at or controlled: <see cref="Machine"/>, from the host's real desktop tool calls;</item>
/// <item>the host's pause, takeover and input hold: <see cref="Control"/>;</item>
/// <item>whether the glow may show: <see cref="CompanionSettings.AmbientEnabled"/>, independent of the pet.</item>
/// </list>
/// Everything runs on the UI thread; events from other threads are posted to it.
/// </summary>
public sealed class CompanionController : IDisposable
{
    private readonly Stopwatch clock = Stopwatch.StartNew();
    private readonly SynchronizationContext ui;
    private readonly System.Windows.Forms.Timer tick = new() { Interval = 250 };
    private readonly System.Windows.Forms.Timer retryTimer = new() { Interval = 3000 };
    private ICompanionEventSource? source;
    private ICompanionChannel channel;
    private CompanionInput? input;
    private ContextMenuStrip? menu;
    private bool preview;                // shown by the harness without the switch on
    private string controlledDevice;
    private bool disposed;
    private long lastRaise;
    private Point? avoidedFrom;          // where the pet stood before stepping aside
    private readonly CancellationTokenSource lifetime = new();
    private string lookKey = "";
    private bool bubbleExpanded;
    private long bubbleUntil;            // a finished turn's notice stays until then
    private long lastDesktopCall;
    private readonly HashSet<long> runningCalls = [];
    private string desktopProgress = "";
    private BubbleContent? manualBubble;
    private bool connected = true;
    private string connectionDetail = "";
    private readonly InputHold hold;
    // Runs while the panel is open: keeps the host's hold and notices a panel the user left.
    private readonly System.Windows.Forms.Timer panelTimer = new() { Interval = 500 };
    private bool inputOpen;
    private string draft = "";           // kept when the panel closes or its window is lost
    private long lastRenew;
    private long leftAt = -1;            // since when the open panel has not been in use
    private long controlRev;
    private CompanionMessage? note;      // the last submitted note, for the bubble
    private long noteSettled = -1;       // when it stopped needing attention
    private long noteSince;

    internal const int RenewMs = 5000, BlankLeaveMs = 1000, DraftLeaveMs = 4000, NoteFollowMs = 15_000, NoteFailedMs = 15_000, NoteAnswerMs = 30_000;

    public CompanionController(CompanionSettings settings, CodexPetProvider pets, ICompanionChannel? channel = null)
    {
        ui = SynchronizationContext.Current ?? throw new InvalidOperationException("Create the controller on the UI thread");
        Settings = settings;
        Pets = pets;
        this.channel = channel ?? new UnboundChannel();
        Displays = new DisplayManager();
        controlledDevice = settings.Display ?? Displays.Primary.Device;
        Ambient = new AmbientBorder(Displays, settings);
        Pet = new CompanionWindow(clock);
        Bubble = new CompanionBubble(clock);
        Machine = new CompanionStateMachine();
        Messages = new CompanionMessageQueue();
        Sessions = new SessionTracker();
        Binder = new SessionBinder();
        hold = new InputHold(() => this.channel, Log, lifetime.Token);
        // Notes wait for the release (see PumpMessages).
        hold.Confirmed += () => { if (!disposed) { PumpMessages(); Refresh(); } };
        panelTimer.Tick += (_, _) => WatchPanel(input?.Engaged == true);

        Machine.PhaseChanged += OnDesktopPhaseChanged;
        Messages.Changed += OnMessagesChanged;
        Pet.Moved += FollowPet;
        Pet.Clicked += ToggleInput;
        Pet.DoubleClicked += () => { Log("双击桌宠：打开对应会话"); this.channel.OpenSession(Binder.Bound); };
        Pet.ContextRequested += ShowMenu;
        Pet.Dragged += OnDragged;
        Pet.Left += () => { if (!PetShown) Bubble.HideNow(); };
        Bubble.Clicked += () =>
        {
            if (note?.Status == MessageStatus.Failed) { OpenInput(); return; } // where it can be sent again
            bubbleExpanded = !bubbleExpanded;
            Refresh();
        };
        Displays.Changed += (_, _) => { ClampPet(); UpdateAmbientDisplays(); };
        tick.Tick += (_, _) => OnTick();
        retryTimer.Tick += (_, _) =>
        {
            // A hold reported after ours was released: ask the host how it stands now.
            if (hold.Released && Hold) hold.Resync();
            PumpMessages();
        };
        ApplySettings();
    }

    public CompanionSettings Settings { get; }
    public CodexPetProvider Pets { get; }
    public DisplayManager Displays { get; }
    public AmbientBorder Ambient { get; }
    public CompanionWindow Pet { get; }
    public CompanionBubble Bubble { get; }
    /// <summary>The desktop control phase, from the host's desktop tool calls only.</summary>
    public CompanionStateMachine Machine { get; }
    public CompanionMessageQueue Messages { get; }
    public SessionTracker Sessions { get; }
    public SessionBinder Binder { get; }
    public PetSprite? Sprite { get; private set; }
    public ICompanionChannel Channel => channel;
    public bool Simulated => source?.IsSimulated == true || channel.IsSimulated;
    public CompanionInput? Input => input;
    /// <summary>The host's pause, takeover and input hold, as last reported.</summary>
    public ControlState Control { get; private set; } = ControlState.Running;
    public bool Hold { get; private set; }
    /// <summary>This controller's own input hold: wanted, and confirmed by the host.</summary>
    public InputHold InputHold => hold;
    public bool InputOpen => inputOpen;
    /// <summary>The pet shows: the user's switch is on and a pet is loaded, or the harness previews it.</summary>
    public bool PetShown => Sprite != null && (Settings.Enabled || preview);
    /// <summary>Kept for the harness: the switch is on and a pet is loaded.</summary>
    public bool Resident => Settings.Enabled && Sprite != null;
    public SessionState? BoundSession => Sessions.Find(Binder.Bound);
    public long Now => clock.ElapsedMilliseconds;
    public DisplayInfo ControlledDisplay => Displays.FromDevice(controlledDevice);
    /// <summary>The user turned the pet off from its own menu; Cage updates its switch.</summary>
    public event Action? HideRequested;
    public event Action<string>? Logged;
    public event Action? StateChanged;

    private void Log(string text) => Logged?.Invoke($"{DateTime.Now:HH:mm:ss.fff} {text}");

    // ---------------------------------------------------------------- pets

    /// <summary>Loads a pet by id. Returns an error message, or null.</summary>
    public string? SelectPet(string id)
    {
        var definition = Pets.Find(id);
        if (definition == null) return "找不到桌宠：" + id;
        PetSprite sprite;
        try { sprite = SpriteSheetLoader.Load(definition); }
        catch (Exception error) when (error is IOException or InvalidDataException or UnauthorizedAccessException)
        {
            return "无法加载桌宠：" + error.Message;
        }
        var previous = Sprite;
        Sprite = sprite;
        Pet.SetSprite(sprite, Settings.AnimationSpeed, Settings.AnimationDwellMs);
        previous?.Dispose();
        Settings.PetId = definition.Id;
        Save();
        ResizePet();
        lookKey = "";
        if (PetShown) { EnsurePetVisible(greet: false); Refresh(); }
        foreach (var warning in sprite.Warnings) Log("素材提示：" + warning);
        Log($"已加载桌宠「{definition.DisplayName}」 {sprite.CellWidth}×{sprite.CellHeight} 每格，" +
            string.Join("，", sprite.Animations.Values.OrderBy(a => a.Row).Select(a => $"{a.Name} {a.FrameCount}帧×{a.FrameDurationMs}ms")));
        StateChanged?.Invoke();
        return null;
    }

    /// <summary>Applies the switch: shows the pet with a wave, or hides pet, bubble and panel. The glow is not affected.</summary>
    public void ApplyResident()
    {
        if (Settings.Enabled && Sprite != null)
        {
            EnsurePetVisible(greet: true);
            Refresh();
        }
        else if (!preview)
        {
            CloseInput();
            Bubble.Hide();
            if (Pet.Visible) Pet.Leave();
            tick.Interval = 1000;
        }
        StateChanged?.Invoke();
    }

    private void EnsurePetVisible(bool greet)
    {
        if (Sprite == null) return;
        if (!Pet.Visible)
        {
            Pet.Enter(HomePosition());
            if (greet) { lookKey = "greet"; Pet.Apply(new PetStateMapper.Look(PetAnimations.Waving, Once: true, Then: PetAnimations.Idle, Urgent: true)); }
        }
        FollowPet();
        tick.Start();
    }

    // --------------------------------------------------------------- source

    public void Attach(ICompanionEventSource next, ICompanionChannel nextChannel)
    {
        Detach();
        source = next;
        channel = nextChannel;
        source.Received += OnReceived;
        Log($"已连接事件源：{next.Label}{(next.IsSimulated ? "（模拟）" : "")}");
        controlRev = 0;
        if (inputOpen) hold.Set(true);
        RefreshInput();
        tick.Start();
    }

    public void Detach()
    {
        hold.Set(false); // asked on the old channel, while it is still there
        if (source != null) source.Received -= OnReceived;
        source = null;
        channel = new UnboundChannel();
    }

    private void OnReceived(CompanionEvent e) => ui.Post(_ => { if (!disposed) Handle(e); }, null);

    /// <summary>Handles one event on the UI thread.</summary>
    public void Handle(CompanionEvent e)
    {
        var now = Now;
        switch (e)
        {
            case SessionActivity activity:
                OnActivity(activity, now);
                break;
            case SessionViewed viewed:
                Binder.Viewed = viewed.TerminalId;
                break;
            case DesktopCall call:
                OnDesktopCall(call, now);
                break;
            case DesktopControl control:
                // Answers and events travel separately; an older state arriving late is dropped.
                if (control.Rev != 0 && control.Rev < controlRev) return;
                controlRev = control.Rev;
                var changed = control.State != Control;
                if (!changed && control.Hold == Hold) return;
                Control = control.State;
                Hold = control.Hold;
                if (changed) Machine.Apply(new ControlStateChanged(control.State), now);
                if (control.State == ControlState.TakenOver) Ambient.SetMode(AmbientMode.Off, fast: true);
                Log($"桌面控制：{control.State}{(control.Hold ? "（输入中，已暂停桌面操作）" : "")}");
                if (!Hold) PumpMessages();
                break;
            case ChannelReady:
                controlRev = 0;
                hold.Resync();
                PumpMessages();
                break;
            case SourceConnection connection:
                if (connection.Connected && !connected) { controlRev = 0; hold.Resync(); }
                connected = connection.Connected;
                connectionDetail = connection.Detail;
                Log(connected ? "事件流已连接" : "事件流断开，正在重新连接…");
                break;
            case ProgressText text:
                // The harness's desktop-only demo; real sessions report SessionActivity.
                desktopProgress = text.Append ? TextSanitizer.Clean(desktopProgress + text.Text, 280) : TextSanitizer.Clean(text.Text, 280);
                break;
            case ToolStarted tool when tool.Target is { } target:
                controlledDevice = Displays.FromPoint(target).Device;
                UpdateAmbientDisplays();
                Machine.Apply(e, now);
                if (Settings.AutoAvoid) Avoid(target);
                break;
            default:
                // Desktop control events from the harness drive the desktop phase directly.
                Machine.Apply(e, now);
                break;
        }
        Refresh();
        tick.Start();
        StateChanged?.Invoke();
    }

    private void OnActivity(SessionActivity activity, long now)
    {
        var state = Sessions.Apply(activity, now);
        if (state == null) return; // stale
        var a = state.Activity;
        if (a.DeliveredRequest.Length > 0 && Messages.Confirm(state.Info.SessionId, a.DeliveredRequest))
            Log("补充消息已被 Claude 接收");
        if (state.Kind == WorkKind.Closed)
        {
            Messages.SessionGone(state.Info.SessionId);
            // A desktop phase this session drove ends with it.
            if (Machine.Visible && state.UsesDesktop) Machine.Apply(new ControlFinished(true), now);
        }
        // The session that was controlling the computer finished its turn: the desktop phase ends.
        if (!a.Busy && Machine.Visible && runningCalls.Count == 0 && (state.UsesDesktop || DesktopSession == null))
            Machine.Apply(new ControlFinished(state.Kind != WorkKind.Failed), now);
        if (state.Kind is WorkKind.Succeeded or WorkKind.Failed && state.Info.TerminalId == Binder.Bound)
            bubbleUntil = now + 6000;
        if (state.Kind == WorkKind.Approval && state.Info.TerminalId == Binder.Bound) bubbleUntil = now + 4000;
        if (!a.Busy) PumpMessages();
        UpdateBinding();
    }

    /// <summary>The session whose current tool is a desktop tool, if any.</summary>
    private SessionState? DesktopSession => Sessions.Sessions.FirstOrDefault(s => s.UsesDesktop && s.Busy);

    private void OnDesktopCall(DesktopCall call, long now)
    {
        // Calls from a plugin's own page are not Claude controlling the computer.
        if (call.FromView) return;
        var tool = ToolCatalog.Lookup(call.Tool);
        var id = "host-" + call.Call;
        switch (call.Phase)
        {
            case "started":
                runningCalls.Add(call.Call);
                lastDesktopCall = now;
                Machine.Apply(new ToolStarted(call.Tool, id), now);
                // While Claude's pointer acts, clicks pass through the pet to what is underneath.
                if (tool.Kind == ToolKind.Pointer) { Pet.SetClickThrough(true); Bubble.SetClickThrough(true); }
                break;
            case "completed":
                runningCalls.Remove(call.Call);
                lastDesktopCall = now;
                Machine.Apply(new ToolCompleted(call.Tool, id), now);
                break;
            case "failed" or "timeout" or "cancelled":
                runningCalls.Remove(call.Call);
                lastDesktopCall = now;
                Machine.Apply(new ToolFailed(call.Tool, id, call.Detail), now);
                break;
            case "refused":
                Log($"桌面操作 {call.Tool} 已被拦截：{call.Detail}");
                break;
        }
        if (runningCalls.Count == 0) { Pet.SetClickThrough(false); Bubble.SetClickThrough(false); }
    }

    /// <param name="chosen">The user just picked a session: that applies at once, even with the panel open.</param>
    private void UpdateBinding(bool chosen = false)
    {
        Binder.Mode = Settings.Binding;
        Binder.Pinned = Settings.PinnedTerminal;
        Binder.AllowSwitch = Settings.AllowSessionSwitch;
        // The panel shows where a note goes, and the pet stays with a session it just sent to.
        Binder.Locked = !chosen && (inputOpen || NoteShown(Now) && Now - noteSince < NoteFollowMs);
        if (Binder.Update(Sessions.Sessions))
        {
            lookKey = "";
            Log("跟随会话：" + (BoundSession?.Info.Label ?? "未绑定"));
            RefreshInput();
        }
    }

    // ---------------------------------------------------------------- phases

    private void OnDesktopPhaseChanged(CompanionPhase previous, CompanionPhase phase)
    {
        Log($"桌面控制阶段 {previous} → {phase}");
        Ambient.SetMode(PetStateMapper.AmbientFor(phase), fast: phase == CompanionPhase.TakenOver);
        if (phase is CompanionPhase.Leaving or CompanionPhase.Hidden)
        {
            desktopProgress = "";
            runningCalls.Clear();
            Pet.SetClickThrough(false);
            Bubble.SetClickThrough(false);
            // Walk back to where it stood before stepping aside.
            if (phase == CompanionPhase.Hidden && avoidedFrom is { } home && PetShown) Pet.MoveTo(home);
            if (phase == CompanionPhase.Hidden) avoidedFrom = null;
        }
        if (phase == CompanionPhase.Entering) UpdateAmbientDisplays();
        lookKey = "";
    }

    private void OnTick()
    {
        var now = Now;
        var changed = Machine.Tick(now) | Sessions.Tick(now);
        if (note != null && !NoteShown(now)) { note = null; changed = true; }
        // A desktop phase with no desktop call for a while has ended, whatever the hooks said.
        if (Machine.Visible && runningCalls.Count == 0 && lastDesktopCall > 0 && now - lastDesktopCall > 45_000
            && Machine.Phase is not (CompanionPhase.Leaving or CompanionPhase.Succeeded or CompanionPhase.Failed or CompanionPhase.Paused or CompanionPhase.TakenOver))
        {
            Machine.Apply(new ControlFinished(true), now);
            changed = true;
        }
        if (changed) { UpdateBinding(); Refresh(); }
        else if (Bubble.Visible && !Bubble.Hovered && !WantsBubble(now)) RefreshBubble(now);
        // Keep above windows raised later, such as the taskbar.
        if (Pet.Visible && now - lastRaise >= 2000) { lastRaise = now; Pet.BringToTop(); Bubble.BringToTop(); }
        tick.Interval = Machine.Visible || note != null || Sessions.Sessions.Any(s => s.Busy) ? 250 : 1000;
        if (!PetShown && !Machine.Visible && note == null && !Sessions.Sessions.Any(s => s.Busy || s.Kind is WorkKind.Succeeded or WorkKind.Failed)) tick.Stop();
    }

    // --------------------------------------------------------------- the look

    /// <summary>Recomputes what the pet plays and what the bubble says.</summary>
    private void Refresh()
    {
        var now = Now;
        if (PetShown && Pet.Visible) ApplyLook(now);
        RefreshBubble(now);
        RefreshInput();
    }

    private bool DesktopShown => Machine.Visible && Machine.Phase is not (CompanionPhase.Leaving or CompanionPhase.Hidden);

    private void ApplyLook(long now)
    {
        if (lookKey is "greet" or "sent" && Pet.Animator?.PlayingOnce == true) return; // let the greeting finish
        string key;
        PetStateMapper.Look look;
        var bound = BoundSession;
        if (!Settings.FollowWork) { key = "idle"; look = new(PetAnimations.Idle); }
        else if (DesktopShown && (bound == null || bound.UsesDesktop || DesktopSession == null))
        {
            key = "desktop:" + Machine.Phase;
            look = PetStateMapper.ForPhase(Machine.Phase);
        }
        else if (bound?.Busy != true && NoteShown(now) && note!.Status != MessageStatus.Failed) { key = "note"; look = new(PetAnimations.Waiting); }
        else if (bound == null) { key = "idle"; look = new(PetAnimations.Idle); }
        else
        {
            key = $"work:{bound.Info.TerminalId}:{bound.Kind}:{(bound.Kind is WorkKind.Succeeded or WorkKind.Failed ? bound.OutcomeAt : 0)}:{bound.Activity.PromptSeq}";
            look = PetStateMapper.ForWork(bound.Kind);
        }
        if (key == lookKey) return;
        lookKey = key;
        Pet.Apply(look);
    }

    private bool WantsBubble(long now)
    {
        if (!PetShown || !Settings.ShowBubble || inputOpen) return false;
        if (manualBubble != null || NoteShown(now)) return true;
        if (bubbleExpanded || Bubble.Hovered) return Bubble.Visible || bubbleExpanded;
        if (DesktopShown) return true;
        var bound = BoundSession;
        if (bound == null) return false;
        return bound.Kind switch
        {
            WorkKind.Approval => Settings.NotifyApproval,
            WorkKind.Succeeded or WorkKind.Failed => Settings.NotifyCompletion && now < bubbleUntil,
            WorkKind.Idle or WorkKind.Closed or WorkKind.Cancelled => now < bubbleUntil,
            _ => true,
        };
    }

    private void RefreshBubble(long now)
    {
        if (!WantsBubble(now))
        {
            if (Bubble.Visible) Bubble.Hide(320);
            if (!Bubble.Visible) bubbleExpanded = false;
            return;
        }
        FollowPet();
        Bubble.Show(manualBubble ?? BuildContent(now));
    }

    private BubbleContent BuildContent(long now)
    {
        var bound = BoundSession;
        var title = bound != null ? "Claude · " + bound.Info.Label : "Claude";
        string badge; Color color;
        string body = bound?.Progress ?? "";
        var source = ProgressSource.Claude;
        string status = bound?.Status ?? "";
        var active = bound?.Busy == true;
        if (DesktopShown && (bound == null || bound.UsesDesktop || DesktopSession == null))
        {
            (badge, color) = DesktopBadge();
            status = Machine.Status;
            active = Machine.Phase is CompanionPhase.Observing or CompanionPhase.Pointer or CompanionPhase.Typing or CompanionPhase.Loading or CompanionPhase.Thinking;
            if (desktopProgress.Length > 0) body = desktopProgress;
            if (Machine.Phase == CompanionPhase.TakenOver) { body = "你已接管电脑。Claude 的后续桌面操作已在本机被拦截，会话仍保留。"; source = ProgressSource.Companion; }
            else if (Control == ControlState.Paused) { body = "桌面操作已暂停：新的鼠标键盘操作会在本机被拦截，直到你点击继续。"; source = ProgressSource.Companion; }
        }
        else
        {
            (badge, color) = WorkBadge(bound?.Kind ?? WorkKind.Idle);
            if (bound?.Kind == WorkKind.Approval && bound.ApprovalSummary is { } summary) { body = summary; source = ProgressSource.Companion; }
        }
        var queued = "";
        if (NoteShown(now) && NoteText() is { } sent)
        {
            // Claude's own work keeps the bubble; the note then shows below it.
            if (note!.Status != MessageStatus.Failed && (active || DesktopShown)) queued = sent;
            else
            {
                if (note.Status == MessageStatus.Failed) { badge = "未送达"; color = Color.FromArgb(0xEA, 0x58, 0x0C); }
                else { badge = note.Status == MessageStatus.Queued ? "排队中" : note.Status == MessageStatus.Sending ? "发送中" : "已发送"; color = Color.FromArgb(0x3B, 0x82, 0xF6); }
                title = "Claude · " + note.SessionLabel;
                body = note.Status == MessageStatus.Failed ? TextSanitizer.Clean(note.Detail, 120) : "";
                source = ProgressSource.Companion;
                status = sent;
                active = note.Status != MessageStatus.Failed;
            }
        }
        if (Simulated && source == ProgressSource.Claude) source = ProgressSource.Simulated;
        string? foot = Simulated ? "模拟事件 · 不会真正操作电脑" : !connected ? "正在重新连接 Cage…" : queued.Length > 0 ? queued : null;
        var history = bound?.History ?? (IReadOnlyList<string>)[];
        return new BubbleContent(title, badge, color, body, source, status, StatusColor(bound), active, foot, history, bubbleExpanded);
    }

    /// <summary>The last note still has something to say: on its way, unanswered, or just failed.</summary>
    private bool NoteShown(long now) => note != null && note.Status switch
    {
        MessageStatus.Queued or MessageStatus.Sending => true,
        MessageStatus.Accepted => now - noteSettled < NoteAnswerMs,
        MessageStatus.Failed => now - noteSettled < NoteFailedMs,
        _ => false, // delivered: the session's own state speaks now
    };

    /// <summary>Where the note really is. Control is never said to be back before the host confirmed it.</summary>
    private string? NoteText() => note?.Status switch
    {
        MessageStatus.Queued when !DesktopReleased => "已加入队列，正在解除输入保护…",
        MessageStatus.Queued => note.Attempts == 0 || Sessions.Sessions.Any(s => s.Info.SessionId == note.SessionId && s.Busy)
            ? "消息已加入队列，等待本轮结束…" : "消息已加入队列，稍后重试…",
        MessageStatus.Sending => "正在发送…",
        MessageStatus.Accepted => "已发送，等待 Claude 回复…",
        MessageStatus.Failed => "发送失败，点此重新发送",
        _ => null,
    };

    private void OnMessagesChanged()
    {
        if (note != null)
        {
            var settled = note.Status is not (MessageStatus.Queued or MessageStatus.Sending);
            if (!settled) noteSettled = -1;
            else if (noteSettled < 0) noteSettled = Now;
        }
        if (note != null && !inputOpen) tick.Start();
        Refresh();
    }

    private (string, Color) DesktopBadge() => Machine.Phase switch
    {
        CompanionPhase.AwaitingApproval => ("等待确认", Color.FromArgb(0xD9, 0x8E, 0x04)),
        CompanionPhase.Paused => ("已暂停", Color.FromArgb(0x64, 0x74, 0x8B)),
        CompanionPhase.TakenOver => ("已接管", Color.FromArgb(0xDC, 0x26, 0x26)),
        CompanionPhase.Succeeded => ("已完成", Color.FromArgb(0x16, 0xA3, 0x4A)),
        CompanionPhase.Failed => ("出错", Color.FromArgb(0xEA, 0x58, 0x0C)),
        _ => ("操作电脑", Color.FromArgb(0x3B, 0x82, 0xF6)),
    };

    private static (string, Color) WorkBadge(WorkKind kind) => kind switch
    {
        WorkKind.Approval => ("等待确认", Color.FromArgb(0xD9, 0x8E, 0x04)),
        WorkKind.Succeeded => ("已完成", Color.FromArgb(0x16, 0xA3, 0x4A)),
        WorkKind.Failed => ("出错", Color.FromArgb(0xEA, 0x58, 0x0C)),
        WorkKind.Cancelled => ("已停止", Color.FromArgb(0x64, 0x74, 0x8B)),
        WorkKind.Idle or WorkKind.Closed => ("空闲", Color.FromArgb(0x64, 0x74, 0x8B)),
        WorkKind.Desktop => ("操作电脑", Color.FromArgb(0x3B, 0x82, 0xF6)),
        _ => ("工作中", Color.FromArgb(0x3B, 0x82, 0xF6)),
    };

    private Color StatusColor(SessionState? bound)
    {
        if (DesktopShown) return PetStateMapper.AmbientFor(Machine.Phase) switch
        {
            AmbientMode.Approval => Color.FromArgb(0xE0, 0xA0, 0x20),
            AmbientMode.Typing => Color.FromArgb(0x2E, 0xB8, 0xA8),
            AmbientMode.Think => Color.FromArgb(0x8B, 0x7B, 0xF0),
            AmbientMode.Paused => Color.FromArgb(0x8A, 0x97, 0xAB),
            _ => Machine.Phase == CompanionPhase.TakenOver ? Color.FromArgb(0xDC, 0x26, 0x26) : Color.FromArgb(0x4C, 0x8D, 0xF6),
        };
        return (bound?.Kind ?? WorkKind.Idle) switch
        {
            WorkKind.Approval => Color.FromArgb(0xE0, 0xA0, 0x20),
            WorkKind.Succeeded => Color.FromArgb(0x22, 0xB0, 0x55),
            WorkKind.Failed => Color.FromArgb(0xF0, 0x6A, 0x50),
            WorkKind.Waiting or WorkKind.Prompted => Color.FromArgb(0x8B, 0x7B, 0xF0),
            WorkKind.Reading or WorkKind.Searching or WorkKind.Browsing => Color.FromArgb(0x4C, 0x8D, 0xF6),
            WorkKind.Writing or WorkKind.Running or WorkKind.Tool or WorkKind.Desktop => Color.FromArgb(0x2E, 0xB8, 0xA8),
            _ => Color.FromArgb(0x8A, 0x97, 0xAB),
        };
    }

    /// <summary>Shows text in the bubble without a session, for checking layout and fonts.</summary>
    public void ShowBubbleText(string text, ProgressSource source = ProgressSource.Simulated)
    {
        EnsureShown();
        manualBubble = new BubbleContent("Claude", "预览", Color.FromArgb(0x3B, 0x82, 0xF6), TextSanitizer.Clean(text), source, "气泡预览", Color.FromArgb(0x4C, 0x8D, 0xF6), false,
            source == ProgressSource.Simulated ? "模拟事件 · 不会真正操作电脑" : null);
        Refresh();
    }

    public void ClearBubbleText() { manualBubble = null; Refresh(); }

    private void FollowPet()
    {
        if (!Pet.Visible && Pet.Size.Width == 0) return;
        var display = Displays.FromPoint(Center(Pet.Bounds));
        Bubble.Follow(Pet.ContentBounds, display.WorkArea, display.Scale);
    }

    // ------------------------------------------------------------ placement

    private static Point Center(Rectangle r) => new(r.Left + r.Width / 2, r.Top + r.Height / 2);

    private DisplayInfo PetDisplay() =>
        Settings.RememberPosition && Settings.PetDisplay != null && Displays.Displays.Any(d => d.Device == Settings.PetDisplay)
            ? Displays.FromDevice(Settings.PetDisplay) : Displays.FromDevice(Settings.Display ?? Displays.Primary.Device);

    /// <summary>Bottom-right of the work area (above the taskbar), or where the user last put the pet.</summary>
    private Point HomePosition()
    {
        var display = PetDisplay();
        ResizePet(display);
        var remember = Settings.RememberPosition;
        var right = (int)Math.Round(((remember ? Settings.PetOffsetRight : null) ?? 28) * display.Scale);
        var bottom = (int)Math.Round(((remember ? Settings.PetOffsetBottom : null) ?? 10) * display.Scale);
        var size = Pet.Size;
        var x = display.WorkArea.Right - right - size.Width;
        var y = display.WorkArea.Bottom - bottom - size.Height;
        return Clamp(new Point(x, y), display.WorkArea);
    }

    private Point Clamp(Point p, Rectangle area)
    {
        var size = Pet.Size;
        // Transparent margins of the cell may hang over the edge; the visible pet may not.
        var c = Sprite?.ContentBounds ?? new RectangleF(0, 0, 1, 1);
        var left = area.Left - (int)(c.Left * size.Width);
        var right = area.Right - (int)(c.Right * size.Width);
        var top = area.Top - (int)(c.Top * size.Height);
        var bottom = area.Bottom - (int)(c.Bottom * size.Height);
        return new Point(Math.Clamp(p.X, left, Math.Max(left, right)), Math.Clamp(p.Y, top, Math.Max(top, bottom)));
    }

    private void ResizePet(DisplayInfo? display = null)
    {
        display ??= Pet.Visible ? Displays.FromPoint(Center(Pet.Bounds)) : PetDisplay();
        Pet.SetSize(Settings.PetWidth, display.Scale);
    }

    private void ClampPet()
    {
        if (!Pet.Visible) return;
        var display = Displays.FromPoint(Center(Pet.Bounds));
        ResizePet(display);
        var target = Clamp(Pet.Bounds.Location, display.WorkArea);
        if (target != Pet.Bounds.Location) Pet.MoveTo(target, animate: false);
        FollowPet();
    }

    private void OnDragged(Point topLeft)
    {
        var display = Displays.FromPoint(Center(new Rectangle(topLeft, Pet.Size)));
        ResizePet(display);
        var target = Clamp(topLeft, display.WorkArea);
        if (target != topLeft) Pet.MoveTo(target);
        if (Settings.RememberPosition)
        {
            Settings.PetDisplay = display.Device;
            Settings.PetOffsetRight = (int)Math.Round((display.WorkArea.Right - target.X - Pet.Size.Width) / display.Scale);
            Settings.PetOffsetBottom = (int)Math.Round((display.WorkArea.Bottom - target.Y - Pet.Size.Height) / display.Scale);
            Save();
        }
        avoidedFrom = null; // the user chose this place
        FollowPet();
        Log($"桌宠已移动到 {target.X},{target.Y}");
    }

    /// <summary>
    /// Moves the pet aside when a pointer target falls on it or its bubble, to
    /// the side away from the target, running left or right.
    /// </summary>
    public bool Avoid(Point target)
    {
        if (!Pet.Visible) return false;
        var margin = (int)Math.Round(28 * ControlledDisplay.Scale);
        var pet = Pet.ContentBounds;
        var covered = Rectangle.Inflate(pet, margin, margin);
        var bubble = Bubble.Visible ? Rectangle.Inflate(Bubble.CardBounds, margin / 2, margin / 2) : Rectangle.Empty;
        if (!covered.Contains(target) && !bubble.Contains(target)) return false;
        var display = Displays.FromPoint(Center(Pet.Bounds));
        var area = display.WorkArea;
        var size = Pet.Size;
        var offset = pet.Left - Pet.Bounds.Left;
        var clear = pet.Width + margin * 2;
        var leftX = target.X - margin - pet.Width - offset - pet.Width / 2;
        var rightX = target.X + margin - offset + pet.Width / 2;
        var roomLeft = target.X - area.Left;
        var roomRight = area.Right - target.X;
        var x = roomLeft >= roomRight ? Math.Min(leftX, target.X - clear - offset) : Math.Max(rightX, target.X + margin - offset);
        var next = Clamp(new Point(x, Pet.Bounds.Top), area);
        if (Rectangle.Inflate(new Rectangle(next.X + offset, pet.Top, pet.Width, pet.Height), margin / 2, margin / 2).Contains(target))
            next = Clamp(new Point(Pet.Bounds.Left, target.Y - margin - size.Height), area);
        avoidedFrom ??= Pet.Bounds.Location;
        Log($"自动避让：目标 {target.X},{target.Y}，桌宠移到 {next.X},{next.Y}");
        Pet.MoveTo(next);
        return true;
    }

    // ---------------------------------------------------------- user controls

    /// <summary>Shows the pet for a preview even with the switch off (harness).</summary>
    public void EnsureShown()
    {
        if (Sprite == null) return;
        if (!Settings.Enabled) preview = true;
        EnsurePetVisible(greet: false);
        if (lookKey == "") Refresh();
    }

    public void PreviewAnimation(string name)
    {
        EnsureShown();
        lookKey = "preview:" + name;
        Pet.Preview(name);
        Log("预览动画 " + name);
    }

    /// <summary>The user hid the pet (its menu): the switch goes off, and Cage hears about it.</summary>
    public void HidePet()
    {
        var wasOn = Settings.Enabled;
        Settings.Enabled = false;
        preview = false;
        manualBubble = null;
        if (wasOn) Save();
        ApplyResident();
        if (wasOn) HideRequested?.Invoke();
    }

    /// <summary>Closes every overlay and stops every animation at once (harness, shutdown).</summary>
    public void CloseAll()
    {
        preview = false;
        manualBubble = null;
        CloseInput();
        if (Machine.Visible) { Machine.Dismiss(Now); Machine.Tick(Now + 60_000); }
        Pet.HideNow();
        Bubble.HideNow();
        Ambient.HideNow();
        tick.Stop();
        lookKey = "";
        StateChanged?.Invoke();
    }

    /// <summary>Shows the glow in a mode without desktop control (preview).</summary>
    public void PreviewAmbient(AmbientMode mode)
    {
        UpdateAmbientDisplays();
        Ambient.SetMode(mode);
    }

    private void ToggleInput()
    {
        if (inputOpen) { CloseInput(); return; }
        OpenInput();
    }

    public void OpenInput()
    {
        if (!PetShown) return;
        if (input == null || input.IsDisposed)
        {
            var panel = new CompanionInput();
            input = panel;
            panel.TextBox.Text = draft;
            panel.TextBox.TextChanged += (_, _) => draft = panel.TextBox.Text;
            // However the window goes away, the hold goes with it.
            panel.VisibleChanged += (_, _) => { if (!panel.Visible && panel == input) EndInput(); };
            panel.Disposed += (_, _) => { if (panel == input) EndInput(); };
            input.SendRequested += Submit;
            input.RetryRequested += RetryNote;
            input.ControlRequested += state => _ = RequestControl(state);
            input.CloseRequested += CloseInput;
            input.SessionChosen += ChooseSession;
            input.CancelRequested += id => { if (Messages.Cancel(id)) Log("已取消未发送的消息"); };
            input.OpenSessionRequested += () => channel.OpenSession(Binder.Bound);
            input.FormClosing += (_, e) => { if (e.CloseReason == CloseReason.UserClosing) { e.Cancel = true; CloseInput(); } };
        }
        input.SetPalette(BubblePalette.For(Settings.Theme));
        input.ExcludeFromCapture = Settings.ExcludeFromCapture;
        // Settle the session first: it does not change while the panel is open.
        note = note?.Status == MessageStatus.Failed ? null : note;
        UpdateBinding();
        inputOpen = true;
        Binder.Locked = true;
        // Claude's keyboard must not type into the panel: the host holds desktop tools while it is open.
        hold.Set(true);
        lastRenew = Now;
        leftAt = -1;
        panelTimer.Start();
        var display = Displays.FromPoint(Center(Pet.Bounds));
        input.Open(Pet.ContentBounds, display.WorkArea, display.Scale);
        RefreshInput();
        Bubble.Hide(120);
        Log("打开输入面板" + (channel.SupportsDesktopControl ? "（桌面操作在本机暂停，直到发送或收起）" : ""));
    }

    /// <summary>Puts the panel away; an unsent draft stays for the next time.</summary>
    public void CloseInput()
    {
        if (input is { IsDisposed: false, Visible: true }) input.Hide();
        EndInput();
    }

    /// <summary>The panel is gone, whichever way: ends the hold and follows the sessions again.</summary>
    private void EndInput()
    {
        if (!inputOpen) return;
        inputOpen = false;
        panelTimer.Stop();
        hold.Set(false);
        if (disposed) return;
        Log("收起输入面板");
        UpdateBinding();
        Refresh();
    }

    /// <summary>
    /// Renews the hold while the panel is open, and puts away a panel the user
    /// left for another window: soon when it is blank, later with a draft
    /// (which is kept). It stays while an input method is composing.
    /// </summary>
    internal void WatchPanel(bool engaged)
    {
        if (!inputOpen) return;
        if (input is not { IsDisposed: false, Visible: true }) { EndInput(); return; }
        var now = Now;
        if (now - lastRenew >= RenewMs) { lastRenew = now; hold.Renew(); }
        if (engaged) { leftAt = -1; return; }
        if (leftAt < 0) leftAt = now;
        if (now - leftAt < (draft.Trim().Length == 0 ? BlankLeaveMs : DraftLeaveMs)) return;
        Log(draft.Trim().Length == 0 ? "已切换到其他窗口，收起空白输入面板" : "已切换到其他窗口，收起输入面板并保留草稿");
        CloseInput();
    }

    private void ChooseSession(string? terminalId)
    {
        Settings.Binding = terminalId == null ? BindingMode.Auto : BindingMode.Pinned;
        Settings.PinnedTerminal = terminalId;
        Save();
        UpdateBinding(chosen: true);
        Binder.Locked = inputOpen;
        Log("绑定会话：" + (terminalId == null ? "自动" : BoundSession?.Info.Label ?? terminalId));
        RefreshInput();
        StateChanged?.Invoke();
    }

    private void RefreshInput()
    {
        if (input == null || input.IsDisposed || !input.Visible) return;
        var bound = BoundSession;
        var sessions = Sessions.Sessions.Where(s => s.Kind != WorkKind.Closed).OrderByDescending(s => s.ChangedAt)
            .Select(s => new SessionChoice(s.Info.TerminalId, s.Info.Label, s.Busy)).ToList();
        var running = Sessions.Sessions.Count(s => s.Busy);
        string title, detail;
        if (bound == null)
        {
            title = "Claude · 未绑定会话";
            detail = sessions.Count == 0 ? (connected ? "Cage 中还没有正在运行的 Claude 会话。" : "正在连接 Cage…") : "请选择要发送到的会话。";
        }
        else
        {
            title = $"Claude · {WorkBadge(bound.Kind).Item1}";
            detail = bound.Progress.Length > 0 ? bound.Progress : bound.Status.Length > 0 ? bound.Status : "Claude 当前空闲。";
        }
        var desktopActive = DesktopShown || Control != ControlState.Running;
        input.SetState(new InputPanelState(title, TextSanitizer.Clean(detail, 160), bound?.History.TakeLast(3).ToList() ?? [],
            Messages.Items.Where(m => bound != null && m.SessionId == bound.Info.SessionId).ToList(), Control,
            channel.CanSend && bound != null && bound.Info.SessionId.Length > 0 && Settings.AllowMessages, Simulated, bound?.Info.Label ?? "未绑定会话",
            sessions, Settings.Binding == BindingMode.Pinned ? Settings.PinnedTerminal : null, running,
            channel.SupportsDesktopControl, desktopActive, Settings.AllowMessages));
    }

    /// <summary>The panel's note: once it is safely queued the panel closes by itself.</summary>
    private bool Submit(string text)
    {
        if (!SendNote(text)) return false;
        CloseInput();
        if (PetShown && Pet.Visible)
        {
            lookKey = "sent";
            Pet.Apply(new PetStateMapper.Look(PetAnimations.Running, Once: true, Then: PetAnimations.Waiting, Urgent: true));
        }
        return true;
    }

    private void RetryNote(string id)
    {
        if (!Messages.Retry(id)) return; // the same request id: the session drops a repeat
        Log("重新发送消息");
        Follow(Messages.Items.First(m => m.Id == id));
        CloseInput();
        PumpMessages();
    }

    private void Follow(CompanionMessage message)
    {
        note = message;
        noteSince = Now;
        noteSettled = -1;
        tick.Start();
    }

    /// <summary>Queues a note for the bound session, which is fixed from here on. False when it was not taken.</summary>
    public bool SendNote(string text)
    {
        var bound = BoundSession;
        if (bound == null || bound.Info.SessionId.Length == 0 || !Settings.AllowMessages) { Log("未绑定会话，消息未发送"); return false; }
        try
        {
            var message = Messages.Enqueue(bound.Info.SessionId, bound.Info.Label, text, DateTimeOffset.Now);
            Log($"补充消息入队（{message.Text.Length} 字）→ {bound.Info.Label}");
            Follow(message);
        }
        catch (Exception error) when (error is ArgumentException or InvalidOperationException) { Log("无法发送：" + error.Message); return false; }
        PumpMessages();
        return true;
    }

    /// <summary>No input hold stands in the way: ours is confirmed ended and the host reports none.</summary>
    private bool DesktopReleased => hold.Released && !Hold;

    /// <summary>
    /// Sends the oldest waiting note whose session is idle. A busy session gets
    /// its notes when its turn ends: they are never injected into a running
    /// turn, and never marked delivered before the session confirms them. Nothing
    /// goes out while an input hold stands, or Claude would start on it and find
    /// every desktop tool refused. The release never waits for a note, so the two
    /// cannot block each other.
    /// </summary>
    private async void PumpMessages()
    {
        if (disposed) return;
        if (!channel.CanSend || !DesktopReleased)
        {
            if (Messages.Waiting > 0 && !inputOpen) retryTimer.Start(); else retryTimer.Stop();
            return;
        }
        var message = Messages.TakeNext(sessionId => Sessions.Sessions.Any(s => s.Info.SessionId == sessionId && !s.Busy && s.Kind != WorkKind.Closed));
        if (message == null)
        {
            if (Messages.Waiting > 0) retryTimer.Start(); else retryTimer.Stop();
            return;
        }
        try
        {
            var result = await channel.SendAsync(message.SessionId, message.Id, message.Text, lifetime.Token);
            if (disposed) return;
            switch (result.Outcome)
            {
                case DeliveryOutcome.Accepted: Messages.Accepted(message.Id, result.Detail); break;
                case DeliveryOutcome.Busy: Messages.Deferred(message.Id, result.Detail); retryTimer.Start(); return;
                default: Messages.Failed(message.Id, result.Detail); break;
            }
            Log("消息回执：" + result.Detail);
        }
        catch (OperationCanceledException) { return; }
        catch (Exception error) { Messages.Failed(message.Id, "发送失败：" + error.Message); }
        PumpMessages();
    }

    public async Task RequestControl(ControlState state)
    {
        if (!channel.SupportsDesktopControl && !channel.IsSimulated)
        {
            Log("当前连接不支持在本机拦截桌面操作");
            return;
        }
        Log("请求 " + state + (channel.IsSimulated ? "（模拟）" : ""));
        // Taking over is local first: the glow goes at once, whatever the session does.
        if (state == ControlState.TakenOver) Ambient.SetMode(AmbientMode.Off, fast: true);
        var accepted = await channel.RequestAsync(state, lifetime.Token);
        if (!accepted) Log("未能切换到 " + state);
        // Closing ends the input hold: only once the takeover itself stops Claude.
        else if (state == ControlState.TakenOver) CloseInput();
    }

    private void ShowMenu(Point screen)
    {
        menu?.Dispose();
        menu = new ContextMenuStrip { ShowImageMargin = false, Font = new Font("Microsoft YaHei UI", 9f) };
        menu.Items.Add(inputOpen ? "收起输入框" : "展开输入框", null, (_, _) => ToggleInput());
        menu.Items.Add("打开对应 Cage 会话", null, (_, _) => channel.OpenSession(Binder.Bound)).Enabled = Binder.Bound != null;
        var sessions = new ToolStripMenuItem("跟随会话");
        var auto = new ToolStripMenuItem("自动选择", null, (_, _) => ChooseSession(null)) { Checked = Settings.Binding != BindingMode.Pinned };
        sessions.DropDownItems.Add(auto);
        foreach (var s in Sessions.Sessions.Where(s => s.Kind != WorkKind.Closed).OrderByDescending(s => s.ChangedAt))
        {
            var id = s.Info.TerminalId;
            sessions.DropDownItems.Add(new ToolStripMenuItem((s.Busy ? "● " : "") + s.Info.Label, null, (_, _) => ChooseSession(id))
                { Checked = Settings.Binding == BindingMode.Pinned && Settings.PinnedTerminal == id });
        }
        menu.Items.Add(sessions);
        menu.Items.Add(new ToolStripSeparator());
        var desktop = channel.SupportsDesktopControl || channel.IsSimulated;
        menu.Items.Add("暂停桌面操作", null, (_, _) => _ = RequestControl(ControlState.Paused)).Enabled = desktop && Control == ControlState.Running;
        menu.Items.Add("继续桌面操作", null, (_, _) => _ = RequestControl(ControlState.Running)).Enabled = desktop && Control != ControlState.Running;
        menu.Items.Add("立即接管电脑", null, (_, _) => _ = RequestControl(ControlState.TakenOver)).Enabled = desktop && Control != ControlState.TakenOver;
        menu.Items.Add(new ToolStripSeparator());
        menu.Items.Add("回到默认位置", null, (_, _) => ResetPosition());
        menu.Items.Add("关闭桌宠", null, (_, _) => HidePet());
        if (Simulated) { menu.Items.Add(new ToolStripSeparator()); menu.Items.Add("模拟模式：不会操作电脑").Enabled = false; }
        menu.Show(screen);
    }

    public void ResetPosition()
    {
        Settings.PetDisplay = null;
        Settings.PetOffsetRight = Settings.PetOffsetBottom = null;
        avoidedFrom = null;
        Save();
        if (Pet.Visible) Pet.MoveTo(HomePosition());
    }

    // ---------------------------------------------------------------- settings

    public void ApplySettings()
    {
        Settings.Normalize();
        Pet.Speed = Settings.AnimationSpeed;
        Pet.DwellMs = Settings.AnimationDwellMs;
        Pet.MaxOpacity = Settings.PetOpacity;
        if (Sprite != null) { ResizePet(); FollowPet(); }
        var exclude = Settings.ExcludeFromCapture;
        Pet.ExcludeFromCapture = exclude;
        Bubble.ExcludeFromCapture = exclude;
        Ambient.ExcludeFromCapture = exclude;
        if (input != null && !input.IsDisposed) { input.ExcludeFromCapture = exclude; input.SetPalette(BubblePalette.For(Settings.Theme)); }
        Bubble.SetPalette(BubblePalette.For(Settings.Theme));
        UpdateAmbientDisplays();
        Ambient.ApplySettings();
        if (DesktopShown) Ambient.SetMode(PetStateMapper.AmbientFor(Machine.Phase));
        UpdateBinding();
        lookKey = "";
        Refresh();
        StateChanged?.Invoke();
    }

    public void SetControlledDisplay(string device)
    {
        controlledDevice = device;
        Settings.Display = device;
        Save();
        UpdateAmbientDisplays();
    }

    private void UpdateAmbientDisplays()
    {
        var devices = Settings.AmbientDisplays switch
        {
            AmbientDisplayMode.All => Displays.Displays.Select(d => d.Device),
            AmbientDisplayMode.Primary => [Displays.Primary.Device],
            _ => [ControlledDisplay.Device],
        };
        Ambient.SetDisplays(devices);
    }

    public void Save()
    {
        try { Settings.Save(); }
        catch (Exception error) when (error is IOException or UnauthorizedAccessException) { Log("无法保存设置：" + error.Message); }
    }

    public void Dispose()
    {
        if (disposed) return;
        // The release goes out before the channel does; if it is lost, the host's lease ends the hold.
        hold.Set(false);
        disposed = true;
        Detach();
        lifetime.Cancel();
        panelTimer.Dispose();
        tick.Dispose();
        retryTimer.Dispose();
        menu?.Dispose();
        input?.Dispose();
        Ambient.Dispose();
        Bubble.Dispose();
        Pet.Dispose();
        Sprite?.Dispose();
        Displays.Dispose();
        lifetime.Dispose();
    }
}
