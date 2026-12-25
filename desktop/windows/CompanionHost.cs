using System.Text.Json;
using Cage.Companion;
using Cage.Companion.Pets;

namespace Cage.Windows;

/// <summary>
/// The desktop pet in the Windows app. The pet's switch ("显示桌宠", in the
/// tray menu, the appearance settings and the pet's own menu) is the only
/// thing that shows or hides it; Claude's work never does. The screen-edge
/// glow has its own switch and follows real desktop control whether or not
/// the pet shows. Events and requests go through the workbench page (see
/// ui/src/companion-bridge.mjs), which holds the session credentials; a pet
/// without the window uses a bridge process instead (TerminalCompanion).
/// </summary>
internal sealed class CompanionHost : IDisposable
{
    private readonly Form owner;
    private readonly Action<string> sendCommand;
    private readonly Action bringForward;
    private CompanionSettings? settings;
    private CodexPetProvider? pets;
    private CompanionController? controller;
    private ShellBridge? bridge;

    /// <param name="sendCommand">Hands a request (JSON) to the workbench page, or to the bridge in its place.</param>
    /// <param name="bringForward">Shows Cage's window.</param>
    public CompanionHost(Form owner, Action<string> sendCommand, Action bringForward)
    {
        this.owner = owner;
        this.sendCommand = sendCommand;
        this.bringForward = bringForward;
    }

    /// <summary>The switch changed, from any of its three places.</summary>
    public event Action<bool>? EnabledChanged;

    private static string Root => Path.Combine(Backend.Root, "companion");
    private CompanionSettings Settings => settings ??= CompanionSettings.Load(Path.Combine(Root, "settings.json"));
    private CodexPetProvider Pets => pets ??= new CodexPetProvider(Path.Combine(Root, "pets"));

    public bool Enabled => Settings.Enabled;

    /// <summary>Starts following Cage's sessions; shows the pet when the switch was left on.</summary>
    public void Start()
    {
        try
        {
            var c = Controller();
            if (Settings.Enabled && Load(c) is { } problem)
            {
                // A pet that can no longer be loaded leaves the switch off, not an empty window.
                Settings.Enabled = false;
                Save();
                _ = Backend.Report("companion start: " + problem);
            }
            c.ApplyResident();
        }
        catch (Exception error) when (error is IOException or InvalidDataException or UnauthorizedAccessException)
        {
            _ = Backend.Report("companion start: " + error.Message);
        }
    }

    private CompanionController Controller()
    {
        if (controller != null) return controller;
        bridge = new ShellBridge(sendCommand);
        bridge.OpenRequested += _ => bringForward();
        controller = new CompanionController(Settings, Pets);
        controller.Attach(bridge, bridge);
        controller.HideRequested += () => EnabledChanged?.Invoke(false);
        controller.Measured += WriteTiming;
        return controller;
    }

    private const int TimingLimit = 256 << 10;

    /// <summary>Keeps how long recent notes took: ids and milliseconds, no text. The older half goes when the file is full.</summary>
    private static void WriteTiming(string line)
    {
        var path = Path.Combine(Root, "timing.jsonl");
        try
        {
            if (File.Exists(path) && new FileInfo(path).Length > TimingLimit)
            {
                var lines = File.ReadAllLines(path);
                File.WriteAllLines(path, lines[(lines.Length / 2)..]);
            }
            File.AppendAllText(path, line + "\n");
        }
        catch (Exception error) when (error is IOException or UnauthorizedAccessException) { }
    }

    /// <summary>Loads the chosen pet (or the first one). Returns a problem, or null.</summary>
    private string? Load(CompanionController c)
    {
        var available = Pets.List();
        if (available.Count == 0) return InterfaceLanguage.Text("还没有桌宠，请先导入 Codex 格式的桌宠文件夹");
        var id = available.Any(p => p.Id == Settings.PetId) ? Settings.PetId! : available[0].Id;
        return c.Sprite?.Definition.Id == id ? null : c.SelectPet(id);
    }

    /// <summary>
    /// Turns the pet on or off. The first time on: a pet already imported is
    /// used; otherwise the Codex pets on this computer are offered with a
    /// preview, or a folder is asked for. Cancelling leaves it off.
    /// </summary>
    public string? SetEnabled(bool enabled)
    {
        var c = Controller();
        if (enabled)
        {
            if (Pets.List().Count == 0 && ChoosePet() is { } problem)
            {
                EnabledChanged?.Invoke(false);
                return problem == Cancelled ? null : problem;
            }
            if (Load(c) is { } loadProblem) { EnabledChanged?.Invoke(false); return loadProblem; }
        }
        Settings.Enabled = enabled;
        Save();
        c.ApplyResident();
        EnabledChanged?.Invoke(enabled);
        return null;
    }

    private const string Cancelled = "\u0000cancelled";

    /// <summary>Offers this computer's Codex pets, or asks for a folder. Returns a problem, Cancelled, or null.</summary>
    private string? ChoosePet()
    {
        var found = CodexPetsOnThisComputer();
        string? folder;
        if (found.Count == 0) folder = AskFolder();
        else
        {
            using var chooser = new PetChooser(found);
            var answer = chooser.ShowDialog(owner);
            folder = answer == DialogResult.Retry ? AskFolder() : answer == DialogResult.OK ? chooser.Chosen?.Directory : null;
        }
        if (folder == null) return Cancelled;
        return Import(folder);
    }

    private string? Import(string folder)
    {
        try
        {
            var gifs = Directory.EnumerateFiles(folder, "*.gif").Any() ? folder : null;
            var pet = Pets.Import(folder, null, gifs);
            Settings.PetId = pet.Id;
            Save();
            return null;
        }
        catch (Exception error) when (error is IOException or InvalidDataException or UnauthorizedAccessException)
        {
            return error.Message;
        }
    }

    private string? AskFolder()
    {
        using var dialog = new FolderBrowserDialog
        {
            Description = InterfaceLanguage.Text("选择含有 pet.json 和精灵图的 Codex 桌宠文件夹（例如 ~/.codex/pets 下的某个桌宠）"),
            UseDescriptionForTitle = true,
        };
        var codexPets = CodexPetsRoot();
        if (Directory.Exists(codexPets)) dialog.InitialDirectory = codexPets;
        return dialog.ShowDialog(owner) == DialogResult.OK ? dialog.SelectedPath : null;
    }

    private static string CodexPetsRoot() =>
        Path.Combine(Environment.GetEnvironmentVariable("CODEX_HOME") is { Length: > 0 } home ? home
            : Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.UserProfile), ".codex"), "pets");

    /// <summary>Valid Codex pets in Codex's own folder, read in place (nothing is written there).</summary>
    private static List<PetDefinition> CodexPetsOnThisComputer()
    {
        var list = new List<PetDefinition>();
        var root = CodexPetsRoot();
        if (!Directory.Exists(root)) return list;
        foreach (var dir in Directory.EnumerateDirectories(root).Take(50))
        {
            try { list.Add(PetDefinition.Load(dir, PetOrigin.External)); }
            catch (Exception error) when (error is IOException or InvalidDataException or UnauthorizedAccessException) { }
        }
        return list;
    }

    /// <summary>The "companion" native message from the workbench page.</summary>
    public object? Handle(JsonElement request)
    {
        var operation = request.Text("operation");
        switch (operation)
        {
            case "ready" or "closed" or "connection" or "viewed" or "event" or "reply":
                Controller();
                bridge!.Receive(operation, request);
                return true;
            case "status": break;
            case "set": Set(request); break;
            case "import":
            {
                Controller();
                var folder = AskFolder();
                if (folder != null && Import(folder) is { } problem) throw new InvalidDataException(problem);
                if (folder != null && Settings.Enabled && Load(controller!) is { } loadProblem) throw new InvalidDataException(loadProblem);
                controller!.ApplyResident();
                break;
            }
            case "remove":
            {
                var id = request.Text("petId");
                var definition = Pets.Find(id);
                if (definition == null || definition.Origin != PetOrigin.Imported) throw new InvalidDataException("找不到这个桌宠");
                var c = Controller();
                var wasCurrent = c.Sprite?.Definition.Id == id;
                Pets.Remove(id);
                if (Settings.PetId == id) Settings.PetId = null;
                if (wasCurrent && Settings.Enabled && Load(c) is not null)
                {
                    Settings.Enabled = false;
                    c.CloseAll();
                    EnabledChanged?.Invoke(false);
                }
                Save();
                c.ApplyResident();
                break;
            }
            case "preview":
            {
                var c = Controller();
                var animation = request.Text("animation");
                if (c.Sprite == null && Load(c) is { } problem) throw new InvalidDataException(problem);
                if (CodexLayout.Index(animation) < 0) throw new InvalidDataException("未知动画");
                c.PreviewAnimation(animation);
                break;
            }
            case "previewAmbient":
                Controller().PreviewAmbient(request.Text("mode") switch
                {
                    "off" => AmbientMode.Off,
                    "think" => AmbientMode.Think,
                    "typing" => AmbientMode.Typing,
                    "approval" => AmbientMode.Approval,
                    _ => AmbientMode.Pointer,
                }, 4000);
                break;
            case "previewPointer":
                Controller().PreviewPointer();
                break;
            case "resetVisuals":
            {
                var c = Controller();
                Settings.ResetVisuals();
                Save();
                c.ApplySettings();
                break;
            }
            case "resetPosition":
                Controller().ResetPosition();
                break;
            case "reload":
                // An imported environment brought its own pet and settings.
                Dispose();
                settings = null;
                pets = null;
                Start();
                EnabledChanged?.Invoke(Settings.Enabled);
                break;
            default: throw new InvalidDataException("未知桌宠操作");
        }
        return Status();
    }

    private void Set(JsonElement request)
    {
        var c = Controller();
        var s = Settings;
        bool? Flag(string name) => request.TryGetProperty(name, out var v) && v.ValueKind is JsonValueKind.True or JsonValueKind.False ? v.GetBoolean() : null;
        double? Number(string name) => request.TryGetProperty(name, out var v) && v.ValueKind == JsonValueKind.Number ? v.GetDouble() : null;
        if (request.TryGetProperty("petId", out var pet) && pet.ValueKind == JsonValueKind.String)
        {
            var id = pet.GetString()!;
            if (Pets.Find(id) == null) throw new InvalidDataException("找不到这个桌宠");
            s.PetId = id;
            if (c.SelectPet(id) is { } error) throw new InvalidDataException(error);
        }
        if (Number("width") is { } width) s.PetWidth = (int)width;
        if (Number("opacity") is { } opacity) s.PetOpacity = opacity;
        if (Number("speed") is { } speed) s.AnimationSpeed = speed;
        if (Flag("follow") is { } follow) s.FollowWork = follow;
        if (Flag("bubble") is { } bubble) s.ShowBubble = bubble;
        if (Flag("notifyCompletion") is { } completion) s.NotifyCompletion = completion;
        if (Flag("notifyApproval") is { } approval) s.NotifyApproval = approval;
        if (Flag("allowMessages") is { } messages) s.AllowMessages = messages;
        if (Flag("avoid") is { } avoid) s.AutoAvoid = avoid;
        if (Flag("rememberPosition") is { } remember) s.RememberPosition = remember;
        if (Flag("stopWhenHidden") is { } stop) s.StopWhenHidden = stop;
        if (Flag("allowSwitch") is { } allowSwitch) s.AllowSessionSwitch = allowSwitch;
        if (Flag("warnUnbound") is { } warn) s.WarnUnbound = warn;
        if (request.TryGetProperty("binding", out var binding) && binding.ValueKind == JsonValueKind.String)
        {
            s.Binding = binding.GetString() switch { "viewing" => BindingMode.Viewing, "pinned" => BindingMode.Pinned, _ => BindingMode.Auto };
            if (request.TryGetProperty("pinned", out var pinned)) s.PinnedTerminal = pinned.ValueKind == JsonValueKind.String ? pinned.GetString() : null;
        }
        if (Flag("ambient") is { } ambient) s.AmbientEnabled = ambient;
        if (request.TryGetProperty("ambientStrength", out var strength) && strength.ValueKind == JsonValueKind.String
            && Enum.TryParse<AmbientStrength>(strength.GetString(), true, out var level) && Enum.IsDefined(level)) s.SetStrength(level);
        if (Number("ambientLine") is { } line) s.AmbientLineWidth = line;
        if (request.TryGetProperty("ambientDisplays", out var scope) && scope.ValueKind == JsonValueKind.String
            && Enum.TryParse<AmbientDisplayMode>(scope.GetString(), true, out var where) && Enum.IsDefined(where)) s.AmbientDisplays = where;
        if (Flag("pointer") is { } pointer) s.PointerEnabled = pointer;
        if (Flag("pointerLabel") is { } label) s.PointerLabel = label;
        if (Flag("pointerTrail") is { } trail) s.PointerTrail = trail;
        if (Flag("pointerRipple") is { } ripple) s.PointerRipple = ripple;
        if (Flag("pointerDrag") is { } drag) s.PointerDrag = drag;
        if (Flag("pointerScroll") is { } scroll) s.PointerScroll = scroll;
        if (Number("pointerSize") is { } size) s.PointerSize = size;
        if (Number("pointerOpacity") is { } clear) s.PointerOpacity = clear;
        if (request.TryGetProperty("pointerColor", out var colour) && colour.ValueKind == JsonValueKind.String
            && Enum.TryParse<PointerColor>(colour.GetString(), true, out var chosen) && Enum.IsDefined(chosen)) s.PointerColor = chosen;
        if (request.TryGetProperty("ambientTheme", out var theme) && theme.ValueKind == JsonValueKind.String)
            s.AmbientTheme = Enum.TryParse<AmbientTheme>(theme.GetString(), true, out var t) ? t : AmbientTheme.State;
        if (Number("ambientBrightness") is { } brightness) s.AmbientBrightness = brightness;
        if (Number("ambientWidth") is { } glow) s.AmbientWidth = glow;
        if (Number("flowSeconds") is { } flow) s.FlowPeriodSeconds = flow;
        if (Number("breatheSeconds") is { } breathe) s.BreathePeriodSeconds = breathe;
        if (Flag("ambientOnlyControlled") is { } only) s.AmbientDisplays = only ? AmbientDisplayMode.Controlled : AmbientDisplayMode.All;
        Save();
        c.ApplySettings();
        // A changed glow shows itself for a moment, so that the choice can be seen.
        if (s.AmbientEnabled && request.EnumerateObject().Any(p => p.Name.StartsWith("ambient", StringComparison.Ordinal) || p.Name is "flowSeconds" or "breatheSeconds")
            && !c.Machine.Visible) c.PreviewAmbient(AmbientMode.Pointer, 3000);
        // The switch last: turning on may ask for a pet.
        if (Flag("enabled") is { } enabled && enabled != s.Enabled && SetEnabled(enabled) is { } problem) throw new InvalidDataException(problem);
    }

    private void Save()
    {
        try { Settings.Save(); }
        catch (Exception error) when (error is IOException or UnauthorizedAccessException) { _ = Backend.Report("companion settings: " + error.Message); }
    }

    private object Status()
    {
        var s = Settings;
        var list = Pets.List();
        var sessions = controller?.Sessions.Sessions.Where(x => x.Kind != WorkKind.Closed)
            .Select(x => new { id = x.Info.TerminalId, label = x.Info.Label, busy = x.Busy }).ToList();
        return new
        {
            enabled = s.Enabled,
            petId = list.Any(p => p.Id == s.PetId) ? s.PetId : list.FirstOrDefault()?.Id,
            pets = list.Select(p => new { id = p.Id, name = p.DisplayName, description = p.Description }),
            width = s.PetWidth,
            opacity = s.PetOpacity,
            speed = s.AnimationSpeed,
            follow = s.FollowWork,
            bubble = s.ShowBubble,
            notifyCompletion = s.NotifyCompletion,
            notifyApproval = s.NotifyApproval,
            allowMessages = s.AllowMessages,
            avoid = s.AutoAvoid,
            rememberPosition = s.RememberPosition,
            stopWhenHidden = s.StopWhenHidden,
            binding = s.Binding switch { BindingMode.Viewing => "viewing", BindingMode.Pinned => "pinned", _ => "auto" },
            pinned = s.PinnedTerminal,
            allowSwitch = s.AllowSessionSwitch,
            warnUnbound = s.WarnUnbound,
            sessions = sessions ?? [],
            bound = controller?.BoundSession?.Info.Label,
            ambient = s.AmbientEnabled,
            ambientTheme = s.AmbientTheme.ToString().ToLowerInvariant(),
            ambientBrightness = s.AmbientBrightness,
            ambientWidth = s.AmbientWidth,
            flowSeconds = s.FlowPeriodSeconds,
            breatheSeconds = s.BreathePeriodSeconds,
            ambientOnlyControlled = s.AmbientDisplays == AmbientDisplayMode.Controlled,
            ambientStrength = s.AmbientStrength.ToString().ToLowerInvariant(),
            ambientLine = s.AmbientLineWidth,
            ambientDisplays = s.AmbientDisplays.ToString().ToLowerInvariant(),
            pointer = s.PointerEnabled,
            pointerLabel = s.PointerLabel,
            pointerTrail = s.PointerTrail,
            pointerRipple = s.PointerRipple,
            pointerDrag = s.PointerDrag,
            pointerScroll = s.PointerScroll,
            pointerSize = s.PointerSize,
            pointerOpacity = s.PointerOpacity,
            pointerColor = s.PointerColor.ToString().ToLowerInvariant(),
        };
    }

    public void Dispose()
    {
        controller?.Dispose();
        controller = null;
        bridge?.Dispose();
        bridge = null;
    }

    /// <summary>Offers the Codex pets found on this computer, with a moving preview.</summary>
    private sealed class PetChooser : Form
    {
        private readonly ListBox list = new() { IntegralHeight = false };
        private readonly PictureBox picture = new() { SizeMode = PictureBoxSizeMode.Zoom, BackColor = Color.Transparent };
        private readonly System.Windows.Forms.Timer timer = new() { Interval = 220 };
        private PetSprite? sprite;
        private int frame;

        public PetChooser(List<PetDefinition> pets)
        {
            Text = InterfaceLanguage.Text("选择桌宠");
            FormBorderStyle = FormBorderStyle.FixedDialog;
            MaximizeBox = MinimizeBox = false;
            ShowInTaskbar = false;
            StartPosition = FormStartPosition.CenterParent;
            AutoScaleMode = AutoScaleMode.Dpi;
            AutoScaleDimensions = new SizeF(96, 96);
            ClientSize = new Size(460, 260);
            list.SetBounds(12, 12, 220, 200);
            picture.SetBounds(244, 12, 204, 200);
            var use = new Button { Text = InterfaceLanguage.Text("使用"), DialogResult = DialogResult.OK, Bounds = new Rectangle(212, 222, 76, 28) };
            var other = new Button { Text = InterfaceLanguage.Text("其他文件夹…"), DialogResult = DialogResult.Retry, Bounds = new Rectangle(294, 222, 76, 28) };
            var cancel = new Button { Text = InterfaceLanguage.Text("取消"), DialogResult = DialogResult.Cancel, Bounds = new Rectangle(376, 222, 72, 28) };
            Controls.AddRange([list, picture, use, other, cancel]);
            AcceptButton = use;
            CancelButton = cancel;
            foreach (var pet in pets) list.Items.Add(pet);
            list.SelectedIndexChanged += (_, _) => ShowPreview();
            timer.Tick += (_, _) => NextFrame();
            if (list.Items.Count > 0) list.SelectedIndex = 0;
            timer.Start();
        }

        public PetDefinition? Chosen => list.SelectedItem as PetDefinition;

        private void ShowPreview()
        {
            sprite?.Dispose();
            sprite = null;
            picture.Image = null;
            if (Chosen == null) return;
            try { sprite = SpriteSheetLoader.Load(Chosen); frame = 0; NextFrame(); }
            catch (Exception error) when (error is IOException or InvalidDataException or UnauthorizedAccessException) { }
        }

        private void NextFrame()
        {
            if (sprite == null) return;
            var idle = sprite.Animation(PetAnimations.Idle);
            frame = (frame + 1) % idle.FrameCount;
            picture.Image = sprite.Frame(PetAnimations.Idle, frame);
        }

        protected override void Dispose(bool disposing)
        {
            if (disposing) { timer.Dispose(); picture.Image = null; sprite?.Dispose(); }
            base.Dispose(disposing);
        }
    }
}
