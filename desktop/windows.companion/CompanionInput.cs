using System.Drawing.Drawing2D;
using static Cage.Companion.OverlayNativeMethods;

namespace Cage.Companion;

/// <summary>
/// A multi-line text box that sends on Enter but never while an input method
/// is composing or choosing a candidate, and inserts a line on Shift+Enter.
/// </summary>
public sealed class ImeSafeTextBox : TextBox
{
    private const int WM_IME_STARTCOMPOSITION = 0x010D;
    private const int WM_IME_ENDCOMPOSITION = 0x010E;
    private const int WM_IME_COMPOSITION = 0x010F;
    private const int VK_PROCESSKEY = 0xE5;
    private bool composing;
    private long compositionEndedAt;

    public event Action? SubmitRequested;
    public bool Composing => composing;

    public ImeSafeTextBox()
    {
        Multiline = true;
        AcceptsReturn = true;
        WordWrap = true;
        ScrollBars = ScrollBars.None;
        ImeMode = ImeMode.On;
    }

    protected override void WndProc(ref Message m)
    {
        if (m.Msg == WM_IME_STARTCOMPOSITION) composing = true;
        else if (m.Msg == WM_IME_ENDCOMPOSITION) { composing = false; compositionEndedAt = Environment.TickCount64; }
        else if (m.Msg == WM_IME_COMPOSITION && composing) { /* still composing */ }
        base.WndProc(ref m);
    }

    /// <summary>A composition does not outlive the focus, even when its end message never arrives.</summary>
    protected override void OnLostFocus(EventArgs e)
    {
        base.OnLostFocus(e);
        composing = false;
    }

    protected override bool IsInputKey(Keys keyData) => keyData is Keys.Enter or (Keys.Enter | Keys.Shift) || base.IsInputKey(keyData);

    protected override void OnKeyDown(KeyEventArgs e)
    {
        if (e.KeyCode == Keys.Enter && !e.Shift && !e.Control && !e.Alt)
        {
            // The input method takes Enter to confirm its candidate; it arrives as
            // VK_PROCESSKEY or right as the composition ends. Neither sends.
            if (composing || e.KeyValue == VK_PROCESSKEY || Environment.TickCount64 - compositionEndedAt < 60)
            {
                base.OnKeyDown(e);
                return;
            }
            e.SuppressKeyPress = true;
            e.Handled = true;
            SubmitRequested?.Invoke();
            return;
        }
        base.OnKeyDown(e);
    }

    /// <summary>Called by tests: whether Enter would send now.</summary>
    internal bool WouldSubmit(Keys key, int keyValue) =>
        key == Keys.Enter && !composing && keyValue != VK_PROCESSKEY && Environment.TickCount64 - compositionEndedAt >= 60;
}

/// <summary>A session the panel can send to.</summary>
public sealed record SessionChoice(string TerminalId, string Label, bool Busy)
{
    public override string ToString() => (Busy ? "● " : "") + Label;
}

/// <summary>Everything the input panel shows.</summary>
public sealed record InputPanelState(
    string StatusTitle,
    string StatusDetail,
    IReadOnlyList<string> Recent,
    IReadOnlyList<CompanionMessage> Messages,
    ControlState Control,
    bool CanSend,
    bool Simulated,
    string ChannelLabel,
    IReadOnlyList<SessionChoice>? Sessions = null,
    string? Pinned = null,
    int Running = 0,
    bool DesktopControlSupported = false,
    bool DesktopActive = false,
    bool MessagesAllowed = true);

/// <summary>
/// The small panel that opens from the pet: current state, recent progress, a
/// note box with send, and pause, resume and take over. It takes focus only
/// because the user opened it.
/// </summary>
public sealed class CompanionInput : Form
{
    private readonly Label title = new() { AutoSize = false, AutoEllipsis = true, Font = new Font("Microsoft YaHei UI", 10f, FontStyle.Bold) };
    private readonly Label simulated = new() { AutoSize = true, Text = "模拟", Font = new Font("Microsoft YaHei UI", 8f), Padding = new Padding(6, 1, 6, 1), Visible = false };
    private readonly Label detail = new() { AutoSize = false, AutoEllipsis = true, Font = new Font("Microsoft YaHei UI", 9f) };
    private readonly Label recent = new() { AutoSize = false, AutoEllipsis = true, Font = new Font("Microsoft YaHei UI", 8.5f) };
    private readonly ImeSafeTextBox box = new() { BorderStyle = BorderStyle.None, Font = new Font("Microsoft YaHei UI", 10f) };
    private readonly Panel boxFrame = new();
    private readonly Label placeholder = new() { AutoSize = true, Text = "补充指令…（Enter 发送，Shift+Enter 换行）", Font = new Font("Microsoft YaHei UI", 9.5f) };
    private readonly Label receipt = new() { AutoSize = false, AutoEllipsis = true, Font = new Font("Microsoft YaHei UI", 8.5f) };
    private readonly Label warning = new() { AutoSize = false, AutoEllipsis = true, Font = new Font("Microsoft YaHei UI", 8.5f), Visible = false };
    private readonly Button pause = new() { Text = "暂停" };
    private readonly Button resume = new() { Text = "继续" };
    private readonly Button takeOver = new() { Text = "接管电脑" };
    private readonly Button send = new() { Text = "发送" };
    private readonly Button close = new() { Text = "✕" };
    private readonly Label target = new() { AutoSize = false, Text = "发送到", Font = new Font("Microsoft YaHei UI", 8.5f), TextAlign = ContentAlignment.MiddleLeft };
    private readonly ComboBox sessions = new() { DropDownStyle = ComboBoxStyle.DropDownList, Font = new Font("Microsoft YaHei UI", 9f), FlatStyle = FlatStyle.Flat };
    private readonly LinkLabel open = new() { AutoSize = false, Text = "打开会话", Font = new Font("Microsoft YaHei UI", 8.5f), TextAlign = ContentAlignment.MiddleRight };
    private readonly Label running = new() { AutoSize = false, AutoEllipsis = true, Font = new Font("Microsoft YaHei UI", 8.5f) };
    private readonly LinkLabel cancel = new() { AutoSize = false, Text = "取消发送", Font = new Font("Microsoft YaHei UI", 8.5f), TextAlign = ContentAlignment.MiddleRight, Visible = false };
    private readonly ToolTip tips = new();
    private string? cancelId;
    private string? retryId;
    private bool loadingSessions;
    private BubblePalette palette = BubblePalette.Light;
    private bool excluded;

    /// <summary>Takes the note; false leaves the text in the box.</summary>
    public event Func<string, bool>? SendRequested;
    public event Action<ControlState>? ControlRequested;
    public event Action? CloseRequested;
    /// <summary>The user chose a session (null: automatic).</summary>
    public event Action<string?>? SessionChosen;
    public event Action<string>? CancelRequested;
    public event Action<string>? RetryRequested;
    public event Action? OpenSessionRequested;

    public CompanionInput()
    {
        FormBorderStyle = FormBorderStyle.None;
        ShowInTaskbar = false;
        TopMost = true;
        StartPosition = FormStartPosition.Manual;
        // Laid out at 96 dpi and scaled to the monitor explicitly in Open;
        // fonts are in points and follow the DPI by themselves.
        AutoScaleMode = AutoScaleMode.None;
        KeyPreview = true;
        ClientSize = new Size(360, 352);
        Text = "Cage Companion";
        DoubleBuffered = true;

        title.SetBounds(16, 12, 252, 24);
        simulated.Location = new Point(272, 15);
        close.SetBounds(326, 10, 24, 24);
        target.SetBounds(16, 42, 44, 24);
        sessions.SetBounds(60, 42, 210, 24);
        open.SetBounds(274, 42, 70, 24);
        running.SetBounds(16, 70, 328, 18);
        detail.SetBounds(16, 90, 328, 40);
        recent.SetBounds(16, 130, 328, 46);
        boxFrame.SetBounds(16, 180, 328, 74);
        box.SetBounds(8, 7, 312, 60);
        placeholder.Location = new Point(10, 8);
        boxFrame.Controls.Add(placeholder);
        boxFrame.Controls.Add(box);
        receipt.SetBounds(16, 258, 250, 20);
        cancel.SetBounds(266, 258, 78, 20);
        warning.SetBounds(16, 278, 328, 32);
        pause.SetBounds(16, 312, 60, 30);
        resume.SetBounds(82, 312, 60, 30);
        takeOver.SetBounds(148, 312, 86, 30);
        send.SetBounds(270, 312, 74, 30);
        Controls.AddRange([title, simulated, close, target, sessions, open, running, detail, recent, boxFrame, receipt, cancel, warning, pause, resume, takeOver, send]);
        sessions.SelectedIndexChanged += (_, _) =>
        {
            if (loadingSessions) return;
            SessionChosen?.Invoke(sessions.SelectedItem is SessionChoice { TerminalId.Length: > 0 } choice ? choice.TerminalId : null);
        };
        open.LinkClicked += (_, _) => OpenSessionRequested?.Invoke();
        cancel.LinkClicked += (_, _) =>
        {
            if (retryId != null) RetryRequested?.Invoke(retryId);
            else if (cancelId != null) CancelRequested?.Invoke(cancelId);
        };
        foreach (var button in new[] { pause, resume, takeOver, send, close })
        {
            button.FlatStyle = FlatStyle.Flat;
            button.Font = new Font("Microsoft YaHei UI", 9f);
            button.Cursor = Cursors.Hand;
            button.TabStop = button != close;
        }
        close.FlatAppearance.BorderSize = 0;
        close.Font = new Font("Segoe UI", 9f);
        placeholder.Click += (_, _) => box.Focus();
        box.TextChanged += (_, _) => { placeholder.Visible = box.TextLength == 0; send.Enabled = box.TextLength > 0 && sendAllowed; };
        box.SubmitRequested += Submit;
        send.Click += (_, _) => Submit();
        pause.Click += (_, _) => ControlRequested?.Invoke(ControlState.Paused);
        resume.Click += (_, _) => ControlRequested?.Invoke(ControlState.Running);
        takeOver.Click += (_, _) => ControlRequested?.Invoke(ControlState.TakenOver);
        close.Click += (_, _) => CloseRequested?.Invoke();
        ApplyPalette(palette);
    }

    private bool sendAllowed = true;
    private float appliedScale = 1f;

    /// <summary>The text box, for focus checks in the harness.</summary>
    public ImeSafeTextBox TextBox => box;

    protected override CreateParams CreateParams
    {
        get
        {
            var parameters = base.CreateParams;
            parameters.ExStyle |= WS_EX_TOOLWINDOW | WS_EX_TOPMOST;
            return parameters;
        }
    }

    protected override void OnHandleCreated(EventArgs e)
    {
        base.OnHandleCreated(e);
        // Windows 11 rounded corners and its shadow for a borderless window.
        var round = 2;
        DwmSetWindowAttribute(Handle, 33, ref round, sizeof(int));
        ExcludeFromCapture = excluded;
    }

    [System.ComponentModel.DesignerSerializationVisibility(System.ComponentModel.DesignerSerializationVisibility.Hidden)]
    public bool ExcludeFromCapture
    {
        get => excluded;
        set
        {
            excluded = value;
            if (IsHandleCreated) SetWindowDisplayAffinity(Handle, value ? WDA_EXCLUDEFROMCAPTURE : WDA_NONE);
        }
    }

    protected override bool ProcessCmdKey(ref Message msg, Keys keyData)
    {
        if (keyData == Keys.Escape && !box.Composing) { CloseRequested?.Invoke(); return true; }
        return base.ProcessCmdKey(ref msg, keyData);
    }

    /// <summary>Enter or the send button. The box empties only once the note is safely queued.</summary>
    internal void Submit()
    {
        var text = box.Text.Trim();
        if (text.Length == 0 || !sendAllowed || box.Composing) return;
        if (SendRequested?.Invoke(text) == true) box.Clear();
    }

    /// <summary>The panel is in use: it has the focus (an input method's candidate window does not take it) or its session list is open.</summary>
    public bool Engaged => ContainsFocus || sessions.DroppedDown;

    public void SetPalette(BubblePalette next) { palette = next; ApplyPalette(next); }

    private void ApplyPalette(BubblePalette p)
    {
        var dark = p == BubblePalette.Dark;
        BackColor = dark ? Color.FromArgb(40, 42, 48) : Color.FromArgb(252, 252, 253);
        ForeColor = p.Text;
        title.ForeColor = p.Text;
        detail.ForeColor = p.Text;
        recent.ForeColor = p.Secondary;
        target.ForeColor = p.Secondary;
        running.ForeColor = p.Secondary;
        sessions.BackColor = dark ? Color.FromArgb(30, 31, 36) : Color.White;
        sessions.ForeColor = p.Text;
        foreach (var link in new[] { open, cancel }) { link.LinkColor = Color.FromArgb(0x3B, 0x82, 0xF6); link.ActiveLinkColor = link.LinkColor; }
        receipt.ForeColor = p.Secondary;
        placeholder.ForeColor = p.Secondary;
        warning.ForeColor = Color.FromArgb(0xB4, 0x6A, 0x0C);
        simulated.BackColor = Color.FromArgb(dark ? 90 : 255, 0xFF, 0xE2, 0xB0);
        simulated.ForeColor = Color.FromArgb(0x8A, 0x52, 0x00);
        boxFrame.BackColor = dark ? Color.FromArgb(30, 31, 36) : Color.White;
        box.BackColor = boxFrame.BackColor;
        box.ForeColor = p.Text;
        placeholder.BackColor = boxFrame.BackColor;
        foreach (var b in new[] { pause, resume, takeOver, close })
        {
            b.BackColor = dark ? Color.FromArgb(52, 55, 62) : Color.FromArgb(240, 242, 245);
            b.ForeColor = p.Text;
            b.FlatAppearance.BorderColor = dark ? Color.FromArgb(70, 74, 82) : Color.FromArgb(220, 224, 230);
        }
        takeOver.ForeColor = dark ? Color.FromArgb(255, 170, 150) : Color.FromArgb(0xC0, 0x3A, 0x22);
        send.BackColor = Color.FromArgb(0x3B, 0x82, 0xF6);
        send.ForeColor = Color.White;
        send.FlatAppearance.BorderColor = send.BackColor;
        close.BackColor = BackColor;
        Invalidate(true);
    }

    protected override void OnPaint(PaintEventArgs e)
    {
        base.OnPaint(e);
        // Outline the text box softly.
        var r = boxFrame.Bounds;
        r.Inflate(1, 1);
        e.Graphics.SmoothingMode = SmoothingMode.AntiAlias;
        using var pen = new Pen(box.Focused ? Color.FromArgb(0x7C, 0xA8, 0xF8) : (palette == BubblePalette.Dark ? Color.FromArgb(70, 74, 82) : Color.FromArgb(214, 219, 226)));
        e.Graphics.DrawRectangle(pen, r);
    }

    public void SetState(InputPanelState state)
    {
        title.Text = state.StatusTitle;
        detail.Text = state.StatusDetail;
        recent.Text = state.Recent.Count == 0 ? "" : string.Join("\n", state.Recent.TakeLast(3).Select(r => "· " + r));
        simulated.Visible = state.Simulated;
        sendAllowed = state.CanSend;
        send.Enabled = state.CanSend && box.TextLength > 0;
        box.ReadOnly = !state.CanSend;
        placeholder.Text = !state.MessagesAllowed ? "已在设置中关闭通过桌宠发送消息"
            : state.CanSend ? "补充指令…（Enter 发送，Shift+Enter 换行）"
            : state.ChannelLabel != "未绑定会话" ? "Claude 桌面版会话没有消息通道，请在上方选择 Cage 会话" : "未绑定会话：请在上方选择要发送到的会话";
        // The session list; the choice shown is where a note goes.
        loadingSessions = true;
        var choices = state.Sessions ?? [];
        var auto = new SessionChoice("", "自动选择" + (state.Pinned == null && state.ChannelLabel.Length > 0 ? $"（{state.ChannelLabel}）" : ""), false);
        sessions.Items.Clear();
        sessions.Items.Add(auto);
        foreach (var choice in choices) sessions.Items.Add(choice);
        sessions.SelectedItem = state.Pinned == null ? auto : choices.FirstOrDefault(c => c.TerminalId == state.Pinned) ?? (object)auto;
        loadingSessions = false;
        open.Enabled = state.ChannelLabel != "未绑定会话";
        running.Text = state.Running > 1 ? $"{state.Running} 个会话正在工作" : state.Running == 1 ? "1 个会话正在工作" : "";
        // Pause and takeover only where the host really stops desktop tools.
        var desktop = state.DesktopControlSupported || state.Simulated;
        pause.Enabled = desktop && state.Control == ControlState.Running;
        resume.Enabled = desktop && state.Control != ControlState.Running;
        takeOver.Enabled = desktop && state.Control != ControlState.TakenOver;
        var hint = desktop ? "" : "当前连接不支持在本机拦截桌面操作";
        foreach (var b in new[] { pause, resume, takeOver }) tips.SetToolTip(b, hint);
        var last = state.Messages.LastOrDefault();
        var waiting = state.Messages.Count(m => m.Status is MessageStatus.Queued or MessageStatus.Sending or MessageStatus.Held);
        receipt.Text = last == null ? (state.CanSend ? $"发送到：{state.ChannelLabel}" : "")
            : $"{Receipt(last)}{(waiting > 0 ? $" · 待发送 {waiting} 条" : "")}";
        var queued = state.Messages.LastOrDefault(m => m.Status == MessageStatus.Queued);
        cancelId = queued?.Id;
        retryId = last?.Status == MessageStatus.Failed ? last.Id : null;
        cancel.Text = retryId != null ? "重新发送" : "取消发送";
        cancel.Visible = queued != null || retryId != null;
        warning.Visible = state.Simulated || state.DesktopActive;
        warning.Text = state.Simulated ? "当前为模拟测试：消息不会发给 Claude，暂停和接管也不会真正停止桌面控制。"
            : state.Control == ControlState.Paused ? "你已暂停桌面操作；发送消息不会恢复，点“继续”才会恢复"
            : state.Control == ControlState.TakenOver ? "你已接管电脑；发送消息不会交还，点“继续”才会恢复"
            : state.DesktopActive ? "输入期间桌面操作已暂停，发送或收起后继续" : "";
        warning.ForeColor = state.Simulated ? Color.FromArgb(0xB4, 0x6A, 0x0C) : Color.FromArgb(0x4C, 0x7A, 0xC0);
    }

    private static string Receipt(CompanionMessage m) => m.Status switch
    {
        MessageStatus.Queued => "⏳ " + m.Detail,
        MessageStatus.Held => "⏳ " + m.Detail,
        MessageStatus.Sending => "↗ 正在发送…",
        MessageStatus.Accepted => "↗ " + m.Detail,
        MessageStatus.Delivered => "✓ " + m.Detail,
        MessageStatus.Failed => "⚠ " + m.Detail,
        MessageStatus.Cancelled => "已取消",
        _ => m.Detail,
    };

    /// <summary>Places the panel beside the pet, inside the work area, then takes focus for typing.</summary>
    public void Open(Rectangle pet, Rectangle workArea, double dpiScale)
    {
        var k = (float)dpiScale;
        if (Math.Abs(k - appliedScale) > 0.01)
        {
            Scale(new SizeF(k / appliedScale, k / appliedScale));
            appliedScale = k;
        }
        if (!Visible)
        {
            Show();
        }
        var size = Size;
        var gap = (int)Math.Round(8 * dpiScale);
        var left = pet.Right - size.Width;
        var top = pet.Top - gap - size.Height;
        if (top < workArea.Top + gap) top = pet.Bottom + gap;
        if (top + size.Height > workArea.Bottom - gap) top = workArea.Bottom - gap - size.Height;
        left = Math.Clamp(left, workArea.Left + gap, Math.Max(workArea.Left + gap, workArea.Right - gap - size.Width));
        // Avoid covering the pet when it is placed beside it.
        if (new Rectangle(left, top, size.Width, size.Height).IntersectsWith(pet))
            left = pet.Left - gap - size.Width >= workArea.Left ? pet.Left - gap - size.Width : pet.Right + gap;
        Location = new Point(left, top);
        Activate();
        SetForegroundWindow(Handle);
        box.Focus();
    }
}
