using System.Diagnostics;
using System.Text.Json;
using Cage.Companion;
using Cage.Companion.Pets;

namespace Cage.Companion.Dev;

/// <summary>
/// The harness window: every pet, glow, bubble and control state can be shown
/// from here with simulated events only.
/// </summary>
public sealed class DevControlPanel : Form
{
    private readonly DevOptions options;
    private readonly CompanionSettings settings;
    private readonly CodexPetProvider pets;
    private readonly CompanionController controller;
    private readonly MockEventSource mock = new();
    private readonly ListBox log = new() { Dock = DockStyle.Fill, IntegralHeight = false, Font = new Font("Microsoft YaHei UI", 8.5f), HorizontalScrollbar = true };
    private readonly Label stats = new() { Dock = DockStyle.Top, AutoSize = false, Font = new Font("Consolas", 8.5f), Padding = new Padding(4, 2, 4, 2) };
    private readonly ComboBox petBox = new() { DropDownStyle = ComboBoxStyle.DropDownList };
    private readonly ComboBox displayBox = new() { DropDownStyle = ComboBoxStyle.DropDownList };
    private readonly System.Windows.Forms.Timer statsTimer = new() { Interval = 1000 };
    private readonly Stopwatch wall = Stopwatch.StartNew();
    private TimeSpan lastCpu; private double lastWall;
    private bool loading;
    private readonly List<Action> refreshers = [];
    // Layout is in logical pixels scaled by the monitor's DPI; fonts in points follow it on their own.
    private readonly float k = 1f;
    private int S(int logical) => (int)Math.Round(logical * k);
    private readonly string outputDirectory = Path.Combine(AppContext.BaseDirectory, "captures");

    public DevControlPanel(DevOptions options, CompanionSettings settings, CodexPetProvider pets, string? startupPet, List<string> problems)
    {
        this.options = options;
        this.settings = settings;
        this.pets = pets;
        Text = "Cage Companion 开发调试面板 · 模拟模式";
        Font = new Font("Microsoft YaHei UI", 9f);
        AutoScaleMode = AutoScaleMode.None;
        k = DeviceDpi / 96f;
        ClientSize = new Size(S(600), S(860));
        StartPosition = FormStartPosition.Manual;
        Location = new Point(40, 40);

        controller = new CompanionController(settings, pets);
        controller.Logged += Log;
        mock.Logged += text => BeginInvoke(() => Log($"{DateTime.Now:HH:mm:ss.fff} {text}"));
        controller.Attach(mock, mock);

        var tabs = new TabControl { Dock = DockStyle.Fill };
        tabs.TabPages.Add(PetTab());
        tabs.TabPages.Add(AmbientTab());
        tabs.TabPages.Add(PointerTab());
        tabs.TabPages.Add(SimulationTab());
        tabs.TabPages.Add(SystemTab());
        var bottom = new Panel { Dock = DockStyle.Bottom, Height = S(220) };
        stats.Height = S(40);
        petBox.Width = S(250);
        displayBox.Width = S(250);
        bottom.Controls.Add(log);
        bottom.Controls.Add(stats);
        Controls.Add(tabs);
        Controls.Add(bottom);

        foreach (var problem in problems.Concat(pets.Problems)) Log("⚠ " + problem);
        ReloadPets(startupPet);
        statsTimer.Tick += (_, _) => UpdateStats();
        statsTimer.Start();
        Shown += async (_, _) => await OnStartup();
    }

    private async Task OnStartup()
    {
        Log($"数据目录：{options.DataDirectory}");
        Log($"截图排除：{(settings.ExcludeFromCapture ? "开启（正式控制模式）" : "关闭（开发预览模式，截图能看到桌宠）")}");
        foreach (var d in controller.Displays.Displays) Log("显示器 " + d);
        if (options.SelfTest) await SelfTest();
        else if (options.PointerCheck) await CheckPointer();
        else if (options.RealClick is { } at)
        {
            ShowInTaskbar = false; // an icon more would move the others
            Hide();
            await Task.Delay(1500);
            await new PointerCheck(controller, Log, outputDirectory).ClickOnce(PluginFolder, at);
        }
        else if (options.Workflow) await RunWorkflow();
        if (options.ExitAfterSeconds > 0)
        {
            await Task.Delay(options.ExitAfterSeconds * 1000);
            Close();
        }
    }

    // ------------------------------------------------------------------ UI helpers

    private GroupBox Group(string title, params Control[] controls)
    {
        // A wrapping flow needs a width limit to compute its height.
        var flow = new FlowLayoutPanel
        {
            AutoSize = true, AutoSizeMode = AutoSizeMode.GrowAndShrink, WrapContents = true,
            Location = new Point(S(6), S(20)), MaximumSize = new Size(S(552), 0), MinimumSize = new Size(S(552), 0),
        };
        flow.Controls.AddRange(controls);
        var group = new GroupBox { Text = title, Dock = DockStyle.Top, AutoSize = true, AutoSizeMode = AutoSizeMode.GrowAndShrink, Padding = new Padding(S(4)) };
        group.Controls.Add(flow);
        return group;
    }

    private Button NewButton(string text, int width)
    {
        var button = new Button { Text = text, AutoSize = width == 0, Height = S(30), Margin = new Padding(S(3)), Padding = new Padding(S(4), 0, S(4), 0) };
        if (width > 0) button.Width = S(width);
        else button.MinimumSize = new Size(S(72), S(30));
        return button;
    }

    private Button B(string text, Action action, int width = 0)
    {
        var button = NewButton(text, width);
        button.Click += (_, _) => action();
        return button;
    }

    private Button B(string text, Func<Task> action, int width = 0)
    {
        var button = NewButton(text, width);
        button.Click += async (_, _) => await action();
        return button;
    }

    private Control Slider(string label, int min, int max, Func<int> get, Action<int> set, Func<int, string> format)
    {
        var panel = new FlowLayoutPanel { AutoSize = true, WrapContents = false, Margin = new Padding(0) };
        var name = new Label { Text = label, Width = S(92), TextAlign = ContentAlignment.MiddleLeft, Height = S(30) };
        var bar = new TrackBar { Minimum = min, Maximum = max, Width = S(340), TickStyle = TickStyle.None, AutoSize = false, Height = S(30) };
        var value = new Label { Width = S(90), TextAlign = ContentAlignment.MiddleLeft, Height = S(30) };
        void Load() { loading = true; bar.Value = Math.Clamp(get(), min, max); value.Text = format(bar.Value); loading = false; }
        bar.ValueChanged += (_, _) =>
        {
            value.Text = format(bar.Value);
            if (loading) return;
            set(bar.Value);
            controller.ApplySettings();
            controller.Save();
        };
        refreshers.Add(Load);
        Load();
        panel.Controls.AddRange([name, bar, value]);
        return panel;
    }

    private TabPage Page(string title, params Control[] groups)
    {
        var page = new TabPage(title) { AutoScroll = true, Padding = new Padding(S(4)) };
        // Dock=Top stacks in reverse add order.
        foreach (var group in groups.Reverse()) page.Controls.Add(group);
        return page;
    }

    private void Log(string text)
    {
        if (IsDisposed) return;
        if (InvokeRequired) { BeginInvoke(() => Log(text)); return; }
        log.Items.Add(text);
        while (log.Items.Count > 400) log.Items.RemoveAt(0);
        log.TopIndex = Math.Max(0, log.Items.Count - 1);
        Debug.WriteLine(text);
    }

    // ------------------------------------------------------------------ tabs

    private TabPage PetTab()
    {
        petBox.SelectedIndexChanged += (_, _) =>
        {
            if (loading || petBox.SelectedItem is not PetDefinition pet) return;
            if (controller.SelectPet(pet.Id) is { } error) Log("⚠ " + error);
        };
        var resident = new CheckBox { Text = "常驻桌宠（与 Cage 托盘/设置页的「显示桌宠」开关相同）", AutoSize = true, Checked = settings.Enabled };
        resident.CheckedChanged += (_, _) =>
        {
            if (loading) return;
            settings.Enabled = resident.Checked;
            controller.Save();
            controller.ApplyResident();
            Log("常驻桌宠：" + (resident.Checked ? "开" : "关"));
        };
        controller.HideRequested += () => { loading = true; resident.Checked = false; loading = false; Log("桌宠菜单关闭了常驻桌宠"); };
        refreshers.Add(() => { loading = true; resident.Checked = settings.Enabled; loading = false; });
        var animationButtons = CodexLayout.Specs.Select(s => (Control)B(s.Name, () => controller.PreviewAnimation(s.Name), 108)).ToArray();
        return Page("桌宠",
            Group("显示", resident, B("显示桌宠", controller.EnsureShown), B("隐藏桌宠", controller.HidePet), B("回到右下角", controller.ResetPosition),
                B("展开输入框", () => { controller.EnsureShown(); controller.OpenInput(); })),
            Group("选择桌宠", petBox, B("导入 Codex 桌宠…", ImportPet), B("移除所选导入桌宠", RemovePet)),
            Group("预览动画（共 9 种）", animationButtons),
            Group("大小与节奏",
                Slider("桌宠宽度", 64, 192, () => settings.PetWidth, v => settings.PetWidth = v, v => $"{v} px"),
                Slider("动画速度", 25, 300, () => (int)Math.Round(settings.AnimationSpeed * 100), v => settings.AnimationSpeed = v / 100.0, v => $"{v}%"),
                Slider("切换防抖", 0, 1500, () => settings.AnimationDwellMs, v => settings.AnimationDwellMs = v, v => $"{v} ms")));
    }

    private TabPage AmbientTab()
    {
        var enabled = new CheckBox { Text = "显示四周氛围条", AutoSize = true, Checked = settings.AmbientEnabled };
        enabled.CheckedChanged += (_, _) => { settings.AmbientEnabled = enabled.Checked; controller.ApplySettings(); controller.Save(); };
        var modes = Enum.GetValues<AmbientMode>().Where(m => m != AmbientMode.Off).ToArray();
        var modeBox = new ComboBox { DropDownStyle = ComboBoxStyle.DropDownList, Width = S(200) };
        string ModeName(AmbientMode m) => m switch
        {
            AmbientMode.Observe => "观察屏幕（浅蓝）", AmbientMode.Think => "等待决策（淡紫呼吸）", AmbientMode.Pointer => "鼠标操作（蓝紫流动）",
            AmbientMode.Typing => "键盘输入（浅青）", AmbientMode.Loading => "等待加载（暗淡蓝）", AmbientMode.Approval => "等待确认（浅金）",
            AmbientMode.Paused => "用户暂停（灰蓝）", AmbientMode.Success => "任务成功（浅绿）", AmbientMode.Failure => "任务失败（珊瑚）", _ => m.ToString(),
        };
        foreach (var m in modes) modeBox.Items.Add(ModeName(m));
        modeBox.SelectedIndex = 0;
        var colorButtons = new Button[3];
        Color[] defaults = [AmbientLook.Blue, AmbientLook.Lavender, AmbientLook.Aqua];
        for (var i = 0; i < 3; i++)
        {
            var index = i;
            var button = new Button { Width = S(90), Height = S(30), Text = "颜色 " + (i + 1), FlatStyle = FlatStyle.Flat, Margin = new Padding(S(3)) };
            void Paint()
            {
                var colors = settings.AmbientColors;
                button.BackColor = colors != null && CompanionSettings.TryParseColor(colors[index], out var c) ? c : defaults[index];
                button.Text = colors == null ? "状态色" : CompanionSettings.ToHex(button.BackColor);
            }
            button.Click += (_, _) =>
            {
                using var dialog = new ColorDialog { Color = button.BackColor, FullOpen = true };
                if (dialog.ShowDialog(this) != DialogResult.OK) return;
                var colors = settings.AmbientColors?.ToArray() ?? defaults.Select(CompanionSettings.ToHex).ToArray();
                colors[index] = CompanionSettings.ToHex(dialog.Color);
                settings.AmbientColors = colors;
                controller.ApplySettings();
                controller.Save();
                foreach (var r in refreshers) r();
            };
            refreshers.Add(Paint);
            Paint();
            colorButtons[i] = button;
        }
        displayBox.SelectedIndexChanged += (_, _) =>
        {
            if (loading || displayBox.SelectedItem is not DisplayInfo d) return;
            controller.SetControlledDisplay(d.Device);
            Log("当前控制显示器：" + d);
        };
        var scope = new ComboBox { DropDownStyle = ComboBoxStyle.DropDownList, Width = S(160) };
        scope.Items.AddRange(["当前受控显示器", "主显示器", "全部显示器"]);
        scope.SelectedIndex = (int)settings.AmbientDisplays;
        scope.SelectedIndexChanged += (_, _) => { settings.AmbientDisplays = (AmbientDisplayMode)scope.SelectedIndex; controller.ApplySettings(); controller.Save(); };
        controller.Displays.Changed += (_, _) => BeginInvoke(ReloadDisplays);
        ReloadDisplays();
        var strength = new ComboBox { DropDownStyle = ComboBoxStyle.DropDownList, Width = S(160) };
        strength.Items.AddRange(["轻柔", "标准", "醒目"]);
        strength.SelectedIndex = (int)settings.AmbientStrength;
        strength.SelectedIndexChanged += (_, _) => { settings.SetStrength((AmbientStrength)strength.SelectedIndex); controller.ApplySettings(); controller.Save(); foreach (var r in refreshers) r(); };
        return Page("氛围条",
            Group("强度", strength),
            Group("开关与预览", enabled, modeBox, B("预览", () => controller.PreviewAmbient(modes[modeBox.SelectedIndex])), B("淡出", () => controller.PreviewAmbient(AmbientMode.Off))),
            Group("颜色", colorButtons[0], colorButtons[1], colorButtons[2],
                B("恢复状态颜色", () => { settings.AmbientColors = null; controller.ApplySettings(); controller.Save(); foreach (var r in refreshers) r(); }, 110)),
            Group("参数",
                Slider("亮度", 30, 160, () => (int)Math.Round(settings.AmbientBrightness * 100), v => settings.AmbientBrightness = v / 100.0, v => $"{v}%"),
                Slider("柔光宽度", 8, 60, () => (int)Math.Round(settings.AmbientWidth), v => settings.AmbientWidth = v, v => $"{v} px"),
                Slider("亮线宽度", 10, 80, () => (int)Math.Round(settings.AmbientLineWidth * 10), v => settings.AmbientLineWidth = v / 10.0, v => $"{v / 10.0:0.0} px"),
                Slider("呼吸周期", 15, 100, () => (int)Math.Round(settings.BreathePeriodSeconds * 10), v => settings.BreathePeriodSeconds = v / 10.0, v => $"{v / 10.0:0.0} 秒"),
                Slider("流动周期", 4, 30, () => (int)Math.Round(settings.FlowPeriodSeconds), v => settings.FlowPeriodSeconds = v, v => $"{v} 秒")),
            Group("显示器", new Label { Text = "当前控制：", AutoSize = true, Padding = new Padding(0, S(6), 0, 0) }, displayBox,
                new Label { Text = "氛围条范围：", AutoSize = true, Padding = new Padding(0, S(6), 0, 0) }, scope));
    }

    private TabPage PointerTab()
    {
        CheckBox Switch(string text, Func<bool> get, Action<bool> set)
        {
            var box = new CheckBox { Text = text, AutoSize = true, Checked = get() };
            box.CheckedChanged += (_, _) => { set(box.Checked); controller.ApplySettings(); controller.Save(); };
            return box;
        }
        var color = new ComboBox { DropDownStyle = ComboBoxStyle.DropDownList, Width = S(160) };
        color.Items.AddRange(["蓝紫", "蓝", "青", "珊瑚"]);
        color.SelectedIndex = (int)settings.PointerColor;
        color.SelectedIndexChanged += (_, _) => { settings.PointerColor = (PointerColor)color.SelectedIndex; controller.ApplySettings(); controller.Save(); };
        return Page("AI 鼠标",
            Group("开关", Switch("显示 Claude 的鼠标", () => settings.PointerEnabled, v => settings.PointerEnabled = v), Switch("名称标签", () => settings.PointerLabel, v => settings.PointerLabel = v),
                Switch("移动轨迹", () => settings.PointerTrail, v => settings.PointerTrail = v), Switch("点击波纹", () => settings.PointerRipple, v => settings.PointerRipple = v),
                Switch("拖动轨迹", () => settings.PointerDrag, v => settings.PointerDrag = v), Switch("滚动提示", () => settings.PointerScroll, v => settings.PointerScroll = v)),
            Group("外观", color,
                Slider("大小", 18, 56, () => (int)Math.Round(settings.PointerSize), v => settings.PointerSize = v, v => $"{v} px"),
                Slider("不透明度", 40, 100, () => (int)Math.Round(settings.PointerOpacity * 100), v => settings.PointerOpacity = v / 100.0, v => $"{v}%")),
            Group("检查", B("预览", controller.PreviewPointer), B("真实精度测试（会控制鼠标约 40 秒）", CheckPointer, 260)));
    }

    private static string PluginFolder => Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.UserProfile), ".claude-cage", "plugins", "desktop-control");

    private async Task CheckPointer()
    {
        object report;
        try { report = await new PointerCheck(controller, Log, outputDirectory).Run(PluginFolder); }
        catch (Exception error) { report = new { error = error.ToString() }; Log("指针精度测试失败：" + error.Message); }
        Directory.CreateDirectory(outputDirectory);
        File.WriteAllText(Path.Combine(outputDirectory, "pointer-check.json"), JsonSerializer.Serialize(report, new JsonSerializerOptions { WriteIndented = true, Encoder = System.Text.Encodings.Web.JavaScriptEncoder.UnsafeRelaxedJsonEscaping }));
    }

    private TabPage SimulationTab()
    {
        var text = new TextBox { Width = S(540), Height = S(54), Multiline = true, Text = "正在检查当前浏览器中的教务系统登录状态，接下来会进入课表查询页面。" };
        var toolButtons = ToolCatalog.DesktopControl.Select(t => (Control)B(t.Name, () => SimulateTool(t.Name), 108)).ToArray();
        var x = new NumericUpDown { Minimum = -20000, Maximum = 20000, Width = S(80) };
        var y = new NumericUpDown { Minimum = -20000, Maximum = 20000, Width = S(80) };
        var busy = new CheckBox { Text = "模拟会话忙碌（消息排队）", AutoSize = true };
        busy.CheckedChanged += (_, _) => mock.SimulateBusy = busy.Checked;
        return Page("模拟事件",
            Group("气泡", text, B("显示为气泡", () => controller.ShowBubbleText(text.Text)), B("清除", controller.ClearBubbleText),
                B("模拟流式工作说明", async () => { var s = mock.Main; if (!s.Busy) s.Prompt(); await s.Say(text.Text, CancellationToken.None); }, 130)),
            Group("Claude 普通工作（真实协议的模拟会话快照）",
                B("普通对话", async () => { var s = mock.Main; s.Prompt(); await Task.Delay(800); await s.Say("好的，这个问题的答案是……", CancellationToken.None); s.Finish(); }, 96),
                B("读取文件", () => mock.Main.Busy ? mock.Main.Tool("Read", "CompanionController.cs", 1200, CancellationToken.None) : StartThen(s => s.Tool("Read", "CompanionController.cs", 1200, CancellationToken.None)), 96),
                B("搜索代码", () => StartThen(s => s.Tool("Grep", "", 1200, CancellationToken.None)), 96),
                B("修改文件", () => StartThen(s => s.Tool("Edit", "SessionModel.cs", 1500, CancellationToken.None)), 96),
                B("运行命令", () => StartThen(s => s.Tool("Bash", "List project files", 1200, CancellationToken.None)), 96),
                B("编译", () => StartThen(s => s.Tool("Bash", "Build the companion library", 2000, CancellationToken.None)), 96),
                B("运行测试", () => StartThen(s => s.Tool("Bash", "Run companion tests", 2000, CancellationToken.None)), 96),
                B("搜索资料", () => StartThen(s => s.Tool("WebSearch", "", 1200, CancellationToken.None)), 96),
                B("MCP 工具", () => StartThen(s => s.Tool("mcp__github__search_issues", "", 1200, CancellationToken.None)), 96),
                B("等待授权", () => StartThen(async s => { s.Approval("Bash", true); await Task.Delay(3000); s.Approval("Bash", false); }), 96),
                B("任务完成", () => { var s = mock.Main; if (!s.Busy) s.Prompt(); s.Finish(); }, 96),
                B("执行失败", () => { var s = mock.Main; if (!s.Busy) s.Prompt(); s.Finish(success: false); }, 96),
                B("用户停止", () => { var s = mock.Main; if (!s.Busy) s.Prompt(); s.Stop(); }, 96),
                B("会话关闭", () => mock.Main.Close(), 96),
                B("新建模拟会话", () => { var s = mock.AddSession("模拟会话 " + (mock.Sessions.Count + 1), "demo"); Log("新会话 " + s.Info.Label); }, 110)),
            Group("desktop-control 工具（13 种）", toolButtons),
            Group("状态",
                B("开始控制", () => mock.Emit(new ControlStarted("sim-session", "模拟会话"))),
                B("等待确认", () => mock.Emit(new ApprovalRequested("即将提交表单，需要你确认。"))),
                B("确认通过", () => mock.Emit(new ApprovalResolved(true))),
                B("暂停", () => controller.RequestControl(ControlState.Paused)),
                B("继续", () => controller.RequestControl(ControlState.Running)),
                B("接管", () => controller.RequestControl(ControlState.TakenOver)),
                B("工具失败", () => mock.Tool("click", 300, fail: true)),
                B("任务成功", () => mock.Emit(new ControlFinished(true))),
                B("任务失败", () => mock.Emit(new ControlFinished(false)))),
            Group("自动避让", new Label { Text = "目标 X/Y：", AutoSize = true, Padding = new Padding(0, S(6), 0, 0) }, x, y,
                B("模拟鼠标目标", () => SimulateTarget(new Point((int)x.Value, (int)y.Value)), 100),
                B("目标 = 桌宠中心", () =>
                {
                    controller.EnsureShown();
                    var c = controller.Pet.ContentBounds;
                    x.Value = c.Left + c.Width / 2; y.Value = c.Top + c.Height / 2;
                    SimulateTarget(new Point((int)x.Value, (int)y.Value));
                }, 120)),
            Group("流程与消息", B("▶ 一键完整流程（含操控电脑）", RunWorkflow, 210), B("▶ 普通编码流程", RunCoding, 140),
                B("▶ 多会话同时工作", () => { Log("▶ 多会话：A 修改前端、B 运行测试（失败）、C 操控电脑"); return mock.RunMultiSession(); }, 150),
                B("停止流程", mock.StopWorkflow), busy,
                B("打开输入面板", () => { controller.EnsureShown(); controller.OpenInput(); }, 100)));
    }

    private TabPage SystemTab()
    {
        var exclude = new CheckBox { Text = "从截图中排除桌宠、气泡和氛围条（正式控制模式）", AutoSize = true, Checked = settings.ExcludeFromCapture };
        exclude.CheckedChanged += (_, _) => { settings.ExcludeFromCapture = exclude.Checked; controller.ApplySettings(); controller.Save(); Log("截图排除：" + exclude.Checked); };
        refreshers.Add(() => exclude.Checked = settings.ExcludeFromCapture);
        var theme = new ComboBox { DropDownStyle = ComboBoxStyle.DropDownList, Width = S(120) };
        theme.Items.AddRange(["跟随系统", "浅色", "深色"]);
        theme.SelectedIndex = (int)settings.Theme;
        theme.SelectedIndexChanged += (_, _) => { settings.Theme = (CompanionTheme)theme.SelectedIndex; controller.ApplySettings(); controller.Save(); };
        refreshers.Add(() => theme.SelectedIndex = (int)settings.Theme);
        var avoid = new CheckBox { Text = "自动避让鼠标目标", AutoSize = true, Checked = settings.AutoAvoid };
        avoid.CheckedChanged += (_, _) => { settings.AutoAvoid = avoid.Checked; controller.Save(); };
        refreshers.Add(() => avoid.Checked = settings.AutoAvoid);
        return Page("系统",
            Group("截图排除", exclude, B("验证截图排除（CopyFromScreen）", async () => await RunCaptureCheck(), 230)),
            Group("外观与行为", new Label { Text = "气泡主题：", AutoSize = true, Padding = new Padding(0, S(6), 0, 0) }, theme, avoid),
            Group("检查", B("导出动画帧检查图", ExportFrameSheets, 140), B("打开检查输出目录", () => { Directory.CreateDirectory(outputDirectory); Process.Start("explorer.exe", outputDirectory); }, 140)),
            Group("重置", B("恢复默认设置", () =>
            {
                settings.Reset();
                controller.ApplySettings();
                controller.Save();
                foreach (var r in refreshers) r();
                Log("已恢复默认设置");
            }, 110), B("关闭所有悬浮窗口和动画", () => { mock.StopWorkflow(); controller.CloseAll(); }, 180)));
    }

    // ------------------------------------------------------------------ actions

    private void ReloadPets(string? select)
    {
        loading = true;
        petBox.Items.Clear();
        foreach (var pet in pets.List()) petBox.Items.Add(pet);
        loading = false;
        var target = petBox.Items.Cast<PetDefinition>().FirstOrDefault(p => p.Id == select) ?? petBox.Items.Cast<PetDefinition>().FirstOrDefault();
        if (target == null) { Log("还没有桌宠：点击「导入 Codex 桌宠…」选择含 pet.json 的文件夹"); return; }
        petBox.SelectedItem = target; // loads it
        if (controller.Sprite?.Definition.Id != target.Id && controller.SelectPet(target.Id) is { } error) Log("⚠ " + error);
    }

    private void ReloadDisplays()
    {
        loading = true;
        displayBox.Items.Clear();
        foreach (var d in controller.Displays.Displays) displayBox.Items.Add(d);
        displayBox.SelectedItem = controller.ControlledDisplay;
        loading = false;
    }

    private void ImportPet()
    {
        using var dialog = new FolderBrowserDialog { Description = "选择含有 pet.json 和精灵图的 Codex 桌宠文件夹", UseDescriptionForTitle = true };
        if (dialog.ShowDialog(this) != DialogResult.OK) return;
        var name = Prompt("在 Cage 中显示的名称（可留空，使用 pet.json 的 displayName）", "导入桌宠");
        if (name == null) return;
        try
        {
            var gifs = Directory.EnumerateFiles(dialog.SelectedPath, "*.gif").Any() ? dialog.SelectedPath : null;
            var pet = pets.Import(dialog.SelectedPath, name, gifs);
            Log($"已导入桌宠「{pet.DisplayName}」到 {pet.Directory}");
            ReloadPets(pet.Id);
        }
        catch (Exception error) when (error is IOException or InvalidDataException or UnauthorizedAccessException)
        {
            MessageBox.Show(this, error.Message, "无法导入桌宠", MessageBoxButtons.OK, MessageBoxIcon.Warning);
        }
    }

    private string? Prompt(string message, string title)
    {
        using var form = new Form { Text = title, FormBorderStyle = FormBorderStyle.FixedDialog, MinimizeBox = false, MaximizeBox = false,
            StartPosition = FormStartPosition.CenterParent, ClientSize = new Size(380, 120), Font = Font, AutoScaleMode = AutoScaleMode.None };
        var label = new Label { Text = message, AutoSize = false };
        label.SetBounds(12, 10, 356, 36);
        var box = new TextBox { Bounds = new Rectangle(12, 48, 356, 24) };
        var ok = new Button { Text = "确定", DialogResult = DialogResult.OK, Bounds = new Rectangle(212, 82, 75, 28) };
        var cancel = new Button { Text = "取消", DialogResult = DialogResult.Cancel, Bounds = new Rectangle(293, 82, 75, 28) };
        form.Controls.AddRange([label, box, ok, cancel]);
        form.AcceptButton = ok; form.CancelButton = cancel;
        form.Scale(new SizeF(DeviceDpi / 96f, DeviceDpi / 96f));
        return form.ShowDialog(this) == DialogResult.OK ? box.Text.Trim() : null;
    }

    private void RemovePet()
    {
        if (petBox.SelectedItem is not PetDefinition pet) return;
        var what = pet.Origin == PetOrigin.Imported ? $"删除已导入到 Cage 的副本 {pet.Directory}" : "从列表移除（原文件夹不会被修改）";
        if (MessageBox.Show(this, $"移除「{pet.DisplayName}」？\n{what}", "移除桌宠", MessageBoxButtons.OKCancel) != DialogResult.OK) return;
        if (controller.Sprite?.Definition.Id == pet.Id) controller.CloseAll();
        pets.Remove(pet.Id);
        Log("已移除桌宠 " + pet.Id);
        ReloadPets(null);
    }

    private Point ScreenCenter()
    {
        var area = controller.ControlledDisplay.WorkArea;
        return new Point(area.Left + area.Width / 2, area.Top + area.Height / 2);
    }

    private void SimulateTool(string name)
    {
        var kind = ToolCatalog.Lookup(name).Kind;
        var c = ScreenCenter();
        Point? target = kind == ToolKind.Pointer ? new Point(c.X - 150, c.Y - 80) : null;
        _ = mock.Tool(name, kind == ToolKind.Wait ? 1500 : 650, target);
    }

    private void SimulateTarget(Point target)
    {
        if (!controller.Pet.Visible) controller.EnsureShown();
        Log($"模拟鼠标目标 {target.X},{target.Y}（不会移动真实鼠标）");
        if (!controller.Machine.Visible) { controller.Avoid(target); return; }
        _ = mock.Tool("move_pointer", 500, target);
    }

    private Task RunWorkflow()
    {
        if (controller.Sprite == null) { Log("请先导入桌宠"); return Task.CompletedTask; }
        Log("▶ 开始完整流程：读文件 → 授权 → 编译 → 操控电脑 → 继续写代码 → 完成（全部为模拟事件，不会操作其他软件）");
        return mock.RunFullWorkflow(ScreenCenter, () =>
        {
            if (!controller.Pet.Visible) return null;
            var c = controller.Pet.ContentBounds;
            return new Point(c.Left + c.Width / 2, c.Top + c.Height / 2);
        });
    }

    private Task RunCoding()
    {
        Log("▶ 普通编码流程：读取、搜索、修改、编译、测试、查资料（不应出现氛围条）");
        return mock.RunCodingWorkflow();
    }

    /// <summary>Starts a turn in the main session if idle, runs a step, and ends the turn if it started it.</summary>
    private async Task StartThen(Func<MockEventSource.Session, Task> step)
    {
        var s = mock.Main;
        var started = !s.Busy;
        if (started) { s.Prompt(); await Task.Delay(500); }
        await step(s);
        if (started) { await Task.Delay(400); s.Finish(); }
    }

    // ------------------------------------------------------------------ checks

    private void UpdateStats()
    {
        var process = Process.GetCurrentProcess();
        var cpu = process.TotalProcessorTime;
        var now = wall.Elapsed.TotalSeconds;
        var percent = lastWall > 0 ? (cpu - lastCpu).TotalSeconds / (now - lastWall) / Environment.ProcessorCount * 100 : 0;
        lastCpu = cpu; lastWall = now;
        var (gdi, user) = CompanionDiagnostics.GuiResources();
        stats.Text = $"CPU {percent,5:0.00}%  工作集 {process.WorkingSet64 / 1048576.0:0.0} MB  专用 {process.PrivateMemorySize64 / 1048576.0:0.0} MB  托管 {GC.GetTotalMemory(false) / 1048576.0:0.0} MB\n" +
                     $"GDI {gdi}  USER {user}  句柄 {process.HandleCount}  阶段 {controller.Machine.Phase}  动画 {controller.Pet.Animator?.Current}#{controller.Pet.Animator?.Frame}  氛围帧 {controller.Ambient.FramesDrawn} ({controller.Ambient.LastFrameMs:0.0}ms)";
    }

    private object ResourceSnapshot()
    {
        GC.Collect();
        GC.WaitForPendingFinalizers();
        var process = Process.GetCurrentProcess();
        var (gdi, user) = CompanionDiagnostics.GuiResources();
        return new { workingSetMb = Math.Round(process.WorkingSet64 / 1048576.0, 1), privateMb = Math.Round(process.PrivateMemorySize64 / 1048576.0, 1),
            managedMb = Math.Round(GC.GetTotalMemory(true) / 1048576.0, 1), gdi, user, handles = process.HandleCount };
    }

    private static Bitmap CaptureScreen(Rectangle area)
    {
        // The same call the desktop-control plugin uses for screenshots.
        var bitmap = new Bitmap(area.Width, area.Height, System.Drawing.Imaging.PixelFormat.Format32bppArgb);
        using var g = Graphics.FromImage(bitmap);
        g.CopyFromScreen(area.Location, Point.Empty, area.Size);
        return bitmap;
    }

    /// <summary>Share of pixels differing noticeably between two captures of the same area.</summary>
    private static double Difference(Bitmap a, Bitmap b)
    {
        var changed = 0;
        for (var y = 0; y < a.Height; y++)
            for (var x = 0; x < a.Width; x++)
            {
                var p = a.GetPixel(x, y); var q = b.GetPixel(x, y);
                if (Math.Abs(p.R - q.R) + Math.Abs(p.G - q.G) + Math.Abs(p.B - q.B) > 24) changed++;
            }
        return changed / (double)(a.Width * a.Height);
    }

    /// <summary>
    /// Of the pixels our overlays changed (visible vs. baseline), the share that
    /// still look like the overlay with exclusion on. Robust to a moving wallpaper.
    /// </summary>
    private static double OverlayResidue(Bitmap baseline, Bitmap visible, Bitmap excluded)
    {
        static int D(Color a, Color b) => Math.Abs(a.R - b.R) + Math.Abs(a.G - b.G) + Math.Abs(a.B - b.B);
        int overlay = 0, left = 0;
        for (var y = 0; y < baseline.Height; y++)
            for (var x = 0; x < baseline.Width; x++)
            {
                var b = baseline.GetPixel(x, y); var v = visible.GetPixel(x, y); var e = excluded.GetPixel(x, y);
                if (D(v, b) <= 24) continue;
                overlay++;
                if (D(e, v) <= 12 && D(e, b) > 24) left++;
            }
        return overlay == 0 ? 0 : left / (double)overlay;
    }

    private async Task<object> RunCaptureCheck()
    {
        Directory.CreateDirectory(outputDirectory);
        var original = settings.ExcludeFromCapture;
        controller.CloseAll();
        controller.EnsureShown();
        controller.PreviewAnimation(PetAnimations.Idle);
        await Task.Delay(800);
        var pet = controller.Pet.Bounds;
        var display = controller.ControlledDisplay;
        var edge = new Rectangle(display.Bounds.Left + display.Bounds.Width / 2 - 200, display.Bounds.Top, 400, 40);

        // Baseline: nothing of ours on screen.
        controller.Pet.HideNow();
        controller.Ambient.HideNow();
        await Task.Delay(400);
        using var petBase = CaptureScreen(pet);
        using var edgeBase = CaptureScreen(edge);

        Bitmap? petVisible = null, edgeVisible = null;
        async Task<(double Pet, double Edge, uint Affinity)> Shot(bool exclude, string name)
        {
            settings.ExcludeFromCapture = exclude;
            controller.ApplySettings();
            controller.EnsureShown();
            controller.Pet.MoveTo(pet.Location, animate: false);
            controller.PreviewAmbient(AmbientMode.Pointer);
            await Task.Delay(900);
            var p = CaptureScreen(pet);
            var e = CaptureScreen(edge);
            p.Save(Path.Combine(outputDirectory, $"capture-pet-{name}.png"));
            e.Save(Path.Combine(outputDirectory, $"capture-edge-{name}.png"));
            if (!exclude) { petVisible = p; edgeVisible = e; return (Difference(p, petBase), Difference(e, edgeBase), controller.Pet.DisplayAffinity); }
            using (p) using (e)
                return (OverlayResidue(petBase, petVisible!, p), OverlayResidue(edgeBase, edgeVisible!, e), controller.Pet.DisplayAffinity);
        }
        var visible = await Shot(false, "visible");
        var excluded = await Shot(true, "excluded");
        petBase.Save(Path.Combine(outputDirectory, "capture-pet-baseline.png"));
        edgeBase.Save(Path.Combine(outputDirectory, "capture-edge-baseline.png"));
        settings.ExcludeFromCapture = original;
        controller.ApplySettings();
        controller.PreviewAmbient(AmbientMode.Off);
        petVisible?.Dispose(); edgeVisible?.Dispose();
        // Residue: of the pixels the overlays drew, how many still show with exclusion on.
        // An animated wallpaper changes some pixels between shots, so a few percent
        // remain even when nothing of ours is captured; the saved PNGs show which.
        var works = visible.Pet > 0.05 && visible.Edge > 0.02 && excluded.Pet < 0.10 && excluded.Edge < 0.10;
        Log($"截图排除验证（CopyFromScreen）：未排除时桌宠区域变化 {visible.Pet:P1}、边缘 {visible.Edge:P1}；排除后仍可见的桌宠像素 {excluded.Pet:P1}、氛围条像素 {excluded.Edge:P1}；affinity=0x{excluded.Affinity:X} → {(works ? "生效" : "未生效")}");
        return new { method = "Graphics.CopyFromScreen", visiblePetDiff = visible.Pet, visibleEdgeDiff = visible.Edge, excludedPetResidue = excluded.Pet, excludedEdgeResidue = excluded.Edge,
            affinity = $"0x{excluded.Affinity:X}", works };
    }

    private void ExportFrameSheets()
    {
        if (controller.Sprite is not { } sprite) return;
        Directory.CreateDirectory(outputDirectory);
        var size = controller.Pet.Size.Width > 0 ? controller.Pet.Size : new Size(96, 104);
        foreach (var (name, background) in new[] { ("checker", Color.Empty), ("white", Color.White), ("dark", Color.FromArgb(24, 26, 30)) })
        {
            foreach (var (label, cell) in new[] { ("native", new Size(sprite.CellWidth, sprite.CellHeight)), ("display", size) })
            {
                var columns = CodexLayout.Columns;
                using var sheet = new Bitmap(cell.Width * columns, cell.Height * CodexLayout.Rows);
                sheet.SetResolution(96, 96);
                using var g = Graphics.FromImage(sheet);
                for (var row = 0; row < CodexLayout.Rows; row++)
                    for (var column = 0; column < columns; column++)
                    {
                        var r = new Rectangle(column * cell.Width, row * cell.Height, cell.Width, cell.Height);
                        if (background == Color.Empty)
                            for (var cy = 0; cy < cell.Height; cy += 8) for (var cx = 0; cx < cell.Width; cx += 8)
                                g.FillRectangle(((cx + cy) / 8 % 2 == 0) ? Brushes.White : Brushes.Gainsboro, r.X + cx, r.Y + cy, 8, 8);
                        else using (var brush = new SolidBrush(background)) g.FillRectangle(brush, r);
                    }
                foreach (var animation in sprite.Animations.Values)
                    for (var i = 0; i < animation.FrameCount; i++)
                    {
                        var frame = label == "native" ? sprite.Frame(animation.Name, i) : sprite.ScaledFrame(animation.Name, i, size);
                        g.DrawImage(frame, new Rectangle(i * cell.Width, animation.Row * cell.Height, cell.Width, cell.Height));
                    }
                sheet.Save(Path.Combine(outputDirectory, $"frames-{label}-{name}.png"));
            }
        }
        Log("动画帧检查图已导出到 " + outputDirectory);
    }

    private async Task SelfTest()
    {
        var report = new Dictionary<string, object?>();
        report["before"] = ResourceSnapshot();
        if (controller.Sprite is { } sprite)
        {
            report["pet"] = new { sprite.Definition.Id, sprite.Definition.DisplayName, sprite.CellWidth, sprite.CellHeight,
                animations = sprite.Animations.Values.OrderBy(a => a.Row).Select(a => new { a.Name, a.Row, a.FrameCount, a.FrameDurationMs }), sprite.Warnings };
        }
        ExportFrameSheets();
        report["capture"] = await RunCaptureCheck();
        controller.CloseAll();
        controller.EnsureShown();
        foreach (var (name, _) in CodexLayout.Specs)
        {
            controller.PreviewAnimation(name);
            await Task.Delay(1800);
        }
        report["afterAnimations"] = ResourceSnapshot();
        controller.HidePet();
        await Task.Delay(1200);
        await RunWorkflow();
        await Task.Delay(5000);
        report["afterWorkflow"] = ResourceSnapshot();
        controller.CloseAll();
        await Task.Delay(500);
        report["afterClose"] = ResourceSnapshot();
        Directory.CreateDirectory(outputDirectory);
        File.WriteAllText(Path.Combine(outputDirectory, "self-test.json"), JsonSerializer.Serialize(report, new JsonSerializerOptions { WriteIndented = true }));
        Log("自检完成：" + Path.Combine(outputDirectory, "self-test.json"));
    }

    protected override void OnFormClosed(FormClosedEventArgs e)
    {
        mock.StopWorkflow();
        statsTimer.Stop();
        controller.Save();
        controller.Dispose();
        mock.Dispose();
        base.OnFormClosed(e);
    }
}
