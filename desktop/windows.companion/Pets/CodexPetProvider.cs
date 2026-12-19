using System.Drawing.Imaging;
using System.Text.Json;

namespace Cage.Companion.Pets;

/// <summary>A source of pets the user can choose from.</summary>
public interface IPetProvider
{
    IReadOnlyList<PetDefinition> List();
    PetDefinition? Find(string id);
}

/// <summary>
/// Pets in the Codex folder format. Imported pets are copied into Cage's own
/// folder (only pet.json and the declared image); external folders are read in
/// place and never written or deleted.
/// </summary>
public sealed class CodexPetProvider : IPetProvider
{
    private readonly List<PetDefinition> external = [];

    public CodexPetProvider(string root)
    {
        Root = Path.GetFullPath(root);
    }

    /// <summary>The folder holding imported pets, one sub-folder each.</summary>
    public string Root { get; }

    /// <summary>Problems met while listing, per folder.</summary>
    public List<string> Problems { get; } = [];

    public IReadOnlyList<PetDefinition> List()
    {
        Problems.Clear();
        var pets = new List<PetDefinition>(external);
        if (Directory.Exists(Root))
        {
            foreach (var directory in Directory.EnumerateDirectories(Root).Order(StringComparer.OrdinalIgnoreCase))
            {
                if (new DirectoryInfo(directory).Attributes.HasFlag(FileAttributes.ReparsePoint)) continue;
                try
                {
                    var pet = PetDefinition.Load(directory, PetOrigin.Imported);
                    if (pets.All(p => p.Id != pet.Id)) pets.Add(pet);
                }
                catch (Exception error) when (error is IOException or InvalidDataException or UnauthorizedAccessException)
                {
                    Problems.Add(Path.GetFileName(directory) + "：" + error.Message);
                }
            }
        }
        return pets;
    }

    public PetDefinition? Find(string id) => List().FirstOrDefault(p => p.Id == id);

    /// <summary>Adds a folder read in place, such as a development source. It is never modified.</summary>
    public PetDefinition AddExternal(string directory, string? displayName = null, string? gifDirectory = null)
    {
        var pet = PetDefinition.Load(directory, PetOrigin.External);
        var timing = gifDirectory != null ? GifTiming.MeasureCodexRows(gifDirectory) : new Dictionary<string, int>();
        foreach (var (name, ms) in pet.FrameDurationsMs) timing.TryAdd(name, ms);
        pet = pet with { DisplayName = string.IsNullOrWhiteSpace(displayName) ? pet.DisplayName : displayName.Trim(), FrameDurationsMs = timing };
        external.RemoveAll(p => p.Id == pet.Id);
        external.Insert(0, pet);
        return pet;
    }

    /// <summary>
    /// Copies a pet into Cage's folder after checking it, replacing an earlier
    /// import with the same id. When gifDirectory holds the source GIFs, their
    /// timing is measured and saved with it.
    /// </summary>
    public PetDefinition Import(string sourceDirectory, string? displayName = null, string? gifDirectory = null)
    {
        var source = PetDefinition.Load(sourceDirectory, PetOrigin.External);
        // Decode before copying so a broken image is refused up front.
        using (SpriteSheetLoader.Load(source)) { }
        Directory.CreateDirectory(Root);
        var target = Path.Combine(Root, source.Id);
        var staging = Path.Combine(Root, "." + source.Id + ".importing-" + Guid.NewGuid().ToString("N")[..8]);
        Directory.CreateDirectory(staging);
        try
        {
            var relative = Path.GetRelativePath(source.Directory, source.SpritesheetPath);
            var imageTarget = Path.Combine(staging, relative);
            Directory.CreateDirectory(Path.GetDirectoryName(imageTarget)!);
            File.Copy(source.SpritesheetPath, imageTarget);
            File.Copy(Path.Combine(source.Directory, PetDefinition.ManifestFile), Path.Combine(staging, PetDefinition.ManifestFile));
            var timing = gifDirectory != null ? GifTiming.MeasureCodexRows(gifDirectory) : new Dictionary<string, int>();
            foreach (var (name, ms) in source.FrameDurationsMs) timing.TryAdd(name, ms);
            var sidecar = new Dictionary<string, object>();
            var alias = string.IsNullOrWhiteSpace(displayName) ? null : displayName.Trim();
            if (alias != null) sidecar["displayName"] = alias;
            else if (source.DisplayName != source.Id) sidecar["displayName"] = source.DisplayName;
            if (timing.Count > 0) sidecar["frameDurationsMs"] = timing;
            if (sidecar.Count > 0)
                File.WriteAllText(Path.Combine(staging, PetDefinition.CageSidecarFile), JsonSerializer.Serialize(sidecar, new JsonSerializerOptions { WriteIndented = true }));
            if (Directory.Exists(target)) Directory.Delete(target, recursive: true);
            Directory.Move(staging, target);
        }
        catch
        {
            try { Directory.Delete(staging, recursive: true); } catch (IOException) { }
            throw;
        }
        return PetDefinition.Load(target, PetOrigin.Imported);
    }

    /// <summary>Deletes an imported pet. External folders are only forgotten.</summary>
    public bool Remove(string id)
    {
        if (external.RemoveAll(p => p.Id == id) > 0) return true;
        var pet = List().FirstOrDefault(p => p.Id == id && p.Origin == PetOrigin.Imported);
        if (pet == null) return false;
        var root = Root.TrimEnd(Path.DirectorySeparatorChar) + Path.DirectorySeparatorChar;
        if (!pet.Directory.StartsWith(root, StringComparison.OrdinalIgnoreCase)) return false;
        Directory.Delete(pet.Directory, recursive: true);
        return true;
    }
}

/// <summary>
/// Reads animated GIF timing. The Codex sheets made from GIFs sample each GIF
/// evenly over its whole duration, so one cell lasts total / cells.
/// </summary>
public static class GifTiming
{
    private const int FrameDelayProperty = 0x5100;

    /// <summary>Total duration of an animated GIF in milliseconds, using 40 ms for frames without a delay.</summary>
    public static int TotalMilliseconds(string path)
    {
        PetDefinition.RequireRegularFile(path, 32 << 20, "GIF");
        using var image = Image.FromFile(path);
        var count = image.GetFrameCount(FrameDimension.Time);
        var item = image.PropertyIdList.Contains(FrameDelayProperty) ? image.GetPropertyItem(FrameDelayProperty) : null;
        var total = 0;
        for (var i = 0; i < count; i++)
        {
            var delay = item?.Value != null && item.Value.Length >= (i + 1) * 4 ? BitConverter.ToInt32(item.Value, i * 4) * 10 : 0;
            total += delay > 0 ? delay : 40;
        }
        return total;
    }

    /// <summary>Per-cell duration for each Codex row whose &lt;name&gt;.gif exists in the folder.</summary>
    public static Dictionary<string, int> MeasureCodexRows(string directory)
    {
        var result = new Dictionary<string, int>(StringComparer.Ordinal);
        foreach (var (name, frames) in CodexLayout.Specs)
        {
            var gif = Path.Combine(directory, name + ".gif");
            if (!File.Exists(gif)) continue;
            try { result[name] = Math.Clamp((int)Math.Round(TotalMilliseconds(gif) / (double)frames), 20, 2000); }
            catch (Exception error) when (error is IOException or InvalidDataException or ArgumentException or OutOfMemoryException) { }
        }
        return result;
    }
}
