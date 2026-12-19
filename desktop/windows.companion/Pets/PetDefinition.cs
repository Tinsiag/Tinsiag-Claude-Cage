using System.Text.Json;
using System.Text.RegularExpressions;

namespace Cage.Companion.Pets;

/// <summary>Where a pet's files live and whether Cage may delete them.</summary>
public enum PetOrigin
{
    /// <summary>Copied into Cage's own pet folder; the user may remove it.</summary>
    Imported,
    /// <summary>Read in place from a folder Cage does not own, such as a development source. Never written.</summary>
    External,
}

/// <summary>
/// A pet in the Codex format: a folder with pet.json and a sprite sheet beside
/// it. Cage adds an optional cage-pet.json in folders it imported itself, for
/// the user-facing name and measured frame timing.
/// </summary>
public sealed record PetDefinition(
    string Id,
    string DisplayName,
    string Description,
    string Directory,
    string SpritesheetPath,
    PetOrigin Origin,
    IReadOnlyDictionary<string, int> FrameDurationsMs)
{
    public const string ManifestFile = "pet.json";
    public const string CageSidecarFile = "cage-pet.json";
    public const long ManifestLimit = 64 << 10;
    public const long SpritesheetLimit = 16 << 20;

    private static readonly Regex IdPattern = new("^[a-z0-9][a-z0-9._-]{0,63}$", RegexOptions.CultureInvariant);
    private static readonly Regex RelativePathPattern = new(@"^[A-Za-z0-9 _.\-()一-鿿]+(/[A-Za-z0-9 _.\-()一-鿿]+)*$", RegexOptions.CultureInvariant);
    private static readonly string[] ImageExtensions = [".webp", ".png"];

    public override string ToString() => DisplayName == Id ? DisplayName : $"{DisplayName}（{Id}）";

    /// <summary>Reads and checks a pet folder. Only pet.json, cage-pet.json and the declared image are read.</summary>
    public static PetDefinition Load(string directory, PetOrigin origin)
    {
        directory = Path.GetFullPath(directory);
        var manifest = Path.Combine(directory, ManifestFile);
        RequireRegularFile(manifest, ManifestLimit, "pet.json");
        using var document = ParseObject(File.ReadAllBytes(manifest), "pet.json");
        var root = document.RootElement;
        var id = RequiredString(root, "id", 64);
        if (!IdPattern.IsMatch(id)) throw new InvalidDataException("pet.json 的 id 只能包含小写字母、数字、点、下划线和连字符");
        var displayName = OptionalString(root, "displayName", 64) ?? id;
        var description = OptionalString(root, "description", 500) ?? "";
        var relative = RequiredString(root, "spritesheetPath", 260);
        var spritesheet = ResolveInside(directory, relative);
        RequireRegularFile(spritesheet, SpritesheetLimit, "精灵图");

        var durations = new Dictionary<string, int>(StringComparer.Ordinal);
        var sidecar = Path.Combine(directory, CageSidecarFile);
        if (File.Exists(sidecar))
        {
            RequireRegularFile(sidecar, ManifestLimit, CageSidecarFile);
            using var extra = ParseObject(File.ReadAllBytes(sidecar), CageSidecarFile);
            if (OptionalString(extra.RootElement, "displayName", 64) is { Length: > 0 } alias) displayName = alias;
            if (extra.RootElement.TryGetProperty("frameDurationsMs", out var timing) && timing.ValueKind == JsonValueKind.Object)
                foreach (var property in timing.EnumerateObject())
                    if (CodexLayout.Index(property.Name) >= 0 && property.Value.TryGetInt32(out var ms) && ms is >= 20 and <= 2000)
                        durations[property.Name] = ms;
        }
        return new PetDefinition(id, displayName, description, directory, spritesheet, origin, durations);
    }

    /// <summary>
    /// Resolves a manifest-relative path, refusing anything that could leave the
    /// pet folder or name something other than a sprite image.
    /// </summary>
    public static string ResolveInside(string directory, string relative)
    {
        if (string.IsNullOrWhiteSpace(relative) || relative.Contains('\\') || relative.Contains(':') || relative.StartsWith('/')
            || Path.IsPathRooted(relative) || !RelativePathPattern.IsMatch(relative)
            || relative.Split('/').Any(part => part is "." or ".." || part.Trim() != part || part.EndsWith('.')))
            throw new InvalidDataException("spritesheetPath 必须是桌宠目录内的相对路径");
        if (!ImageExtensions.Contains(Path.GetExtension(relative).ToLowerInvariant()))
            throw new InvalidDataException("spritesheetPath 只能指向 .webp 或 .png 图片");
        var root = Path.GetFullPath(directory).TrimEnd(Path.DirectorySeparatorChar) + Path.DirectorySeparatorChar;
        var full = Path.GetFullPath(Path.Combine(root, relative.Replace('/', Path.DirectorySeparatorChar)));
        if (!full.StartsWith(root, StringComparison.OrdinalIgnoreCase)) throw new InvalidDataException("spritesheetPath 超出了桌宠目录");
        return full;
    }

    internal static void RequireRegularFile(string path, long limit, string label)
    {
        var info = new FileInfo(path);
        if (!info.Exists) throw new FileNotFoundException($"找不到{label}", path);
        if (info.Attributes.HasFlag(FileAttributes.ReparsePoint)) throw new InvalidDataException($"{label}不能是链接");
        if (info.Length == 0 || info.Length > limit) throw new InvalidDataException($"{label}大小 {info.Length} 字节超出限制");
    }

    private static JsonDocument ParseObject(byte[] data, string label)
    {
        JsonDocument document;
        try { document = JsonDocument.Parse(data, new JsonDocumentOptions { MaxDepth = 8, AllowTrailingCommas = true, CommentHandling = JsonCommentHandling.Skip }); }
        catch (JsonException error) { throw new InvalidDataException($"{label} 不是有效的 JSON：{error.Message}"); }
        if (document.RootElement.ValueKind != JsonValueKind.Object) { document.Dispose(); throw new InvalidDataException($"{label} 必须是 JSON 对象"); }
        return document;
    }

    private static string RequiredString(JsonElement root, string name, int limit) =>
        OptionalString(root, name, limit) is { Length: > 0 } value ? value : throw new InvalidDataException($"pet.json 缺少 {name}");

    private static string? OptionalString(JsonElement root, string name, int limit)
    {
        if (!root.TryGetProperty(name, out var value) || value.ValueKind == JsonValueKind.Null) return null;
        if (value.ValueKind != JsonValueKind.String) throw new InvalidDataException($"{name} 必须是字符串");
        var text = value.GetString()!.Trim();
        if (text.Length > limit || text.Any(char.IsControl)) throw new InvalidDataException($"{name} 过长或包含控制字符");
        return text;
    }
}
