using Cage.Companion;
using Cage.Companion.Pets;

namespace Cage.Companion.Dev;

/// <summary>Options from the command line or scripts/run-companion-dev.ps1.</summary>
public sealed record DevOptions(string DataDirectory, string? PetDirectory, string? PetName, string? GifDirectory, bool Import,
    bool Workflow, bool SelfTest, int ExitAfterSeconds, bool? ExcludeFromCapture, bool PointerCheck = false, Point? RealClick = null)
{
    public static DevOptions Parse(string[] args)
    {
        string? Value(string name) { var i = Array.IndexOf(args, name); return i >= 0 && i + 1 < args.Length ? args[i + 1] : null; }
        var data = Value("--data-dir") ?? Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData), "Cage", "companion-dev");
        var exit = int.TryParse(Value("--exit-after"), out var seconds) ? seconds : 0;
        bool? exclude = args.Contains("--capture-visible") ? false : args.Contains("--capture-excluded") ? true : null;
        return new DevOptions(Path.GetFullPath(data), Value("--pet-dir"), Value("--pet-name"), Value("--gif-dir"), args.Contains("--import"),
            args.Contains("--workflow"), args.Contains("--self-test"), exit, exclude, args.Contains("--pointer-check"),
            Value("--real-click")?.Split(',') is [var x, var y] && int.TryParse(x, out var px) && int.TryParse(y, out var py) ? new Point(px, py) : null);
    }
}

internal static class Program
{
    [STAThread]
    private static int Main(string[] args)
    {
        var options = DevOptions.Parse(args);
        // One harness at a time; this does not touch Cage's own instance lock.
        using var mutex = new Mutex(true, @"Local\Cage-Companion-Dev", out var first);
        if (!first)
        {
            MessageBox.Show("Cage Companion 开发调试程序已经在运行。", "Cage Companion");
            return 1;
        }
        ApplicationConfiguration.Initialize();
        Directory.CreateDirectory(options.DataDirectory);
        var settings = CompanionSettings.Load(Path.Combine(options.DataDirectory, "settings.json"));
        if (options.ExcludeFromCapture is bool exclude) settings.ExcludeFromCapture = exclude;
        var pets = new CodexPetProvider(Path.Combine(options.DataDirectory, "pets"));
        string? startupPet = null;
        var startupProblems = new List<string>();
        if (options.PetDirectory != null)
        {
            try
            {
                var pet = options.Import
                    ? pets.Import(options.PetDirectory, options.PetName, options.GifDirectory)
                    : pets.AddExternal(options.PetDirectory, options.PetName, options.GifDirectory);
                startupPet = pet.Id;
            }
            catch (Exception error) when (error is IOException or InvalidDataException or UnauthorizedAccessException)
            {
                startupProblems.Add("无法加载 --pet-dir：" + error.Message);
            }
        }
        using var panel = new DevControlPanel(options, settings, pets, startupPet ?? settings.PetId, startupProblems);
        Application.Run(panel);
        return 0;
    }
}
