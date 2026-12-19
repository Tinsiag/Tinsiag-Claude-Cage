using System.Drawing.Imaging;
using System.Runtime.InteropServices;
using Cage.Companion;
using Cage.Companion.Pets;

namespace Cage.Companion.Tests;

internal static class Program
{
    private static int failures;
    private static int passed;

    [STAThread]
    private static int Main()
    {
        // Controller tests create real (hidden until shown) overlay windows on this thread.
        // Application.DoEvents would otherwise take the context away again.
        WindowsFormsSynchronizationContext.AutoInstall = false;
        SynchronizationContext.SetSynchronizationContext(new WindowsFormsSynchronizationContext());
        var tests = typeof(Program).GetMethods(System.Reflection.BindingFlags.NonPublic | System.Reflection.BindingFlags.Static)
            .Where(m => m.Name.StartsWith("Test", StringComparison.Ordinal)).OrderBy(m => m.MetadataToken);
        foreach (var test in tests)
        {
            try { test.Invoke(null, null); passed++; Console.WriteLine("PASS " + test.Name); }
            catch (System.Reflection.TargetInvocationException error) { failures++; Console.WriteLine("FAIL " + test.Name + ": " + error.InnerException?.Message); }
        }
        Console.WriteLine($"{passed} passed, {failures} failed");
        return failures == 0 ? 0 : 1;
    }

    private static void Assert(bool condition, string message) { if (!condition) throw new Exception(message); }
    private static void Equal<T>(T expected, T actual, string what) { if (!EqualityComparer<T>.Default.Equals(expected, actual)) throw new Exception($"{what}: expected {expected}, got {actual}"); }

    private static void Throws<T>(Action action, string what) where T : Exception
    {
        try { action(); }
        catch (T) { return; }
        throw new Exception(what + ": no " + typeof(T).Name);
    }

    // ------------------------------------------------------------ fixtures

    private static string TempDir()
    {
        var dir = Path.Combine(Path.GetTempPath(), "cage-companion-tests", Guid.NewGuid().ToString("N"));
        Directory.CreateDirectory(dir);
        return dir;
    }

    /// <summary>Writes a Codex-layout PNG where each row has the given number of visible cells.</summary>
    private static string WriteSheet(string dir, int cellWidth = 192, int cellHeight = 208, int[]? counts = null, string name = "spritesheet.png")
    {
        counts ??= CodexLayout.Specs.Select(s => s.Frames).ToArray();
        using var sheet = new Bitmap(cellWidth * CodexLayout.Columns, cellHeight * CodexLayout.Rows, PixelFormat.Format32bppArgb);
        using (var g = Graphics.FromImage(sheet))
        {
            g.Clear(Color.Transparent);
            for (var row = 0; row < CodexLayout.Rows; row++)
                for (var column = 0; column < counts[row]; column++)
                {
                    using var brush = new SolidBrush(Color.FromArgb(200, 40 + row * 20, 60 + column * 20, 120));
                    g.FillEllipse(brush, column * cellWidth + 20, row * cellHeight + 30, cellWidth - 40, cellHeight - 60);
                }
        }
        sheet.Save(Path.Combine(dir, name), ImageFormat.Png);
        return dir;
    }

    private static void WriteManifest(string dir, string id = "test-pet", string path = "spritesheet.png", string? extra = null) =>
        File.WriteAllText(Path.Combine(dir, "pet.json"), $$"""{ "id": "{{id}}", "displayName": "Test Pet", "description": "d", "spritesheetPath": "{{path}}" {{extra}} }""");

    // ------------------------------------------------------------ sprite sheets

    private static void TestSpriteSheetFrameCounts()
    {
        var dir = TempDir();
        WriteSheet(dir);
        WriteManifest(dir);
        using var sprite = SpriteSheetLoader.Load(PetDefinition.Load(dir, PetOrigin.External));
        Equal(192, sprite.CellWidth, "cell width");
        Equal(208, sprite.CellHeight, "cell height");
        foreach (var (name, frames) in CodexLayout.Specs) Equal(frames, sprite.Animation(name).FrameCount, name + " frames");
        Equal(0, sprite.Warnings.Count, "warnings");
        // Frames are their own bitmaps of one cell each.
        Equal(192, sprite.Frame(PetAnimations.Waving, 3).Width, "frame width");
    }

    private static void TestSpriteSheetUsesOnlyVisibleCells()
    {
        var dir = TempDir();
        var counts = CodexLayout.Specs.Select(s => s.Frames).ToArray();
        counts[CodexLayout.Index(PetAnimations.Review)] = 4; // fewer than the standard 6
        WriteSheet(dir, counts: counts);
        WriteManifest(dir);
        using var sprite = SpriteSheetLoader.Load(PetDefinition.Load(dir, PetOrigin.External));
        Equal(4, sprite.Animation(PetAnimations.Review).FrameCount, "review frames");
        Assert(sprite.Warnings.Any(w => w.Contains("review")), "warns about review");
    }

    private static void TestSpriteSheetRejectsOtherLayouts()
    {
        var dir = TempDir();
        using (var bitmap = new Bitmap(500, 500)) bitmap.Save(Path.Combine(dir, "spritesheet.png"), ImageFormat.Png);
        WriteManifest(dir);
        Throws<InvalidDataException>(() => SpriteSheetLoader.Load(PetDefinition.Load(dir, PetOrigin.External)), "500x500 sheet");
    }

    private static void TestSpriteSheetScalesKeepingAspect()
    {
        var dir = TempDir();
        WriteSheet(dir, 96, 104); // a compatible half-size sheet
        WriteManifest(dir);
        using var sprite = SpriteSheetLoader.Load(PetDefinition.Load(dir, PetOrigin.External));
        Equal(96, sprite.CellWidth, "half cell");
        Assert(Math.Abs(sprite.AspectRatio - 208.0 / 192) < 0.01, "aspect ratio");
        var scaled = sprite.ScaledFrame(PetAnimations.Idle, 0, new Size(96, 104));
        Equal(new Size(96, 104), scaled.Size, "scaled size");
        // Transparent corners stay fully transparent after resampling (no dark halo).
        Equal(0, scaled.GetPixel(0, 0).A, "corner alpha");
    }

    private static void TestRealPetWhenAvailable()
    {
        // Set CAGE_COMPANION_TEST_PET to a pet folder (such as the YueXinMiao final folder) to check it too.
        var dir = Environment.GetEnvironmentVariable("CAGE_COMPANION_TEST_PET");
        if (string.IsNullOrEmpty(dir)) { Console.WriteLine("  (CAGE_COMPANION_TEST_PET not set; skipped)"); return; }
        var definition = PetDefinition.Load(dir, PetOrigin.External);
        using var sprite = SpriteSheetLoader.Load(definition);
        Equal(192, sprite.CellWidth, "real cell width");
        Equal(208, sprite.CellHeight, "real cell height");
        foreach (var (name, frames) in CodexLayout.Specs) Equal(frames, sprite.Animation(name).FrameCount, "real " + name);
        Equal(0, sprite.Warnings.Count, "real warnings: " + string.Join("; ", sprite.Warnings));
        // Every used cell has visible pixels and fully transparent corners.
        foreach (var animation in sprite.Animations.Values)
            for (var i = 0; i < animation.FrameCount; i++)
            {
                var frame = sprite.Frame(animation.Name, i);
                Equal(0, frame.GetPixel(0, 0).A, $"{animation.Name}#{i} corner");
                Equal(0, frame.GetPixel(frame.Width - 1, frame.Height - 1).A, $"{animation.Name}#{i} far corner");
            }
        var gifs = Path.GetFullPath(Path.Combine(dir, "..", ".."));
        if (File.Exists(Path.Combine(gifs, "idle.gif")))
        {
            var timing = GifTiming.MeasureCodexRows(gifs);
            // 1400 ms of idle over 6 cells, as the generator sampled it.
            Equal(233, timing[PetAnimations.Idle], "idle timing");
            Equal(87, timing[PetAnimations.Review], "review timing");
        }
    }

    // ------------------------------------------------------------ pet.json

    private static void TestManifestRejectsEscapingPaths()
    {
        var dir = TempDir();
        foreach (var bad in new[] { "../x.png", "..\\\\x.png", "C:/Windows/x.png", "/etc/x.png", "sub/../../x.png", "x.exe", "x.png:stream", "\\\\\\\\server\\\\x.png", "" })
        {
            WriteManifest(dir, path: bad);
            Throws<Exception>(() => PetDefinition.Load(dir, PetOrigin.External), "path " + bad);
        }
    }

    private static void TestManifestRejectsBadIdsAndFields()
    {
        var dir = TempDir();
        WriteSheet(dir);
        WriteManifest(dir, id: "Bad Id");
        Throws<InvalidDataException>(() => PetDefinition.Load(dir, PetOrigin.External), "uppercase id");
        File.WriteAllText(Path.Combine(dir, "pet.json"), "[1,2]");
        Throws<InvalidDataException>(() => PetDefinition.Load(dir, PetOrigin.External), "array manifest");
        File.WriteAllText(Path.Combine(dir, "pet.json"), "{ \"id\": \"ok\" }");
        Throws<InvalidDataException>(() => PetDefinition.Load(dir, PetOrigin.External), "missing path");
        File.WriteAllText(Path.Combine(dir, "pet.json"), new string(' ', 70_000) + "{}");
        Throws<InvalidDataException>(() => PetDefinition.Load(dir, PetOrigin.External), "oversized manifest");
    }

    private static void TestManifestAcceptsSubfolderAndSidecar()
    {
        var dir = TempDir();
        Directory.CreateDirectory(Path.Combine(dir, "art"));
        WriteSheet(Path.Combine(dir, "art"));
        WriteManifest(dir, path: "art/spritesheet.png");
        File.WriteAllText(Path.Combine(dir, PetDefinition.CageSidecarFile), """{ "displayName": "月薪喵", "frameDurationsMs": { "idle": 233, "bogus": 50, "review": 5 } }""");
        var pet = PetDefinition.Load(dir, PetOrigin.External);
        Equal("月薪喵", pet.DisplayName, "alias");
        Equal(233, pet.FrameDurationsMs["idle"], "idle timing");
        Assert(!pet.FrameDurationsMs.ContainsKey("bogus") && !pet.FrameDurationsMs.ContainsKey("review"), "unknown or out-of-range timing ignored");
    }

    private static void TestImportCopiesOnlyDeclaredFilesAndRemoves()
    {
        var source = TempDir();
        WriteSheet(source);
        WriteManifest(source);
        File.WriteAllText(Path.Combine(source, "script.ps1"), "echo nope");
        var root = TempDir();
        var provider = new CodexPetProvider(root);
        var pet = provider.Import(source, "测试猫");
        Equal(PetOrigin.Imported, pet.Origin, "origin");
        Equal("测试猫", pet.DisplayName, "display name");
        var files = Directory.GetFiles(pet.Directory).Select(Path.GetFileName).Order().ToArray();
        Equal("cage-pet.json,pet.json,spritesheet.png", string.Join(",", files), "imported files");
        Assert(File.Exists(Path.Combine(source, "script.ps1")), "source untouched");
        Equal(1, provider.List().Count, "listed");
        Assert(provider.Remove(pet.Id), "removed");
        Assert(!Directory.Exists(pet.Directory), "directory deleted");
        Assert(File.Exists(Path.Combine(source, "pet.json")), "source still there");
    }

    private static void TestExternalPetsAreNeverDeleted()
    {
        var source = TempDir();
        WriteSheet(source);
        WriteManifest(source);
        var provider = new CodexPetProvider(TempDir());
        var pet = provider.AddExternal(source, "外部");
        Equal(PetOrigin.External, pet.Origin, "origin");
        Assert(provider.Remove(pet.Id), "forgotten");
        Assert(File.Exists(Path.Combine(source, "spritesheet.png")), "external files kept");
    }

    // ------------------------------------------------------------ animation

    private static PetAnimator Animator(long now = 0)
    {
        var table = CodexLayout.Specs.ToDictionary(s => s.Name, s => new PetAnimation(s.Name, CodexLayout.Index(s.Name), s.Frames, 100));
        return new PetAnimator(name => table.TryGetValue(name, out var a) ? a : null, now) { DwellMs = 600 };
    }

    private static void TestAnimatorLoopsOnlyValidFrames()
    {
        var a = Animator();
        a.Request(PetAnimations.Waving, 0, urgent: true); // 4 frames
        var seen = new HashSet<int>();
        for (long t = 0; t <= 2000; t += 10) { a.Tick(t); seen.Add(a.Frame); }
        Equal("0,1,2,3", string.Join(",", seen.Order()), "waving frames");
    }

    private static void TestAnimatorDoesNotRestartSameAnimation()
    {
        var a = Animator();
        a.Request(PetAnimations.Running, 0, urgent: true);
        a.Tick(250);
        var frame = a.Frame;
        Assert(frame > 0, "advanced");
        Assert(!a.Request(PetAnimations.Running, 260), "same request changes nothing");
        Equal(frame, a.Frame, "frame kept");
    }

    private static void TestAnimatorDebouncesRapidSwitches()
    {
        var a = Animator();
        a.Request(PetAnimations.Review, 0, urgent: true);
        var switches = 0;
        var last = a.Current;
        // screenshot, click, screenshot... every 150 ms for 3 s
        for (long t = 0; t < 3000; t += 10)
        {
            if (t % 150 == 0) a.Request((t / 150) % 2 == 0 ? PetAnimations.Running : PetAnimations.Review, t);
            a.Tick(t);
            if (a.Current != last) { switches++; last = a.Current; }
        }
        Assert(switches <= 3000 / 600 + 1, $"switched {switches} times");
        Assert(switches >= 1, "still follows the activity");
    }

    private static void TestAnimatorOneShotReturns()
    {
        var a = Animator();
        a.Request(PetAnimations.Running, 0, urgent: true);
        a.Request(PetAnimations.Waving, 50, playOnce: true, thenName: PetAnimations.Waiting, urgent: true);
        Equal(PetAnimations.Waving, a.Current, "one-shot plays");
        a.Tick(50 + 4 * 100 + 5);
        Equal(PetAnimations.Waiting, a.Current, "then follows");
        var b = Animator();
        b.Request(PetAnimations.Running, 0, urgent: true);
        b.Request(PetAnimations.Jumping, 10, playOnce: true, urgent: true);
        b.Tick(10 + 5 * 100 + 5);
        Equal(PetAnimations.Running, b.Current, "returns to the interrupted loop");
    }

    private static void TestAnimatorSpeed()
    {
        var a = Animator();
        a.Speed = 2;
        a.Request(PetAnimations.Idle, 0, urgent: true);
        a.Tick(55);
        Equal(1, a.Frame, "double speed advances at 50 ms");
    }

    // ------------------------------------------------------------ state machine

    private static void TestToolCatalogCoversDesktopControl()
    {
        string[] names = ["screenshot", "list_displays", "list_windows", "cursor_position", "click", "move_pointer", "drag", "mouse_down", "mouse_up", "scroll", "type_text", "press_key", "wait"];
        Equal(13, ToolCatalog.DesktopControl.Count, "tool count");
        foreach (var name in names) Assert(ToolCatalog.IsDesktopTool(name) && ToolCatalog.Lookup(name).Status.Length > 0, name);
        Equal("click", ToolCatalog.BaseName("mcp__computer__click"), "prefix stripped");
        Equal(ToolKind.Keyboard, ToolCatalog.Lookup("mcp__computer__type_text").Kind, "prefixed kind");
        Equal(ToolKind.Other, ToolCatalog.Lookup("run_command").Kind, "unknown");
    }

    private static void TestStateMachineFlow()
    {
        var m = new CompanionStateMachine();
        m.Apply(new ToolStarted("screenshot", "1"), 0);
        Equal(CompanionPhase.Entering, m.Phase, "enters on first tool");
        m.Tick(1400);
        Equal(CompanionPhase.Observing, m.Phase, "observing after entering");
        m.Apply(new ToolCompleted("screenshot", "1"), 1500);
        m.Tick(1900);
        Equal(CompanionPhase.Observing, m.Phase, "not thinking yet");
        m.Tick(2300);
        Equal(CompanionPhase.Thinking, m.Phase, "thinking between tools");
        m.Apply(new ToolStarted("type_text", "2"), 2400);
        Equal(CompanionPhase.Typing, m.Phase, "typing");
        m.Apply(new ToolStarted("wait", "3"), 2500);
        Equal(CompanionPhase.Loading, m.Phase, "loading");
        m.Apply(new ApprovalRequested("确认"), 2600);
        Equal(CompanionPhase.AwaitingApproval, m.Phase, "approval");
        m.Apply(new ToolStarted("click", "4"), 2650);
        Equal(CompanionPhase.AwaitingApproval, m.Phase, "approval is sticky");
        m.Apply(new ApprovalResolved(true), 2700);
        Equal(CompanionPhase.Thinking, m.Phase, "resolved");
        m.Apply(new ControlFinished(true), 3000);
        Equal(CompanionPhase.Succeeded, m.Phase, "success");
        m.Tick(3000 + 2300);
        Equal(CompanionPhase.Leaving, m.Phase, "leaving");
        m.Tick(3000 + 2300 + 1800);
        Equal(CompanionPhase.Hidden, m.Phase, "hidden");
    }

    private static void TestStateMachinePauseAndTakeover()
    {
        var m = new CompanionStateMachine();
        m.Apply(new ControlStarted("s", "会话"), 0);
        m.Tick(1400);
        m.Apply(new ControlStateChanged(ControlState.Paused), 1500);
        Equal(CompanionPhase.Paused, m.Phase, "paused");
        m.Apply(new ToolStarted("click", "x"), 1600);
        Equal(CompanionPhase.Paused, m.Phase, "tools do not unpause");
        m.Apply(new ControlStateChanged(ControlState.Running), 1700);
        Equal(CompanionPhase.Thinking, m.Phase, "resumed");
        m.Apply(new ControlStateChanged(ControlState.TakenOver), 1800);
        Equal(CompanionPhase.TakenOver, m.Phase, "taken over");
        Equal(AmbientMode.Off, PetStateMapper.AmbientFor(m.Phase), "glow off at takeover");
        m.Tick(1800 + 2700);
        Equal(CompanionPhase.Leaving, m.Phase, "leaves after takeover");
    }

    private static void TestStateMachineToolFailureIsBrief()
    {
        var m = new CompanionStateMachine();
        m.Apply(new ToolStarted("click", "1"), 0);
        m.Tick(1400);
        m.Apply(new ToolFailed("click", "1"), 1500);
        Equal(CompanionPhase.Failed, m.Phase, "failed shows");
        m.Tick(1500 + 1700);
        Equal(CompanionPhase.Thinking, m.Phase, "continues after a tool failure");
        m.Apply(new ControlFinished(false), 4000);
        m.Tick(4000 + 2700);
        Equal(CompanionPhase.Leaving, m.Phase, "a failed finish leaves");
    }

    private static void TestPhaseLooksUseExistingAnimations()
    {
        foreach (var phase in Enum.GetValues<CompanionPhase>())
        {
            var look = PetStateMapper.ForPhase(phase);
            Assert(CodexLayout.Index(look.Animation) >= 0, phase + " uses a sheet animation");
            if (look.Then != null) Assert(CodexLayout.Index(look.Then) >= 0, phase + " then");
        }
        Equal(PetAnimations.Review, PetStateMapper.ForPhase(CompanionPhase.Observing).Animation, "observing");
        Equal(PetAnimations.Running, PetStateMapper.ForPhase(CompanionPhase.Typing).Animation, "typing");
        Equal(PetAnimations.Jumping, PetStateMapper.ForPhase(CompanionPhase.Succeeded).Animation, "success");
    }

    // ------------------------------------------------------------ messages

    private static void TestMessageQueue()
    {
        var q = new CompanionMessageQueue();
        var a = q.Enqueue("  第一条  ", DateTimeOffset.Now);
        var b = q.Enqueue("第二条", DateTimeOffset.Now);
        Equal("第一条", a.Text, "trimmed");
        var first = q.TakeNext()!;
        Equal(a.Id, first.Id, "in order");
        Assert(q.TakeNext() == null, "one in flight at a time per session");
        q.Deferred(a.Id, "忙");
        Equal(MessageStatus.Queued, a.Status, "deferred waits again");
        Equal(a.Id, q.TakeNext()!.Id, "deferred goes first");
        q.Delivered(a.Id, "ok");
        q.Delivered(a.Id, "twice");
        Equal("ok", a.Detail, "a delivered note is final");
        Equal(b.Id, q.TakeNext()!.Id, "next");
        q.Failed(b.Id, "x");
        Assert(q.Retry(b.Id) && b.Status == MessageStatus.Queued, "retry");
        Throws<ArgumentException>(() => q.Enqueue("   ", DateTimeOffset.Now), "empty");
        Throws<ArgumentException>(() => q.Enqueue(new string('a', 4001), DateTimeOffset.Now), "too long");
    }

    private static void TestSanitizerMasksSecrets()
    {
        var text = TextSanitizer.Clean("正在输入密码：hunter2 和验证码 123456，token=abcd1234efgh，key sk-ABCDEFGH12345678");
        Assert(!text.Contains("hunter2") && !text.Contains("123456") && !text.Contains("abcd1234efgh") && !text.Contains("sk-ABCDEFGH"), text);
        Assert(text.Contains("密码") && text.Contains("•••"), "labels kept");
        Assert(TextSanitizer.Clean(new string('长', 1000)).Length <= TextSanitizer.Limit, "limited");
        Equal("正常的进度说明。", TextSanitizer.Clean("正常的进度说明。"), "ordinary text unchanged");
    }

    // ------------------------------------------------------------ glow

    private static void TestAmbientStripsMeetWithoutSeams()
    {
        var monitor = new Size(1200, 800);
        const double line = 2, glow = 24;
        var t = 27;
        var top = new AmbientRenderer(new Rectangle(0, 0, monitor.Width, t), monitor, line, glow);
        var left = new AmbientRenderer(new Rectangle(0, t, t, monitor.Height - 2 * t), monitor, line, glow);
        var right = new AmbientRenderer(new Rectangle(monitor.Width - t, t, t, monitor.Height - 2 * t), monitor, line, glow);
        // Across the seam between top and left strips values continue smoothly.
        for (var x = 0; x < t; x++)
        {
            var above = top.GlowAt(x, t - 1);
            var below = left.GlowAt(x, t);
            Assert(Math.Abs(above - below) < 0.08, $"seam at x={x}: {above} vs {below}");
        }
        // Symmetric left and right.
        for (var y = t; y < monitor.Height - t; y += 37)
            for (var x = 0; x < t; x++)
                Assert(Math.Abs(left.GlowAt(x, y) - right.GlowAt(monitor.Width - 1 - x, y)) < 0.001, "symmetry");
        // Bright at the edge, nothing at the inner edge of the strip.
        Assert(top.LineAt(600, 0) > 0.99, "edge line");
        Assert(top.GlowAt(600, t - 1) < 0.01, "fades out inside the strip");
        Assert(top.GlowAt(600, 4) > top.GlowAt(600, 12), "falls off inward");
        // Corners are rounded, not a crease: along the diagonal values fall smoothly.
        var previous = 2f;
        for (var d = 0; d < t; d++) { var v = top.GlowAt(d, Math.Min(d, t - 1)); Assert(v <= previous + 0.001f, "corner monotonic"); previous = v; }
    }

    private static void TestAmbientRenderIsPremultiplied()
    {
        var renderer = new AmbientRenderer(new Rectangle(0, 0, 300, 34), new Size(300, 300), 4, 30);
        var pixels = new uint[300 * 34];
        renderer.Render(pixels, AmbientLook.For(AmbientMode.Observe), 0.3, 1.0);
        foreach (var p in pixels)
        {
            var a = p >> 24; var r = (p >> 16) & 255; var g = (p >> 8) & 255; var b = p & 255;
            Assert(r <= a && g <= a && b <= a, "premultiplied");
        }
        var edge = pixels[150] >> 24;
        Assert(edge is >= 191 and <= 240, $"edge opacity {edge / 255.0:P0} within 75–94%");
        var inner = pixels[5 * 300 + 150] >> 24;
        Assert(inner is >= 64 and <= 140, $"inner opacity {inner / 255.0:P0} within 25–55%");
        renderer.Render(pixels, AmbientLook.For(AmbientMode.Observe, AmbientStrength.Gentle), 0.3, 1.0);
        Assert(pixels[150] >> 24 is >= 90 and <= 170, "the gentle look is as faint as it was");
        Assert(pixels[33 * 300 + 150] >> 24 == 0, "transparent at the inner edge");
        renderer.Render(pixels, AmbientLook.For(AmbientMode.Observe), 0.3, 0.0);
        Assert(pixels.All(p => p == 0), "fully faded is empty");
    }

    private static void TestSettingsRoundTripAndClamp()
    {
        var path = Path.Combine(TempDir(), "settings.json");
        var s = CompanionSettings.Load(path);
        s.PetWidth = 500;
        s.AmbientColors = ["#A8CEFF", "nope", "#A9ECE8"];
        s.Save();
        var t = CompanionSettings.Load(path);
        Equal(192, t.PetWidth, "clamped width");
        Assert(t.AmbientColors == null, "invalid palette dropped");
        t.PetWidth = 120; t.PetId = "keep";
        t.Reset();
        Equal(96, t.PetWidth, "reset");
        Equal(30.0, t.AmbientWidth, "reset glow");
        Equal("keep", t.PetId, "pet choice survives reset");
        File.WriteAllText(path, "{broken");
        Equal(96, CompanionSettings.Load(path).PetWidth, "broken file gives defaults");
    }

    private static void TestGlowColourFlowsWithoutJumps()
    {
        var monitor = new Size(1200, 800);
        const int t = 32;
        var top = new AmbientRenderer(new Rectangle(0, 0, monitor.Width, t), monitor, 4, 30);
        var left = new AmbientRenderer(new Rectangle(0, t, t, monitor.Height - 2 * t), monitor, 4, 30);
        static int Gap(int a, int b) { var d = Math.Abs(a - b) % AmbientRenderer.HueCount; return Math.Min(d, AmbientRenderer.HueCount - d); }
        for (var y = 0; y < t; y++)
            for (var x = 1; x < monitor.Width; x++)
                Assert(Gap(top.HueAt(x, y), top.HueAt(x - 1, y)) <= 2, $"hue jumps at {x},{y}");
        for (var x = 0; x < t; x++) Assert(Gap(top.HueAt(x, t - 1), left.HueAt(x, t)) <= 2, "hue jumps between strips at " + x);
    }

    private static void TestOldGlowDefaultsMigrateAndTunedOnesStay()
    {
        CompanionSettings From(string json) { var path = Path.Combine(TempDir(), "settings.json"); File.WriteAllText(path, json); var s = CompanionSettings.Load(path); s.Save(); return CompanionSettings.Load(path); }
        var old = From("""{"Enabled":true,"AmbientWidth":18,"AmbientLineWidth":2,"PetOffsetRight":7,"PinnedTerminal":"x"}""");
        Assert(old is { AmbientWidth: 30, AmbientLineWidth: 4, AmbientStrength: AmbientStrength.Standard, Enabled: true, PetOffsetRight: 7, PinnedTerminal: "x", PointerEnabled: true }, "old defaults get the new look, the rest stays");
        var tuned = From("""{"AmbientWidth":25,"AmbientLineWidth":3,"AmbientBrightness":1.3}""");
        Assert(tuned is { AmbientWidth: 25, AmbientLineWidth: 3, AmbientBrightness: 1.3, AmbientStrength: AmbientStrength.Gentle }, "tuned glow stays as it was");
        tuned.SetStrength(AmbientStrength.Gentle);
        tuned.Save();
        Equal(18.0, CompanionSettings.Load(tuned.Path!).AmbientWidth, "a gentle glow chosen now is not migrated again");
        tuned.PointerSize = 40; tuned.PetWidth = 128;
        tuned.ResetVisuals();
        Assert(tuned is { AmbientWidth: 30, PointerSize: 29, PetWidth: 128 }, "only glow and pointer go back to the defaults");
    }

    // ------------------------------------------------------------ Claude's pointer

    private static DisplayInfo Display(int index, Rectangle bounds, int dpi) => new(index, "D" + index, bounds, bounds, index == 0, dpi);

    private static void TestPointerCoordinatesFollowThePlugin()
    {
        DisplayInfo[] displays = [Display(0, new(0, 0, 3840, 2160), 216), Display(1, new(-2560, -300, 2560, 1440), 120), Display(2, new(3840, 100, 1080, 1920), 96)];
        Equal(new PointerShot(1568, 882, 0, 0, 3840, 2160), PointerCoordinateMapper.DefaultShot(displays[0].Bounds), "4K picture");
        Equal(new PointerShot(882, 1568, 3840, 100, 1080, 1920), PointerCoordinateMapper.DefaultShot(displays[2].Bounds), "portrait picture");
        Point P(int display, double x, double y, PointerShot? shot = null) => PointerCoordinateMapper.Plan(new PointerAction("click", display, x, y, Shot: shot), displays)!.Start!.Value;
        Equal(new Point(1920, 1080), P(0, 784, 441), "centre");
        Equal(new Point(0, 0), P(0, 0, 0), "corner");
        Equal(new Point(3839, 2159), P(0, 1568, 882), "never past the last pixel");
        Equal(new Point(-2560, -300), P(1, 0, 0), "negative coordinates");
        Equal(new Point(-1280, 420), P(1, 784, 441), "second display");
        // A picture taken before the resolution changed still counts, as it does for the plugin.
        Equal(new Point(960, 540), P(0, 784, 441, new PointerShot(1568, 882, 0, 0, 1920, 1080)), "the picture decides");
        Assert(PointerCoordinateMapper.Plan(new PointerAction("click", 3, 1, 1), displays) == null, "no such display");
        Assert(PointerCoordinateMapper.Plan(new PointerAction("down", 0), displays) is { Start: null, End: null }, "a press has no place of its own");
    }

    private sealed class PointerRig : IDisposable
    {
        public long Now = 1000;
        public Point Cursor = new(50, 50);
        public readonly CompanionSettings Settings = new();
        public readonly DisplayManager Displays = new();
        public readonly CompanionPointer Pointer;
        public PointerRig() => Pointer = new CompanionPointer(Displays, Settings, () => Now, () => Cursor);
        public PointerAction A(string action, Point at, string button = "left", int count = 1, Point? to = null, int down = 0) => new(action, 0, at.X, at.Y, to?.X, to?.Y, button, count, down, Desktop: true);
        public void Begin(long id, PointerAction a) => Pointer.Begin(id, a, PointerCoordinateMapper.Plan(a, Displays.Displays)!);
        public void Complete(long id, PointerAction a) => Pointer.Complete(id, a, PointerCoordinateMapper.Plan(a, Displays.Displays)!);
        public void Run(int ms) { for (var end = Now + ms; Now < end;) { Now += 15; Pointer.Tick(); } }
        public int Count(string kind) => Pointer.Effects.Count(e => e.Kind == kind);
        public void Dispose() { Pointer.Dispose(); Displays.Dispose(); }
    }

    private static void TestPointerMarksOnlyWhatWasDone()
    {
        using var r = new PointerRig();
        Point a = new(300, 300), b = new(500, 420);
        r.Begin(1, r.A("click", a));
        Assert(r.Pointer.Visible, "on its way");
        r.Run(400);
        Equal(a, r.Pointer.Tip!.Value, "there");
        Equal(0, r.Pointer.Effects.Count, "no mark before the host says it was done");
        r.Complete(1, r.A("click", a));
        Equal(("Click", a), r.Pointer.Effects.Single(), "marked at the target");
        r.Complete(1, r.A("click", a));
        r.Begin(1, r.A("click", b));
        Equal(1, r.Pointer.Effects.Count, "a repeated or late event adds nothing");
        Equal(a, r.Pointer.Tip!.Value, "and moves nothing");
        r.Run(600);
        Equal(0, r.Pointer.Effects.Count, "the ring ends");
        // Failed: the target goes away without a mark.
        r.Begin(2, r.A("click", b));
        r.Run(60);
        r.Pointer.Abort(2);
        r.Complete(2, r.A("click", b));
        Equal(0, r.Pointer.Effects.Count, "a failed click is not marked");
        r.Run(600);
        Assert(!r.Pointer.Visible && !r.Pointer.Handles.Any(), "gone, windows freed");
        // Twice, and the other button.
        r.Begin(3, r.A("click", a, count: 2)); r.Complete(3, r.A("click", a, count: 2));
        Equal(2, r.Count("Click"), "two rings");
        r.Begin(4, r.A("click", b, "right")); r.Complete(4, r.A("click", b, "right"));
        Equal(1, r.Count("RightClick"), "the right button looks different");
        r.Pointer.Stop();
        Assert(!r.Pointer.Visible && r.Pointer.Effects.Count == 0 && !r.Pointer.Animating, "stopped at once");
        r.Begin(5, r.A("click", a));
        r.Pointer.Stop();
        r.Complete(5, r.A("click", a));
        Assert(!r.Pointer.Visible, "a call that ends after a pause marks nothing");
        r.Settings.PointerEnabled = false;
        r.Begin(6, r.A("click", a)); r.Complete(6, r.A("click", a));
        Assert(!r.Pointer.Visible, "switched off");
    }

    private static void TestPointerMotionKeepsUp()
    {
        Assert(CompanionPointer.TravelMs(60, false) is >= 80 and <= 150 && CompanionPointer.TravelMs(600, false) is >= 150 and <= 250
            && CompanionPointer.TravelMs(1500, false) is >= 250 and <= 350 && CompanionPointer.TravelMs(100, true) >= 250, "durations");
        using var r = new PointerRig();
        r.Cursor = new Point(100, 100);
        r.Begin(1, r.A("move", new(900, 700)));
        r.Run(60);
        var midway = r.Pointer.Tip!.Value;
        Assert(midway.X > 100 && midway.X < 900, "moving");
        // A new target starts from where the arrow is drawn now.
        r.Begin(2, r.A("click", new(200, 650)));
        var tip = r.Pointer.Tip!.Value;
        Assert(Math.Abs(tip.X - midway.X) < 5 && Math.Abs(tip.Y - midway.Y) < 5, "no jump");
        // Done before the arrow arrived: the rest of the way is short.
        r.Complete(2, r.A("click", new(200, 650)));
        r.Run(CompanionPointer.SettleMs + 20);
        Equal(new Point(200, 650), r.Pointer.Tip!.Value, "caught up");
        // The user's own mouse moves nothing.
        r.Cursor = new Point(5, 5);
        r.Complete(1, r.A("move", new(900, 700)));
        r.Run(200);
        r.Cursor = new Point(400, 5);
        var rest = r.Pointer.Tip;
        r.Run(500);
        Equal(rest, r.Pointer.Tip, "stays while nothing runs");
        r.Run(CompanionPointer.RestMs + 800);
        Assert(!r.Pointer.Visible && !r.Pointer.Animating, "hides by itself, timer off");
    }

    private static void TestPointerDragPressAndScroll()
    {
        using var r = new PointerRig();
        Point a = new(200, 200), b = new(700, 500);
        var drag = r.A("drag", a, to: b);
        r.Begin(1, drag);
        Assert(r.Pointer.Segments > 1, "the line is prepared");
        r.Cursor = a;
        r.Run(180);
        Equal(1, r.Count("DragStart"), "start marked while dragging");
        r.Run(200);
        r.Complete(1, drag);
        r.Run(60);
        Equal(b, r.Pointer.Tip!.Value, "at the end");
        Equal(("Release", b), r.Pointer.Effects.Single(e => e.Kind == "Release"), "released there");
        r.Run(1200);
        Equal(0, r.Pointer.Segments, "the line fades");
        // A press has no coordinates: it happens where the pointer is.
        r.Cursor = new Point(333, 222);
        r.Begin(2, new PointerAction("down", 0, Button: "left")); r.Complete(2, new PointerAction("down", 0, Button: "left"));
        r.Run(3000);
        Equal(("Press", new Point(333, 222)), r.Pointer.Effects.Single(), "lit for as long as it is held");
        r.Begin(3, new PointerAction("up", 0, Button: "left")); r.Complete(3, new PointerAction("up", 0, Button: "left"));
        r.Run(45);
        Assert(r.Count("Press") == 0 && r.Count("Release") == 1, "released");
        r.Run(600);
        var scroll = r.A("scroll", a, down: 3);
        r.Begin(4, scroll); r.Complete(4, scroll);
        Equal(1, r.Count("Scroll"), "direction shown");
    }

    private static void TestPointerFollowsHostCallsInTheController()
    {
        using var c = Controller(out var settings, out _);
        PointerAction click = new("click", 0, 400, 300, Button: "left", Desktop: true);
        DesktopCall Call(long id, string phase, PointerAction? p, bool view = false, string tool = "click") => new(id, "desktop-control", tool, phase, view, "", p);
        c.Handle(Call(1, "requested", null));
        c.Handle(Call(1, "refused", null));
        Assert(!c.Pointer.Visible, "a refused call shows nothing");
        c.Handle(Call(2, "started", click, view: true));
        Assert(!c.Pointer.Visible, "the plugin's own page is not Claude");
        c.Handle(Call(3, "started", click));
        Assert(c.Pointer.Visible && !c.Pet.Visible, "shows with the pet switched off");
        c.Handle(new DesktopControl(ControlState.Paused, false));
        Assert(!c.Pointer.Visible, "paused: gone");
        c.Handle(Call(3, "completed", click));
        Assert(!c.Pointer.Visible, "and stays so");
        c.Handle(new DesktopControl(ControlState.Running, false));
        c.Handle(Call(4, "started", click));
        c.Handle(Call(4, "completed", click));
        Equal(1, c.Pointer.Effects.Count, "marked after resuming");
        c.Handle(new DesktopControl(ControlState.TakenOver, false));
        Assert(!c.Pointer.Visible, "taken over: gone");
        c.Handle(new DesktopControl(ControlState.Running, false));
        // Each of the three has its own switch.
        settings.AmbientEnabled = false;
        c.ApplySettings();
        c.Handle(Call(5, "started", click));
        Assert(c.Pointer.Visible && c.Ambient.Mode == AmbientMode.Off, "pointer without glow");
        settings.AmbientEnabled = true; settings.PointerEnabled = false;
        c.ApplySettings();
        c.Handle(Call(6, "started", click));
        Assert(!c.Pointer.Visible && c.Ambient.Mode != AmbientMode.Off, "glow without pointer");
        // A real target under the pet makes it step aside.
        settings.Enabled = true;
        c.ApplyResident();
        Until(() => c.Pet.ContentBounds.Width > 0, "pet shown");
        var pet = c.Pet.ContentBounds;
        var home = c.Pet.Bounds.Location;
        c.Handle(Call(7, "started", click with { X = pet.X + pet.Width / 2, Y = pet.Y + pet.Height / 2 }));
        Until(() => c.Pet.Bounds.Location != home, "the pet gives way");
    }

    private static void TestPointerArrowTipAndTagStayOnScreen()
    {
        foreach (var scale in new[] { 1.0, 1.25, 1.5, 2.0, 2.25 })
        {
            var layout = PointerRenderer.Measure(29, scale, null, false, false);
            using var bitmap = new Bitmap(layout.Window.Width, layout.Window.Height, PixelFormat.Format32bppPArgb);
            PointerRenderer.DrawPointer(bitmap, layout, 29, scale, PointerColor.Violet, null, false);
            Point best = new(999, 999);
            for (var y = 0; y < bitmap.Height; y++) for (var x = 0; x < bitmap.Width; x++)
                if (bitmap.GetPixel(x, y) is { A: > 150, R: > 200 } && x + y < best.X + best.Y) best = new(x, y);
            var off = Math.Max(Math.Abs(best.X + layout.Window.X), Math.Abs(best.Y + layout.Window.Y));
            Assert(off <= 2, $"tip {off} px off at {scale:P0}");
        }
        using var r = new PointerRig();
        var area = r.Displays.Primary.Bounds;
        foreach (var at in new Point[] { new(area.Right - 1, area.Bottom - 1), new(area.Right - 2, area.Y + 300), new(area.X + 300, area.Bottom - 2) })
        {
            r.Begin(at.X * 10000L + at.Y, r.A("move", at));
            r.Run(700);
            // The tag changes sides; only the shadow's margin may reach over the edge.
            var size = r.Pointer.Bounds;
            Assert(size.Left < at.X - 40 || size.Top < at.Y - 20, $"tag flips at {at}: {size}");
        }
    }

    private static void TestHeldNoteIsExplainedAndConfirmed()
    {
        using var c = WithPanel(out var host, busy: true);
        host.Answer = () => DeliveryResult.Held("Claude 正在工作，完成当前步骤后收到");
        var lines = new List<string>();
        c.Measured += lines.Add;
        c.Input!.TextBox.Text = "先不要提交";
        c.Input.Submit();
        Equal(1, host.Sent.Count, "handed to the working session at once");
        var note = c.Messages.Items.Single();
        Equal(MessageStatus.Held, note.Status, "kept, not delivered");
        c.Handle(Snap("a", s => s with { Busy = true, PromptSeq = 1, HeldRequests = [note.Id] }));
        Equal(MessageStatus.Held, note.Status, "still kept");
        c.Handle(Snap("a", s => s with { Busy = true, PromptSeq = 1, DeliveredRequests = [note.Id] }));
        Equal(MessageStatus.Delivered, note.Status, "confirmed within the same turn");
        Equal(1, host.Sent.Count, "never sent twice");
        Assert(lines.Count == 2 && lines.All(l => !l.Contains("提交")), "measured without its text");
    }

    private static void TestShortOutageIsRetriedQuickly()
    {
        using var c = WithPanel(out var host);
        var refusals = 2;
        host.Answer = () => refusals-- > 0 ? DeliveryResult.Unavailable("运行环境正在执行其他操作") : DeliveryResult.Accepted("ok");
        c.Input!.TextBox.Text = "hi";
        c.Input.Submit();
        var at = Environment.TickCount64;
        Until(() => c.Messages.Items.Single().Status == MessageStatus.Accepted, "sent");
        Assert(Environment.TickCount64 - at < 1500, "well before the old three seconds");
        Assert(host.Sent.Select(s => s.Id).Distinct().Count() == 1, "same request id");
    }

    private static void TestProtocolPointer()
    {
        static DesktopCall? Parse(string pointer) { using var d = System.Text.Json.JsonDocument.Parse("""{"kind":"desktop","call":9,"plugin":"desktop-control","tool":"click","phase":"started","pointer":""" + pointer + "}"); return CompanionProtocol.Parse(d.RootElement) as DesktopCall; }
        var p = Parse("""{"action":"click","display":1,"space":"screenshot","x":10.5,"y":20,"button":"right","count":2,"shot":{"width":1568,"height":882,"x":-3840,"y":0,"wide":3840,"high":2160}}""")!.Pointer!;
        Assert(p is { Action: "click", Display: 1, X: 10.5, Y: 20, Button: "right", Count: 2, Desktop: false } && p.Shot == new PointerShot(1568, 882, -3840, 0, 3840, 2160), "read");
        Assert(Parse("""{"action":"click","space":"other","x":1,"y":2}""")!.Pointer == null, "unknown coordinates are not guessed");
        Assert(Parse("""{"action":"click","space":"screenshot","x":1,"y":2,"shot":{"width":0}}""")!.Pointer == null, "nor a broken picture");
    }

    private static void TestImeEnterGuard()
    {
        using var box = new ImeSafeTextBox();
        Assert(box.WouldSubmit(Keys.Enter, (int)Keys.Enter), "plain Enter sends");
        Assert(!box.WouldSubmit(Keys.Enter, 0xE5), "IME process key does not send");
    }

    // ------------------------------------------------------------ sessions

    private static int seq;

    private static SessionActivity Snap(string terminal, Func<ActivitySnapshot, ActivitySnapshot> change, string cli = "cli-1", string? session = null) =>
        new(new SessionInfo(terminal, session ?? "sess-" + terminal, cli, "conn-" + terminal, "标题" + terminal, "proj"),
            change(new ActivitySnapshot { Seq = ++seq }));

    private static void TestTrackerMapsRealToolsToWork()
    {
        var t = new SessionTracker();
        Equal(WorkKind.Prompted, t.Apply(Snap("a", s => s with { Busy = true, PromptSeq = 1 }), 0)!.Kind, "prompt");
        (string Tool, WorkKind Kind)[] cases =
        [
            ("Read", WorkKind.Reading), ("Grep", WorkKind.Searching), ("Glob", WorkKind.Searching), ("Edit", WorkKind.Writing),
            ("Write", WorkKind.Writing), ("Bash", WorkKind.Running), ("WebSearch", WorkKind.Browsing), ("WebFetch", WorkKind.Browsing),
            ("mcp__playwright__browser_click", WorkKind.Browsing), ("mcp__github__search", WorkKind.Tool), ("Task", WorkKind.Tool),
            ("mcp__computer__click", WorkKind.Desktop), ("mcp__computer__screenshot", WorkKind.Desktop),
            // Another server's "wait" is not desktop control.
            ("mcp__other__wait", WorkKind.Tool),
        ];
        foreach (var (tool, kind) in cases)
        {
            var state = t.Apply(Snap("a", s => s with { Busy = true, PromptSeq = 1, Tool = new ToolSnapshot(tool, "x", "running", "") }), 0)!;
            Equal(kind, state.Kind, tool);
            Assert(state.Status.Length > 0, tool + " status");
        }
        var edit = t.Apply(Snap("a", s => s with { Busy = true, PromptSeq = 1, Tool = new ToolSnapshot("Edit", "x", "running", "CompanionController.cs") }), 0)!;
        Assert(edit.Status.Contains("CompanionController.cs"), "file name shown: " + edit.Status);
        var bash = t.Apply(Snap("a", s => s with { Busy = true, PromptSeq = 1, Tool = new ToolSnapshot("Bash", "x", "running", "password=hunter2") }), 0)!;
        Assert(!bash.Status.Contains("hunter2"), "secrets masked: " + bash.Status);
        Equal(WorkKind.Waiting, t.Apply(Snap("a", s => s with { Busy = true, PromptSeq = 1, Display = "我先看看。" }), 0)!.Kind, "writing a reply");
        Equal(WorkKind.Approval, t.Apply(Snap("a", s => s with { Busy = true, PromptSeq = 1, Approvals = 1, ApprovalTool = "Bash" }), 0)!.Kind, "approval");
        Equal(WorkKind.Succeeded, t.Apply(Snap("a", s => s with { Busy = false, PromptSeq = 1, TurnDone = 1 }), 100)!.Kind, "success");
        t.Tick(100 + 9000);
        Equal(WorkKind.Idle, t.Find("a")!.Kind, "back to idle after the notice");
        t.Apply(Snap("a", s => s with { Busy = true, PromptSeq = 2, TurnDone = 1 }), 10_000);
        Equal(WorkKind.Cancelled, t.Apply(Snap("a", s => s with { Busy = false, PromptSeq = 2, TurnDone = 1, Stopped = true }), 10_100)!.Kind, "a user stop is not a failure");
        t.Apply(Snap("a", s => s with { Busy = true, PromptSeq = 3, TurnDone = 1 }), 11_000);
        Equal(WorkKind.Failed, t.Apply(Snap("a", s => s with { Busy = false, PromptSeq = 3, TurnDone = 1, Failure = "rate_limit" }), 11_100)!.Kind, "failure");
    }

    private static void TestTrackerDropsLateEventsAndResetsForANewSession()
    {
        var t = new SessionTracker();
        var newer = Snap("a", s => s with { Busy = true, PromptSeq = 1, Tool = new ToolSnapshot("Edit", "x", "running", "") });
        var older = new SessionActivity(newer.Session, newer.Activity with { Seq = newer.Activity.Seq - 1, Tool = null, Busy = false });
        t.Apply(newer, 0);
        Assert(t.Apply(older, 1) == null, "a late snapshot is dropped");
        Equal(WorkKind.Writing, t.Find("a")!.Kind, "state kept");
        // /clear in the same terminal: another Claude session id starts afresh even with a lower sequence.
        var fresh = t.Apply(Snap("a", s => s with { Seq = 1 }, cli: "cli-2"), 2);
        Assert(fresh != null && fresh.Kind == WorkKind.Idle, "new session id resets");
    }

    private static void TestBinderPriorityPinningAndLock()
    {
        var t = new SessionTracker();
        t.Apply(Snap("a", s => s), 1);
        t.Apply(Snap("b", s => s with { Busy = true, PromptSeq = 1, Tool = new ToolSnapshot("Edit", "x", "running", "") }), 2);
        var binder = new SessionBinder { Viewed = "a" };
        binder.Update(t.Sessions);
        Equal("a", binder.Bound, "the viewed session");
        t.Apply(Snap("c", s => s with { Busy = true, PromptSeq = 1, Approvals = 1 }), 3);
        binder.Update(t.Sessions);
        Equal("c", binder.Bound, "approval wins");
        t.Apply(Snap("d", s => s with { Busy = true, PromptSeq = 1, Tool = new ToolSnapshot("mcp__computer__screenshot", "x", "running", "") }), 4);
        binder.Update(t.Sessions);
        Equal("d", binder.Bound, "desktop control wins");
        // While the user types, the target never changes.
        binder.Locked = true;
        t.Apply(Snap("d", s => s with { Busy = false, PromptSeq = 1, TurnDone = 1 }), 5);
        binder.Update(t.Sessions);
        Equal("d", binder.Bound, "locked");
        binder.Locked = false;
        binder.Mode = BindingMode.Pinned;
        binder.Pinned = "b";
        binder.Update(t.Sessions);
        Equal("b", binder.Bound, "pinned");
        binder.Pinned = "gone";
        binder.Update(t.Sessions);
        Assert(binder.Bound == null, "a pinned session that is gone leaves it unbound, not guessed");
    }

    private static void TestMessagesStayWithTheirSession()
    {
        var q = new CompanionMessageQueue();
        var a = q.Enqueue("A", "会话 A", "给 A", DateTimeOffset.Now);
        var b = q.Enqueue("B", "会话 B", "给 B", DateTimeOffset.Now.AddSeconds(1));
        Assert(Guid.TryParse(a.Id, out var g) && a.Id == g.ToString(), "request id is a UUID");
        // A is busy: B's note goes first, A's waits.
        var next = q.TakeNext(m => m.SessionId == "B")!;
        Equal(b.Id, next.Id, "only ready sessions");
        q.Accepted(b.Id, "已交给会话");
        Equal(MessageStatus.Accepted, b.Status, "accepted is not delivered");
        Assert(q.Confirm("A", b.Id) == null, "a confirmation from another session does nothing");
        Assert(q.Confirm("B", b.Id) == b && b.Status == MessageStatus.Delivered, "confirmed by its own session");
        Assert(q.Cancel(a.Id) && a.Status == MessageStatus.Cancelled, "a queued note can be cancelled");
        Assert(!q.Cancel(b.Id), "a delivered note cannot");
        var c = q.Enqueue("C", "会话 C", "给 C", DateTimeOffset.Now);
        q.SessionGone("C");
        Equal(MessageStatus.Failed, c.Status, "a closed session's notes are never sent elsewhere");
        // A session that does not answer holds up nobody else's notes.
        var d = q.Enqueue("D", "会话 D", "1", DateTimeOffset.Now);
        q.Enqueue("D", "会话 D", "2", DateTimeOffset.Now);
        var e = q.Enqueue("E", "会话 E", "3", DateTimeOffset.Now);
        Equal(d.Id, q.TakeNext()!.Id, "first of D");
        Equal(e.Id, q.TakeNext()!.Id, "E need not wait for D");
        Assert(q.TakeNext() == null, "D's second waits for its first");
        // Kept by the session until Claude's next step.
        q.Held(d.Id, "排队");
        Equal(2, q.Pending("D"), "both still on their way");
        q.Reconcile("D", "", []);
        Equal(MessageStatus.Held, d.Status, "a report from before the note was kept says nothing");
        q.Reconcile("D", "", [d.Id]);
        Equal(MessageStatus.Held, d.Status, "still kept");
        q.Reconcile("D", "", []);
        Equal(MessageStatus.Accepted, d.Status, "gone from the list is handed over, not yet confirmed");
        Equal(d, q.Confirm("D", d.Id), "confirmed");
    }

    private static void TestProtocolAndShellBridge()
    {
        using var doc = System.Text.Json.JsonDocument.Parse("""{"kind":"activity","terminal_id":"t1","session_id":"s1","cli_session_id":"c1","connection":"x","terminal_title":"修 bug","workspace_name":"cage","activity":{"seq":4,"busy":true,"tool":{"name":"Edit","id":"i","phase":"running","detail":"a.cs"},"display":"hi","approvals":0,"turn_done":2,"prompt_seq":3,"delivered_request":"r"}}""");
        var e = CompanionProtocol.Parse(doc.RootElement) as SessionActivity;
        Assert(e != null && e.Session.TerminalId == "t1" && e.Session.SessionId == "s1" && e.Activity.Tool!.Detail == "a.cs" && e.Activity.Seq == 4 && e.Activity.DeliveredRequest == "r", "activity parsed");
        using var desk = System.Text.Json.JsonDocument.Parse("""{"kind":"desktop","call":9,"plugin":"desktop-control","tool":"click","phase":"started"}""");
        Assert(CompanionProtocol.Parse(desk.RootElement) is DesktopCall { Call: 9, Phase: "started" }, "desktop parsed");
        using var junk = System.Text.Json.JsonDocument.Parse("""{"kind":"other"}""");
        Assert(CompanionProtocol.Parse(junk.RootElement) == null, "unknown ignored");

        var posted = new List<string>();
        var bridge = new ShellBridge(posted.Add, TimeSpan.FromSeconds(5));
        Assert(!bridge.CanSend && !bridge.SupportsDesktopControl, "nothing before the page is ready");
        using var ready = System.Text.Json.JsonDocument.Parse("{}");
        bridge.Receive("ready", ready.RootElement);
        // Off the UI context, as the reply arrives on another call.
        var send = Task.Run(() => bridge.SendAsync("s1", "11111111-1111-4111-8111-111111111111", "继续", CancellationToken.None));
        for (var i = 0; i < 100 && posted.Count == 0; i++) Thread.Sleep(10);
        using var command = System.Text.Json.JsonDocument.Parse(posted.Single());
        Equal("send", command.RootElement.GetProperty("type").GetString(), "command type");
        Equal("s1", command.RootElement.GetProperty("session_id").GetString(), "to the named session");
        var id = command.RootElement.GetProperty("id").GetString();
        using var reply = System.Text.Json.JsonDocument.Parse($$$"""{"id":"{{{id}}}","result":{"outcome":"busy","detail":"忙"}}""");
        bridge.Receive("reply", reply.RootElement);
        Equal(DeliveryOutcome.Busy, send.GetAwaiter().GetResult().Outcome, "busy kept queued");
    }

    // ------------------------------------------------------------ controller

    private sealed class RecordingChannel : ICompanionChannel
    {
        public List<(string Session, string Id, string Text)> Sent { get; } = [];
        public DeliveryResult Answer { get; set; } = DeliveryResult.Accepted("ok");
        public bool IsSimulated => false;
        public bool CanSend => true;
        public bool SupportsDesktopControl => true;
        public string Label => "test";
        public Task<DeliveryResult> SendAsync(string sessionId, string messageId, string text, CancellationToken cancellation)
        { Sent.Add((sessionId, messageId, text)); return Task.FromResult(Answer); }
        public Task<bool> RequestAsync(ControlState state, CancellationToken cancellation) => Task.FromResult(true);
        public Task<bool> SetInputHoldAsync(string owner, long seq, bool hold, CancellationToken cancellation) => Task.FromResult(true);
        public void OpenSession(string? terminalId) { }
    }

    private static CompanionController Controller(out CompanionSettings settings, out string dir)
    {
        dir = TempDir();
        var source = TempDir();
        WriteSheet(source);
        WriteManifest(source);
        settings = CompanionSettings.Load(Path.Combine(dir, "settings.json"));
        var pets = new CodexPetProvider(Path.Combine(dir, "pets"));
        pets.Import(source);
        var controller = new CompanionController(settings, pets);
        Assert(controller.SelectPet("test-pet") == null, "pet loads");
        return controller;
    }

    private static void TestPetSwitchAloneDecidesVisibility()
    {
        using var c = Controller(out var settings, out var dir);
        Assert(!settings.Enabled, "off by default");
        Assert(!c.Pet.Visible, "hidden while off");
        // Work and even desktop control never bring back a pet the user turned off.
        c.Handle(Snap("a", s => s with { Busy = true, PromptSeq = 1, Tool = new ToolSnapshot("Edit", "x", "running", "") }));
        c.Handle(new DesktopCall(1, "desktop-control", "click", "started", false));
        Assert(!c.Pet.Visible && !c.Bubble.Visible, "still hidden during work and desktop control");
        // The glow has its own switch and does follow desktop control.
        Assert(c.Ambient.Mode != AmbientMode.Off, "glow shows for desktop control with the pet off");
        settings.Enabled = true;
        c.Save();
        c.ApplyResident();
        Assert(c.Pet.Visible, "on shows it");
        Equal(true, CompanionSettings.Load(Path.Combine(dir, "settings.json")).Enabled, "persisted");
        // The pet's own menu turns the switch off and reports it.
        var heard = false;
        c.HideRequested += () => heard = true;
        c.HidePet();
        Assert(heard && !settings.Enabled && !CompanionSettings.Load(Path.Combine(dir, "settings.json")).Enabled, "menu off is saved and reported");
    }

    private static void TestOrdinaryWorkNeverLightsTheGlowAndThePetStays()
    {
        using var c = Controller(out var settings, out _);
        settings.Enabled = true;
        c.ApplyResident();
        foreach (var tool in new[] { "Read", "Edit", "Bash", "WebSearch", "mcp__github__search", "mcp__other__wait" })
        {
            c.Handle(Snap("a", s => s with { Busy = true, PromptSeq = 1, Tool = new ToolSnapshot(tool, "x", "running", "") }));
            Equal(AmbientMode.Off, c.Ambient.Mode, tool + " leaves the glow off");
        }
        c.Handle(Snap("a", s => s with { Busy = false, PromptSeq = 1, TurnDone = 1 }));
        Equal(WorkKind.Succeeded, c.BoundSession!.Kind, "finished");
        Assert(c.Pet.Visible, "the pet stays after a turn");
        // Desktop control starts and ends; the session keeps working; the pet stays.
        c.Handle(new DesktopCall(5, "desktop-control", "screenshot", "started", false));
        Assert(c.Ambient.Mode != AmbientMode.Off, "glow on for desktop control");
        c.Handle(new DesktopCall(5, "desktop-control", "screenshot", "completed", false));
        c.Handle(Snap("a", s => s with { Busy = true, PromptSeq = 2, TurnDone = 1, Tool = new ToolSnapshot("mcp__computer__screenshot", "x", "done", "") }));
        c.Handle(Snap("a", s => s with { Busy = false, PromptSeq = 2, TurnDone = 2 }));
        Assert(c.Machine.Phase is CompanionPhase.Succeeded or CompanionPhase.Leaving or CompanionPhase.Hidden, "desktop phase ends with the turn");
        Assert(c.Pet.Visible, "the pet stays after desktop control");
        // A page's own call is not Claude controlling the computer.
        c.Machine.Tick(c.Now + 120_000);
        var before = c.Machine.Phase;
        c.Handle(new DesktopCall(6, "desktop-control", "screenshot", "started", true));
        Equal(before, c.Machine.Phase, "a plugin page's own call is not desktop control");
    }

    private static void TestNotesGoOnlyToTheBoundSessionWhenIdle()
    {
        using var c = Controller(out var settings, out _);
        settings.Enabled = true;
        settings.Binding = BindingMode.Pinned;
        settings.PinnedTerminal = "a";
        var channel = new RecordingChannel();
        var source = new NullSource();
        c.Attach(source, channel);
        c.ApplySettings();
        channel.Answer = DeliveryResult.Busy("忙"); // a session that cannot keep notes refuses while it works
        c.Handle(Snap("a", s => s with { Busy = true, PromptSeq = 1 }));
        c.Handle(Snap("b", s => s));
        c.SendNote("先别提交");
        Equal(1, channel.Sent.Count, "asked once");
        c.Handle(Snap("a", s => s with { Busy = true, PromptSeq = 1, Display = "…" }));
        Equal(1, channel.Sent.Count, "and not again while the turn runs");
        channel.Sent.Clear();
        channel.Answer = DeliveryResult.Accepted("ok");
        Equal(MessageStatus.Queued, c.Messages.Items.Single().Status, "queued");
        c.Handle(Snap("a", s => s with { Busy = false, PromptSeq = 1, TurnDone = 1 }));
        Equal(1, channel.Sent.Count, "sent when the turn ended");
        Equal("sess-a", channel.Sent[0].Session, "to its own session only");
        var id = channel.Sent[0].Id;
        c.Handle(Snap("b", s => s with { Busy = true, PromptSeq = 1, DeliveredRequest = id }));
        Assert(c.Messages.Items.Single().Status != MessageStatus.Delivered, "another session cannot confirm it");
        c.Handle(Snap("a", s => s with { Busy = true, PromptSeq = 2, TurnDone = 1, DeliveredRequest = id }));
        Equal(MessageStatus.Delivered, c.Messages.Items.Single().Status, "confirmed by its session");
    }

    // ------------------------------------------------------------ input hold

    /// <summary>
    /// The host's side of the hold, by the rules of internal/workbench/companion.go:
    /// newest sequence per owner wins, pause and takeover apart. Answers can be
    /// kept back and delivered in any order.
    /// </summary>
    private sealed class FakeHost : ICompanionChannel, ICompanionEventSource
    {
        private readonly Dictionary<string, (long Seq, bool Hold)> holds = [];
        public List<(string Session, string Id, string Text, bool HeldThen)> Sent { get; } = [];
        public List<(string Owner, long Seq, bool Hold, Action Arrive)> Delayed { get; } = [];
        public bool Delay { get; set; }
        public bool Down { get; set; }
        public int HoldRequests { get; private set; }
        public Func<DeliveryResult> Answer { get; set; } = () => DeliveryResult.Accepted("已交给会话");
        public ControlState State { get; private set; } = ControlState.Running;
        public bool Held => holds.Values.Any(h => h.Hold);
        public bool IsSimulated => false;
        public bool CanSend => true;
        public bool SupportsDesktopControl => true;
        public string Label => "host";
        public event Action<CompanionEvent>? Received;
        public Task<DeliveryResult> SendAsync(string sessionId, string messageId, string text, CancellationToken cancellation)
        { Sent.Add((sessionId, messageId, text, Held)); return Task.FromResult(Answer()); }
        public Task<bool> RequestAsync(ControlState state, CancellationToken cancellation)
        { if (Down) return Task.FromResult(false); State = state; Received?.Invoke(new DesktopControl(State, Held)); return Task.FromResult(true); }
        public Task<bool> SetInputHoldAsync(string owner, long seq, bool hold, CancellationToken cancellation)
        {
            HoldRequests++;
            if (Down) return Task.FromResult(false);
            var answer = new TaskCompletionSource<bool>();
            void Arrive()
            {
                if (!holds.TryGetValue(owner, out var now) || seq > now.Seq) holds[owner] = (seq, hold);
                Received?.Invoke(new DesktopControl(State, Held)); // the answer carries the state
                answer.TrySetResult(holds[owner].Seq == seq);
            }
            if (Delay) Delayed.Add((owner, seq, hold, Arrive)); else Arrive();
            return answer.Task;
        }
        public void OpenSession(string? terminalId) { }
        public void Dispose() { }
    }

    /// <summary>Runs posted work and timers until the condition holds.</summary>
    private static void Until(Func<bool> condition, string what, int ms = 5000)
    {
        for (var end = Environment.TickCount64 + ms; !condition(); Thread.Sleep(5))
        {
            if (Environment.TickCount64 > end) throw new Exception("timed out: " + what);
            Application.DoEvents();
        }
    }

    private static CompanionController WithPanel(out FakeHost host, bool busy = false)
    {
        var c = Controller(out var settings, out _);
        settings.Enabled = true;
        settings.Binding = BindingMode.Pinned;
        settings.PinnedTerminal = "a";
        host = new FakeHost();
        c.Attach(host, host);
        c.ApplySettings();
        c.ApplyResident();
        c.Handle(Snap("a", s => s with { Busy = busy, PromptSeq = 1 }));
        c.Handle(Snap("b", s => s));
        c.OpenInput();
        Assert(c.InputOpen && host.Held, "opening the panel holds desktop tools");
        return c;
    }

    private static void TestSubmitClosesThePanelReleasesThenSends()
    {
        using var c = WithPanel(out var host);
        c.Input!.TextBox.Text = "控制我的电脑打开 Edge 浏览器";
        c.Input.Submit(); // Enter and the send button both end here
        Assert(!c.InputOpen && !c.Input.Visible, "the panel closed by itself");
        Assert(!host.Held && c.InputHold.Released, "the host let go");
        Equal(1, host.Sent.Count, "sent once");
        Assert(!host.Sent[0].HeldThen, "the hold was gone before Claude got the note");
        Equal("sess-a", host.Sent[0].Session, "to the session shown");
        Equal("", c.Input.TextBox.Text, "box emptied");
        Assert(c.Pet.Visible, "the pet stays");
    }

    private static void TestSubmitIsImmediateHere()
    {
        // What this process adds between pressing send and handing the note to the page.
        var took = new List<double>(); var shut = new List<double>();
        using var c = WithPanel(out var host);
        for (var i = 0; i < 30; i++)
        {
            if (!c.InputOpen) c.OpenInput();
            c.Input!.TextBox.Text = "第 " + i + " 条";
            var at = System.Diagnostics.Stopwatch.GetTimestamp();
            c.Input.Submit();
            shut.Add(System.Diagnostics.Stopwatch.GetElapsedTime(at).TotalMilliseconds);
            Equal(i + 1, host.Sent.Count, "sent without waiting for a timer");
            var trace = c.Messages.Items.First(m => m.Id == host.Sent[i].Id).Trace;
            took.Add(trace.At("sending")!.Value);
        }
        took.Sort(); shut.Sort();
        Console.WriteLine($"  n=30 hand-over p50={took[15]:0.0} p95={took[28]:0.0} max={took[29]:0.0} ms; whole submit p50={shut[15]:0.0} p95={shut[28]:0.0} max={shut[29]:0.0} ms");
        Assert(took[28] < 100, "hand-over stays below 100 ms");
    }

    private static void TestNoteWaitsForTheConfirmedRelease()
    {
        using var c = WithPanel(out var host);
        host.Down = true;
        c.Input!.TextBox.Text = "hi";
        c.Input.Submit();
        Equal(0, host.Sent.Count, "not sent while the host still holds");
        Assert(host.Held && !c.InputHold.Released, "and not reported as released");
        host.Down = false;
        Until(() => host.Sent.Count == 1, "the release is retried and the note follows");
        Assert(!host.Sent[0].HeldThen, "released first");
        Equal(MessageStatus.Accepted, c.Messages.Items.Single().Status, "sent");
    }

    private static void TestEveryWayOfClosingReleasesTheHold()
    {
        foreach (var (what, close) in new (string, Action<CompanionController>)[]
        {
            ("Esc, the close button, the pet", c => c.CloseInput()),
            ("the pet's menu", c => c.HidePet()),
            ("the switch in the tray or settings", c => { c.Settings.Enabled = false; c.ApplyResident(); }),
            ("hidden behind the controller's back", c => c.Input!.Hide()),
            ("window destroyed", c => c.Input!.Dispose()),
            ("channel detached", c => c.Detach()),
            ("controller disposed", c => c.Dispose()),
        })
        {
            using var c = WithPanel(out var host);
            close(c);
            Assert(!host.Held, "released by: " + what);
        }
    }

    private static void TestTypingKeepsTheHold()
    {
        using var c = WithPanel(out var host);
        var box = c.Input!.TextBox;
        box.Text = "第一行\r\n第二行";
        c.WatchPanel(engaged: true);
        Assert(c.InputOpen && host.Held, "a new line or more text keeps it");
        // An input method composing: neither Enter nor the button sends.
        const int start = 0x010D, end = 0x010E;
        SendMessage(box.Handle, start, 0, 0);
        Assert(!box.WouldSubmit(Keys.Enter, 13), "Enter belongs to the input method");
        c.Input.Submit();
        Assert(c.InputOpen && host.Held && host.Sent.Count == 0, "still typing");
        SendMessage(box.Handle, end, 0, 0);
        c.Input.TextBox.Text = "   ";
        c.Input.Submit();
        Assert(c.InputOpen && host.Held, "a blank note is not sent and closes nothing");
    }

    [DllImport("user32.dll", EntryPoint = "SendMessageW")]
    private static extern nint SendMessage(nint window, int message, nint w, nint l);

    private static void TestALeftPanelClosesAndKeepsItsDraft()
    {
        using var c = WithPanel(out var host);
        c.WatchPanel(engaged: false);
        Assert(c.InputOpen, "a moment without focus is nothing");
        Thread.Sleep(CompanionController.BlankLeaveMs + 50);
        c.WatchPanel(engaged: false);
        Assert(!c.InputOpen && !host.Held, "a blank panel left behind closes");
        c.OpenInput();
        c.Input!.TextBox.Text = "没写完";
        c.WatchPanel(engaged: false);
        Thread.Sleep(CompanionController.BlankLeaveMs + 50);
        c.WatchPanel(engaged: false);
        Assert(c.InputOpen && host.Held, "a draft gets longer");
        c.WatchPanel(engaged: true);
        Thread.Sleep(CompanionController.DraftLeaveMs + 50);
        c.WatchPanel(engaged: false);
        Assert(c.InputOpen, "coming back starts the wait again");
        Thread.Sleep(CompanionController.DraftLeaveMs + 50);
        c.WatchPanel(engaged: false);
        Assert(!c.InputOpen && !host.Held && host.Sent.Count == 0, "left for good: closed, not sent");
        c.Input.Dispose();
        c.OpenInput();
        Equal("没写完", c.Input.TextBox.Text, "the draft survives even a lost window");
    }

    private static void TestReorderedHoldRequestsEndInTheNewestState()
    {
        using var c = WithPanel(out var host);
        host.Delay = true;
        c.CloseInput(); c.OpenInput(); c.CloseInput(); c.OpenInput(); c.CloseInput();
        Equal(5, host.Delayed.Count, "each change is asked at once");
        foreach (var request in host.Delayed.AsEnumerable().Reverse().ToList()) request.Arrive();
        Assert(!host.Held, "closed wins over late requests");
        Until(() => c.InputHold.Released, "confirmed");
        host.Delayed.Clear();
        c.OpenInput(); c.CloseInput(); c.OpenInput();
        foreach (var request in host.Delayed.AsEnumerable().Reverse().ToList()) request.Arrive();
        Assert(host.Held && !c.InputHold.Released, "a late release does not end a newer hold");
    }

    private static void TestReconnectSyncsTheRealState()
    {
        using var c = WithPanel(out var host);
        var before = host.HoldRequests;
        c.Handle(new ChannelReady());
        Assert(host.HoldRequests > before && host.Held, "open: held again after a reload");
        host.Down = true;
        c.CloseInput();
        Assert(host.Held, "the release got lost");
        host.Down = false;
        c.Handle(new ChannelReady());
        Assert(!host.Held && c.InputHold.Released, "closed: released at once after a reload");
    }

    private static void TestReleaseLeavesPauseAndTakeover()
    {
        foreach (var state in new[] { ControlState.Paused, ControlState.TakenOver })
        {
            using var c = WithPanel(out var host);
            c.RequestControl(state).GetAwaiter().GetResult();
            Until(() => c.Control == state, "host reported " + state);
            if (!c.InputOpen) c.OpenInput(); // taking over puts the panel away
            c.Input!.TextBox.Text = "补充";
            c.Input.Submit();
            Until(() => host.Sent.Count == 1, "the note goes out");
            Assert(!host.Held, "hold ended");
            Equal(state, host.State, "the user's own choice stays");
            Equal(state, c.Control, "and shows");
        }
        // A takeover the host did not take must not end the protection.
        using var failed = WithPanel(out var down);
        down.Down = true;
        failed.RequestControl(ControlState.TakenOver).GetAwaiter().GetResult();
        Assert(failed.InputOpen && down.Held, "still held");
    }

    private static void TestFailedNoteIsKeptAndSentAgainWithTheSameId()
    {
        using var c = WithPanel(out var host);
        host.Answer = () => DeliveryResult.Failed("网络错误");
        c.Input!.TextBox.Text = "别丢了我";
        c.Input.Submit();
        var note = c.Messages.Items.Single();
        Equal(MessageStatus.Failed, note.Status, "failed");
        Equal("别丢了我", note.Text, "text kept");
        host.Answer = () => DeliveryResult.Accepted("ok");
        Assert(c.Messages.Retry(note.Id), "can be sent again");
        c.OpenInput();
        c.CloseInput();
        Equal(2, host.Sent.Count, "sent again");
        Equal(host.Sent[0].Id, host.Sent[1].Id, "same request id, so the session drops a repeat");
        // Refused outright (too long): the box keeps the text and the panel stays.
        c.OpenInput();
        c.Input.TextBox.Text = new string('长', CompanionMessageQueue.TextLimit + 1);
        c.Input.Submit();
        Assert(c.InputOpen && host.Held && c.Input.TextBox.TextLength > CompanionMessageQueue.TextLimit, "nothing lost");
    }

    private static void TestQueuedNoteIsSentOnceToItsOwnSession()
    {
        using var c = WithPanel(out var host, busy: true);
        host.Answer = () => DeliveryResult.Busy("忙");
        c.Input!.TextBox.Text = "给 A 的补充";
        c.Input.Submit();
        Assert(!host.Held, "released although the session is busy");
        Equal(MessageStatus.Queued, c.Messages.Items.Single().Status, "queued");
        host.Sent.Clear();
        host.Answer = () => DeliveryResult.Accepted("ok");
        // The pet follows another session meanwhile.
        c.Settings.PinnedTerminal = "b";
        c.ApplySettings();
        // Ending the turn while the user types again must not send into a held desktop.
        c.OpenInput();
        c.Handle(Snap("a", s => s with { Busy = false, PromptSeq = 1, TurnDone = 1 }));
        Equal(0, host.Sent.Count, "waits while the panel is open");
        c.CloseInput();
        c.Handle(Snap("b", s => s));
        c.Handle(Snap("a", s => s with { Busy = false, PromptSeq = 1, TurnDone = 1 }));
        Equal(1, host.Sent.Count, "once");
        Equal("sess-a", host.Sent[0].Session, "to the session it was written for");
    }

    private static void TestChoosingASessionWorksWithThePanelOpen()
    {
        using var c = WithPanel(out var host);
        c.Settings.PinnedTerminal = "b";
        c.ApplySettings();
        Equal("a", c.Binder.Bound, "nothing but the user's own choice moves an open panel");
        var choose = typeof(CompanionController).GetMethod("ChooseSession", System.Reflection.BindingFlags.NonPublic | System.Reflection.BindingFlags.Instance)!;
        choose.Invoke(c, ["b"]);
        Equal("b", c.Binder.Bound, "the user's choice applies at once");
        c.Input!.TextBox.Text = "给 B";
        c.Input.Submit();
        Equal("sess-b", host.Sent.Single().Session, "sent there");
    }

    private static void TestShellBridgeHoldNeedsTheHostsAnswer()
    {
        var posted = new List<string>();
        var bridge = new ShellBridge(posted.Add, TimeSpan.FromMilliseconds(200));
        var events = new List<CompanionEvent>();
        bridge.Received += events.Add;
        using var empty = System.Text.Json.JsonDocument.Parse("{}");
        Task<bool> Ask(long seq) => Task.Run(() => bridge.SetInputHoldAsync("pet", seq, false, CancellationToken.None));
        bool Answered(long seq, string result)
        {
            posted.Clear();
            var asked = Ask(seq);
            for (var i = 0; i < 100 && posted.Count == 0; i++) Thread.Sleep(5);
            using var command = System.Text.Json.JsonDocument.Parse(posted.Single());
            Equal("pet", command.RootElement.GetProperty("owner").GetString(), "owner");
            Equal(seq, command.RootElement.GetProperty("seq").GetInt64(), "sequence");
            using var reply = System.Text.Json.JsonDocument.Parse($"{{\"id\":\"{command.RootElement.GetProperty("id").GetString()}\",{result}}}");
            bridge.Receive("reply", reply.RootElement);
            return asked.GetAwaiter().GetResult();
        }
        Assert(!Ask(1).GetAwaiter().GetResult(), "no page: not confirmed");
        bridge.Receive("ready", empty.RootElement);
        Assert(events.OfType<ChannelReady>().Any(), "the controller hears of a new page");
        Assert(Answered(2, """ "result":{"kind":"desktop-control","state":"paused","rev":5,"hold_seq":2}"""), "confirmed");
        Assert(events.OfType<DesktopControl>().Single() is { State: ControlState.Paused, Hold: false, Rev: 5 }, "state reported");
        Assert(!Answered(3, """ "result":{"kind":"desktop-control","state":"running","hold_seq":9}"""), "overtaken: not confirmed");
        Assert(!Answered(4, "\"error\":\"500\""), "refused: not confirmed");
        Assert(!Ask(5).GetAwaiter().GetResult(), "no answer: not confirmed");
        bridge.Receive("closed", empty.RootElement);
        Assert(!bridge.CanSend, "a closed page takes nothing");
    }

    private sealed class NullSource : ICompanionEventSource
    {
        public string Label => "test";
        public bool IsSimulated => false;
        public event Action<CompanionEvent>? Received { add { } remove { } }
        public void Dispose() { }
    }
}
