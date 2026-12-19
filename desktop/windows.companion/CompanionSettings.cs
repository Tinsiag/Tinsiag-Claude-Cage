using System.Text.Json;
using System.Text.Json.Serialization;

namespace Cage.Companion;

public enum CompanionTheme { System, Light, Dark }

/// <summary>Which monitors get the glow.</summary>
public enum AmbientDisplayMode { Controlled, Primary, All }

/// <summary>The glow's colours: following the control state, or one fixed family.</summary>
public enum AmbientTheme { State, Blue, Lavender, Aqua }

/// <summary>What the user chose, saved as JSON in the companion's data folder.</summary>
public sealed class CompanionSettings
{
    /// <summary>
    /// Keep the pet on the desktop all the time (the Cage switch, like Codex's
    /// pet switch). When off, the pet appears only while Claude controls the computer.
    /// </summary>
    public bool Enabled { get; set; }
    public string? PetId { get; set; }
    /// <summary>Pet width in logical pixels (64–192); height follows the sheet's cell ratio.</summary>
    public int PetWidth { get; set; } = 96;
    public double AnimationSpeed { get; set; } = 1.0;
    /// <summary>Pet opacity, 0.4–1.</summary>
    public double PetOpacity { get; set; } = 1.0;
    /// <summary>The pet's animation follows Claude's work; off keeps it idle.</summary>
    public bool FollowWork { get; set; } = true;
    public bool NotifyCompletion { get; set; } = true;
    public bool NotifyApproval { get; set; } = true;
    public bool AllowMessages { get; set; } = true;
    public bool RememberPosition { get; set; } = true;
    /// <summary>Stop every animation timer while the pet is hidden (always the case; kept for the setting's display).</summary>
    public bool StopWhenHidden { get; set; } = true;
    public BindingMode Binding { get; set; } = BindingMode.Auto;
    /// <summary>The terminal of the pinned session.</summary>
    public string? PinnedTerminal { get; set; }
    public bool AllowSessionSwitch { get; set; } = true;
    public bool WarnUnbound { get; set; } = true;
    public int AnimationDwellMs { get; set; } = 600;
    public bool ShowBubble { get; set; } = true;
    public bool AutoAvoid { get; set; } = true;
    public CompanionTheme Theme { get; set; } = CompanionTheme.System;

    /// <summary>What these settings mean; see Migrate.</summary>
    public int Version { get; set; } = CurrentVersion;
    internal const int CurrentVersion = 2;

    public bool AmbientEnabled { get; set; } = true;
    public AmbientStrength AmbientStrength { get; set; } = AmbientStrength.Standard;
    /// <summary>Multiplies the glow's opacity (0.3–1.6).</summary>
    public double AmbientBrightness { get; set; } = 1.0;
    /// <summary>Soft glow width in logical pixels (8–60).</summary>
    public double AmbientWidth { get; set; } = 30;
    /// <summary>Edge line width in logical pixels (1–8).</summary>
    public double AmbientLineWidth { get; set; } = 4.0;
    public double BreathePeriodSeconds { get; set; } = 4.0;
    public double FlowPeriodSeconds { get; set; } = 12.0;
    /// <summary>Custom palette (three #RRGGBB); null follows the control state.</summary>
    public string[]? AmbientColors { get; set; }
    public AmbientDisplayMode AmbientDisplays { get; set; } = AmbientDisplayMode.Controlled;
    public AmbientTheme AmbientTheme { get; set; } = AmbientTheme.State;

    /// <summary>A drawn pointer shows where Claude moves and clicks.</summary>
    public bool PointerEnabled { get; set; } = true;
    public bool PointerLabel { get; set; } = true;
    public bool PointerTrail { get; set; } = true;
    public bool PointerRipple { get; set; } = true;
    public bool PointerDrag { get; set; } = true;
    public bool PointerScroll { get; set; } = true;
    /// <summary>Height in logical pixels (18–56).</summary>
    public double PointerSize { get; set; } = 29;
    public PointerColor PointerColor { get; set; } = PointerColor.Violet;
    /// <summary>0.4–1.</summary>
    public double PointerOpacity { get; set; } = 1.0;

    /// <summary>Monitor device the glow and pet use when no control target is known; null is the primary.</summary>
    public string? Display { get; set; }

    /// <summary>Keep the overlays out of screenshots, so Claude does not see its own companion.</summary>
    public bool ExcludeFromCapture { get; set; } = true;

    /// <summary>Last place the user dragged the pet: monitor device and offset from its work area's bottom-right, in logical pixels.</summary>
    public string? PetDisplay { get; set; }
    public int? PetOffsetRight { get; set; }
    public int? PetOffsetBottom { get; set; }

    [JsonIgnore] public string? Path { get; private set; }

    private static readonly JsonSerializerOptions Options = new() { WriteIndented = true, Converters = { new JsonStringEnumConverter() } };

    public static CompanionSettings Load(string path)
    {
        CompanionSettings settings;
        try { settings = File.Exists(path) ? Read(File.ReadAllText(path)) : new(); }
        catch (Exception error) when (error is JsonException or IOException or UnauthorizedAccessException) { settings = new(); }
        settings.Path = path;
        settings.Normalize();
        return settings;
    }

    private static CompanionSettings Read(string json)
    {
        var settings = JsonSerializer.Deserialize<CompanionSettings>(json, Options) ?? new();
        using var saved = JsonDocument.Parse(json);
        if (!saved.RootElement.TryGetProperty(nameof(Version), out _)) settings.Migrate();
        settings.Version = CurrentVersion;
        return settings;
    }

    /// <summary>
    /// Files of the first version carry no Version. A glow left at that
    /// version's defaults gets the new ones; one that the user tuned keeps its
    /// sizes and its look.
    /// </summary>
    private void Migrate()
    {
        if (AmbientWidth == 18 && AmbientLineWidth == 2) SetStrength(AmbientStrength.Standard);
        else AmbientStrength = AmbientStrength.Gentle;
    }

    /// <summary>Chooses a strength with the sizes that belong to it.</summary>
    public void SetStrength(AmbientStrength strength)
    {
        AmbientStrength = strength;
        (AmbientWidth, AmbientLineWidth) = strength switch
        {
            AmbientStrength.Gentle => (18, 2),
            AmbientStrength.Vivid => (36, 5),
            _ => (30, 4),
        };
    }

    /// <summary>The glow's and Claude's pointer's settings back to the defaults; the pet's stay.</summary>
    public void ResetVisuals()
    {
        var defaults = new CompanionSettings();
        foreach (var property in typeof(CompanionSettings).GetProperties().Where(p => p.CanWrite && (p.Name.StartsWith("Ambient", StringComparison.Ordinal)
            || p.Name.StartsWith("Pointer", StringComparison.Ordinal) || p.Name is nameof(BreathePeriodSeconds) or nameof(FlowPeriodSeconds))))
            property.SetValue(this, property.GetValue(defaults));
    }

    private static readonly object SaveLock = new();

    /// <summary>
    /// Writes the whole current state atomically. Saves are serialized, and
    /// each writes the object's state at that moment, so a later change is
    /// never overwritten by an earlier save.
    /// </summary>
    public void Save()
    {
        if (Path == null) return;
        lock (SaveLock)
        {
            Normalize();
            Directory.CreateDirectory(System.IO.Path.GetDirectoryName(Path)!);
            var temporary = Path + "." + Environment.ProcessId + ".tmp";
            File.WriteAllText(temporary, JsonSerializer.Serialize(this, Options));
            File.Move(temporary, Path, overwrite: true);
        }
    }

    /// <summary>Everything but the pet choice and the save location back to defaults.</summary>
    public void Reset()
    {
        var defaults = new CompanionSettings();
        foreach (var property in typeof(CompanionSettings).GetProperties().Where(p => p.CanWrite && p.Name is not (nameof(PetId) or nameof(Path) or nameof(Enabled) or nameof(PinnedTerminal))))
            property.SetValue(this, property.GetValue(defaults));
    }

    public void Normalize()
    {
        PetWidth = Math.Clamp(PetWidth, 64, 192);
        AnimationSpeed = Math.Clamp(double.IsFinite(AnimationSpeed) ? AnimationSpeed : 1, 0.25, 3);
        PetOpacity = Math.Clamp(double.IsFinite(PetOpacity) ? PetOpacity : 1, 0.4, 1);
        AnimationDwellMs = Math.Clamp(AnimationDwellMs, 0, 3000);
        AmbientBrightness = Math.Clamp(double.IsFinite(AmbientBrightness) ? AmbientBrightness : 1, 0.3, 1.6);
        AmbientWidth = Math.Clamp(double.IsFinite(AmbientWidth) ? AmbientWidth : 30, 8, 60);
        AmbientLineWidth = Math.Clamp(double.IsFinite(AmbientLineWidth) ? AmbientLineWidth : 4, 1, 8);
        PointerSize = Math.Clamp(double.IsFinite(PointerSize) ? PointerSize : 29, 18, 56);
        PointerOpacity = Math.Clamp(double.IsFinite(PointerOpacity) ? PointerOpacity : 1, 0.4, 1);
        BreathePeriodSeconds = Math.Clamp(double.IsFinite(BreathePeriodSeconds) ? BreathePeriodSeconds : 4, 1.5, 10);
        FlowPeriodSeconds = Math.Clamp(double.IsFinite(FlowPeriodSeconds) ? FlowPeriodSeconds : 12, 4, 30);
        if (AmbientColors is { Length: not 3 } || AmbientColors?.Any(c => !TryParseColor(c, out _)) == true) AmbientColors = null;
    }

    public static bool TryParseColor(string? text, out Color color)
    {
        color = Color.Empty;
        if (text is not { Length: 7 } || text[0] != '#' || !int.TryParse(text.AsSpan(1), System.Globalization.NumberStyles.HexNumber, null, out var rgb)) return false;
        color = Color.FromArgb(255, (rgb >> 16) & 255, (rgb >> 8) & 255, rgb & 255);
        return true;
    }

    public static string ToHex(Color color) => $"#{color.R:X2}{color.G:X2}{color.B:X2}";
}
