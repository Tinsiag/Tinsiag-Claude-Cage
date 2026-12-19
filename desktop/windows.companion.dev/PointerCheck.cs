using System.Diagnostics;
using System.Runtime.InteropServices;
using System.Text.Json;
using Cage.Companion;

namespace Cage.Companion.Dev;

/// <summary>
/// Runs the installed desktop-control plugin as Cage does (it is only
/// started, never changed) against a window of this harness that covers the
/// screen, and compares three places for every action: where the window got
/// the real input, where the companion worked out that it would go, and where
/// the drawn pointer's tip is in a picture of the screen.
/// </summary>
internal sealed class PointerCheck(CompanionController controller, Action<string> log, string output)
{
    private sealed class Plugin : IDisposable
    {
        private readonly Process process;
        private int id;

        public Plugin(string folder)
        {
            process = Process.Start(new ProcessStartInfo("powershell.exe", ["-NoLogo", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", Path.Combine(folder, "server.ps1")])
            {
                RedirectStandardInput = true, RedirectStandardOutput = true, RedirectStandardError = true, UseShellExecute = false, CreateNoWindow = true, WorkingDirectory = folder,
                StandardInputEncoding = new System.Text.UTF8Encoding(false), StandardOutputEncoding = System.Text.Encoding.UTF8,
            })!;
            process.ErrorDataReceived += (_, _) => { };
            process.BeginErrorReadLine();
        }

        public async Task<(string Text, bool Error)> Call(string tool, object arguments)
        {
            await process.StandardInput.WriteLineAsync(JsonSerializer.Serialize(new { jsonrpc = "2.0", id = ++id, method = "tools/call", @params = new { name = tool, arguments } }));
            await process.StandardInput.FlushAsync();
            using var reply = JsonDocument.Parse(await process.StandardOutput.ReadLineAsync() ?? throw new IOException("plugin ended"));
            var result = reply.RootElement.GetProperty("result");
            var text = string.Join("\n", result.GetProperty("content").EnumerateArray().Where(c => c.GetProperty("type").GetString() == "text").Select(c => c.GetProperty("text").GetString()));
            return (text, result.TryGetProperty("isError", out var e) && e.GetBoolean());
        }

        public void Dispose() { try { process.StandardInput.Close(); if (!process.WaitForExit(3000)) process.Kill(); } catch (InvalidOperationException) { } process.Dispose(); }
    }

    private sealed class Board : Form
    {
        public List<(string Kind, Point At, MouseButtons Button, int Amount)> Seen { get; } = [];
        public Board(Rectangle bounds)
        {
            FormBorderStyle = FormBorderStyle.None; StartPosition = FormStartPosition.Manual; AutoScaleMode = AutoScaleMode.None;
            Bounds = bounds; BackColor = Color.White; TopMost = true; ShowInTaskbar = false; DoubleBuffered = true; Text = "Cage 指针精度测试";
            MouseDown += (_, e) => Seen.Add(("down", PointToScreen(e.Location), e.Button, e.Clicks));
            MouseUp += (_, e) => Seen.Add(("up", PointToScreen(e.Location), e.Button, 1));
            MouseWheel += (_, e) => Seen.Add(("wheel", PointToScreen(e.Location), e.Button, e.Delta));
        }
        protected override CreateParams CreateParams { get { var p = base.CreateParams; p.ExStyle |= 0x80; return p; } }
    }

    [DllImport("user32.dll")] private static extern IntPtr WindowFromPoint(Point p);
    [DllImport("user32.dll")] private static extern IntPtr GetForegroundWindow();

    private long call = 1000;
    private PointerShot? shot;
    private Plugin plugin = null!;

    private async Task<(bool Error, double Ms)> Act(string tool, object arguments, PointerAction action)
    {
        var id = ++call;
        controller.Handle(new DesktopCall(id, "desktop-control", tool, "started", false, "", action with { Shot = shot }));
        var at = Stopwatch.GetTimestamp();
        var (_, error) = await plugin.Call(tool, arguments);
        var ms = Stopwatch.GetElapsedTime(at).TotalMilliseconds;
        controller.Handle(new DesktopCall(id, "desktop-control", tool, error ? "failed" : "completed", false, "", action with { Shot = shot }));
        return (error, ms);
    }

    private static Bitmap Capture(Rectangle area)
    {
        var bitmap = new Bitmap(area.Width, area.Height);
        using var g = Graphics.FromImage(bitmap);
        g.CopyFromScreen(area.Location, Point.Empty, area.Size);
        return bitmap;
    }

    /// <summary>The topmost-leftmost pixel of the arrow's fill or outline against a plain dark ground.</summary>
    private static Point? VisualTip(Point target, Color ground)
    {
        var area = new Rectangle(target.X - 12, target.Y - 12, 40, 40);
        using var picture = Capture(area);
        Point? best = null;
        for (var y = 0; y < area.Height; y++)
            for (var x = 0; x < area.Width; x++)
            {
                var c = picture.GetPixel(x, y);
                // White outline: much brighter than the ground in every channel.
                if (c.R < ground.R + 110 || c.G < ground.G + 110 || c.B < ground.B + 110) continue;
                var p = new Point(area.X + x, area.Y + y);
                if (best is not { } b || p.X + p.Y < b.X + b.Y) best = p;
            }
        return best;
    }

    /// <summary>One real click on the desktop as it is, at a position in the plugin's picture; the overlays stay a moment to be looked at.</summary>
    public async Task ClickOnce(string folder, Point at)
    {
        using var server = plugin = new Plugin(folder);
        controller.Handle(new DesktopCall(++call, "desktop-control", "screenshot", "started", false));
        await plugin.Call("screenshot", new { });
        controller.Handle(new DesktopCall(call, "desktop-control", "screenshot", "completed", false));
        var (error, ms) = await Act("click", new { x = at.X, y = at.Y }, new PointerAction("click", 0, at.X, at.Y, Button: "left"));
        log($"真实点击 {at}：{(error ? "失败" : "完成")}，{ms:0} ms");
        Directory.CreateDirectory(output);
        for (var i = 1; i <= 3; i++)
        {
            await Task.Delay(i == 1 ? 130 : 900);
            using var whole = Capture(controller.Displays.Primary.Bounds);
            using var small = new Bitmap(whole, new Size(1920, 1920 * whole.Height / whole.Width));
            small.Save(Path.Combine(output, $"real-click-{i}.png"));
        }
    }

    public async Task<object> Run(string folder)
    {
        Directory.CreateDirectory(output);
        var display = controller.Displays.Primary;
        var settings = controller.Settings;
        var before = settings.ExcludeFromCapture;
        settings.ExcludeFromCapture = false;
        controller.ApplySettings();
        controller.CloseAll();
        using var board = new Board(display.Bounds);
        board.Show();
        board.Activate();
        using var server = plugin = new Plugin(folder);
        var rows = new List<object>();
        var problems = new List<string>();
        try
        {
            var (text, failed) = await plugin.Call("screenshot", new { });
            var m = System.Text.RegularExpressions.Regex.Match(text, @"Display (\d+): (\d+)x(\d+) pixels, showing the area of (\d+)x(\d+) at \((-?\d+), (-?\d+)\)");
            if (failed || !m.Success) throw new InvalidOperationException("screenshot: " + text);
            int N(int i) => int.Parse(m.Groups[i].Value);
            shot = new PointerShot(N(2), N(3), N(6), N(7), N(4), N(5));
            log($"截图坐标系 {shot}，默认推算 {PointerCoordinateMapper.DefaultShot(display.Bounds)}，缩放 {display.Scale:P0}");
            if (shot != PointerCoordinateMapper.DefaultShot(display.Bounds)) problems.Add("default geometry differs from the plugin's");

            double w = shot.Width, h = shot.Height;
            board.BackColor = Color.FromArgb(30, 34, 40);
            settings.PointerRipple = settings.PointerTrail = settings.PointerLabel = false; // only the arrow, for the picture
            settings.AmbientEnabled = false;
            controller.ApplySettings();
            (double X, double Y)[] points = [(w / 2, h / 2), (3, 3), (w - 40, 3), (3, h - 40), (w - 1, h - 1), (w * 0.25, h * 0.3), (w * 0.77, h * 0.41), (w * 0.333, h * 0.871), (211.5, 97.25)];
            foreach (var (x, y) in points)
            {
                board.Seen.Clear();
                var target = PointerCoordinateMapper.Map(shot, x, y);
                var (error, ms) = await Act("click", new { x, y }, new PointerAction("click", 0, x, y, Button: "left"));
                await Task.Delay(450);
                var got = board.Seen.FirstOrDefault(s => s.Kind == "down");
                var tip = controller.Pointer.Tip;
                var seen = display.Bounds.Contains(new Rectangle(target.X, target.Y, 40, 40)) ? VisualTip(target, board.BackColor) : null;
                int Off(Point? p) => p is { } q ? Math.Max(Math.Abs(q.X - target.X), Math.Abs(q.Y - target.Y)) : -1;
                rows.Add(new { x, y, target = $"{target.X},{target.Y}", real = got.Kind == null ? null : $"{got.At.X},{got.At.Y}", realOffset = got.Kind == null ? -1 : Off(got.At), tipOffset = Off(tip), pictureOffset = Off(seen), callMs = Math.Round(ms) });
                if (error || got.Kind == null || Off(got.At) > 0 || Off(tip) > 0 || Off(seen) > 3) problems.Add($"click {x},{y}: target {target}, real {(got.Kind == null ? "none" : got.At)}, tip {tip}, picture {seen}");
                if (WindowFromPoint(target) != board.Handle) problems.Add($"something covers {target}");
            }

            // Every kind of action once, with pictures on light and dark ground.
            settings.PointerRipple = settings.PointerTrail = settings.PointerLabel = settings.AmbientEnabled = true;
            controller.ApplySettings();
            async Task Picture(string name, double x, double y, int after, int reach = 260)
            {
                await Task.Delay(after);
                var p = PointerCoordinateMapper.Map(shot!, x, y);
                using var picture = Capture(Rectangle.Intersect(display.Bounds, new Rectangle(p.X - reach, p.Y - reach * 2 / 3, reach * 2, reach * 4 / 3)));
                picture.Save(Path.Combine(output, $"pointer-{name}.png"));
            }
            async Task Step(string name, string tool, object arguments, PointerAction action, Func<bool> ok, int after = 150, int reach = 260)
            {
                board.Seen.Clear();
                var picture = Picture(name + "-during", action.X ?? w / 2, action.Y ?? h / 2, 70, reach);
                var (error, ms) = await Act(tool, arguments, action);
                await picture;
                await Picture(name, action.ToX ?? action.X ?? w / 2, action.ToY ?? action.Y ?? h / 2, after, reach);
                await Task.Delay(500);
                rows.Add(new { name, callMs = Math.Round(ms), got = string.Join(" ", board.Seen.Select(s => $"{s.Kind}@{s.At.X},{s.At.Y}/{s.Button}/{s.Amount}")) });
                if (error || !ok()) problems.Add(name + " did not arrive as expected");
            }
            foreach (var ground in new[] { Color.White, Color.FromArgb(30, 34, 40) })
            {
                board.BackColor = ground;
                var tag = ground == Color.White ? "light-" : "dark-";
                double x = w * 0.4, y = h * 0.4;
                await Step(tag + "click", "click", new { x, y }, new("click", 0, x, y, Button: "left"), () => board.Seen.Any(s => s.Kind == "down" && s.Button == MouseButtons.Left));
                await Step(tag + "double", "click", new { x = x + 90, y, count = 2 }, new("click", 0, x + 90, y, Button: "left", Count: 2), () => board.Seen.Any(s => s.Amount == 2), 220);
                await Step(tag + "right", "click", new { x = x + 180, y, button = "right" }, new("click", 0, x + 180, y, Button: "right"), () => board.Seen.Any(s => s.Button == MouseButtons.Right));
                await Step(tag + "drag", "drag", new { from_x = x, from_y = y + 60, to_x = x + 200, to_y = y + 130 }, new("drag", 0, x, y + 60, x + 200, y + 130, "left"),
                    () => board.Seen.Any(s => s.Kind == "down" && s.At == PointerCoordinateMapper.Map(shot, x, y + 60)) && board.Seen.Any(s => s.Kind == "up" && s.At == PointerCoordinateMapper.Map(shot, x + 200, y + 130)), 130, 700);
                await Step(tag + "scroll", "scroll", new { x, y, down = 3 }, new("scroll", 0, x, y, Down: 3), () => board.Seen.Any(s => s.Kind == "wheel" && s.Amount < 0), 260);
                await Step(tag + "down", "mouse_down", new { }, new("down", 0, Button: "left"), () => board.Seen.Any(s => s.Kind == "down"), 200);
                await Step(tag + "up", "mouse_up", new { }, new("up", 0, Button: "left"), () => board.Seen.Any(s => s.Kind == "up"));
                await Step(tag + "edge", "click", new { x = w - 6, y = h - 6 }, new("click", 0, w - 6, h - 6, Button: "left"), () => board.Seen.Count > 0);
                using (var whole = Capture(display.Bounds))
                using (var small = new Bitmap(whole, new Size(1600, 1600 * whole.Height / whole.Width))) small.Save(Path.Combine(output, $"screen-{tag}glow.png"));
                using (var corner = Capture(new Rectangle(display.Bounds.X, display.Bounds.Y, 400, 260))) corner.Save(Path.Combine(output, $"corner-{tag}glow.png"));
            }

            // The user's own mouse, with no call running, moves nothing of ours.
            var rested = controller.Pointer.Tip;
            await plugin.Call("move_pointer", new { x = w * 0.6, y = h * 0.6 }); // not reported to the companion
            await Task.Delay(300);
            if (controller.Pointer.Tip != rested) problems.Add("followed the system pointer without a call");
            if (GetForegroundWindow() != board.Handle) problems.Add("an overlay took the focus");

            // Pause hides at once, and a call that ends later marks nothing.
            controller.Handle(new DesktopCall(++call, "desktop-control", "click", "started", false, "", new PointerAction("click", 0, 300, 300, Shot: shot, Button: "left")));
            controller.Handle(new DesktopControl(ControlState.Paused, false));
            if (controller.Pointer.Visible) problems.Add("visible while paused");
            controller.Handle(new DesktopCall(call, "desktop-control", "click", "completed", false, "", new PointerAction("click", 0, 300, 300, Shot: shot, Button: "left")));
            if (controller.Pointer.Visible || controller.Pointer.Effects.Count > 0) problems.Add("marked a click while paused");
            controller.Handle(new DesktopControl(ControlState.Running, false));

            // Kept out of the pictures Claude gets.
            settings.ExcludeFromCapture = true;
            controller.ApplySettings();
            var c = PointerCoordinateMapper.Map(shot, w / 2, h / 2);
            await Act("move_pointer", new { x = w / 2, y = h / 2 }, new PointerAction("move", 0, w / 2, h / 2));
            await Task.Delay(400);
            using (var hidden = Capture(new Rectangle(c.X - 100, c.Y - 100, 300, 300)))
            using (var strip = Capture(new Rectangle(display.Bounds.X + 600, display.Bounds.Y, 200, 20)))
            {
                var left = 0;
                foreach (var picture in new[] { hidden, strip })
                    for (var y = 0; y < picture.Height; y++) for (var x = 0; x < picture.Width; x++) if (picture.GetPixel(x, y).ToArgb() != board.BackColor.ToArgb()) left++;
                rows.Add(new { excluded = true, visible = controller.Pointer.Visible, pixelsLeft = left });
                if (left > 0) problems.Add($"{left} overlay pixels in a screenshot");
            }
            rows.Add(await Cost(board));
        }
        finally
        {
            board.Close();
            controller.CloseAll();
            settings.ExcludeFromCapture = before;
            settings.PointerRipple = settings.PointerTrail = settings.PointerLabel = settings.AmbientEnabled = true;
            controller.ApplySettings();
        }
        foreach (var problem in problems) log("✗ " + problem);
        log(problems.Count == 0 ? "指针精度测试全部通过" : $"指针精度测试有 {problems.Count} 个问题");
        return new { display = display.ToString(), shot, problems, rows };
    }

    /// <summary>Processor time of one core while idle, with the glow, and with a pointer that keeps moving.</summary>
    private async Task<object> Cost(Form board)
    {
        var process = Process.GetCurrentProcess();
        async Task<double> Share(int ms)
        {
            process.Refresh();
            var cpu = process.TotalProcessorTime; var at = Stopwatch.GetTimestamp();
            await Task.Delay(ms);
            process.Refresh();
            return Math.Round((process.TotalProcessorTime - cpu).TotalMilliseconds / Stopwatch.GetElapsedTime(at).TotalMilliseconds * 100, 1);
        }
        controller.CloseAll();
        await Task.Delay(500);
        (uint, uint, int, double) Objects() { process.Refresh(); var (gdi, user) = CompanionDiagnostics.GuiResources(); return (gdi, user, process.HandleCount, Math.Round(process.PrivateMemorySize64 / 1048576.0, 1)); }
        var before = Objects();
        var idle = await Share(3000);
        controller.PreviewAmbient(AmbientMode.Pointer);
        await Task.Delay(500);
        var frames = controller.Ambient.FramesDrawn;
        var glow = await Share(5000);
        var fps = (controller.Ambient.FramesDrawn - frames) / 5.0;
        var frameMs = Math.Round(controller.Ambient.LastFrameMs, 2);
        var glowMemory = Objects();
        controller.PreviewAmbient(AmbientMode.Off);
        await Task.Delay(900);
        double moving;
        var pointerFrames = controller.Pointer.FramesDrawn;
        {
            var stop = false;
            async Task Move()
            {
                for (var i = 0; !stop; i++)
                {
                    var a = new PointerAction("click", 0, 100 + i * 337 % 1300, 100 + i * 211 % 650, Shot: shot, Button: "left");
                    controller.Pointer.Begin(90000 + i, a, PointerCoordinateMapper.Plan(a, controller.Displays.Displays)!);
                    await Task.Delay(260);
                    controller.Pointer.Complete(90000 + i, a, PointerCoordinateMapper.Plan(a, controller.Displays.Displays)!);
                    await Task.Delay(60);
                }
            }
            var mover = Move();
            moving = await Share(5000);
            stop = true;
            await mover;
        }
        var pointerFps = (controller.Pointer.FramesDrawn - pointerFrames) / 5.0;
        for (var i = 0; i < 60; i++) { controller.PreviewPointer(); await Task.Delay(15); controller.CloseAll(); }
        for (var i = 0; i < 20; i++) { controller.PreviewAmbient(AmbientMode.Pointer); await Task.Delay(10); controller.CloseAll(); }
        GC.Collect(); GC.WaitForPendingFinalizers();
        await Task.Delay(500);
        return new { cpuPercentOfOneCore = new { idle, glow, pointer = moving }, glowFps = fps, glowFrameMs = frameMs, pointerFps, objects = new { before = before.ToString(), glow = glowMemory.ToString(), afterToggling = Objects().ToString() } };
    }
}
