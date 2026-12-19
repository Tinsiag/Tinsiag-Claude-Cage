namespace Cage.Companion.Pets;

/// <summary>The animation names of the Codex pet layout, in sprite sheet row order.</summary>
public static class PetAnimations
{
    public const string Idle = "idle";
    public const string RunningRight = "running-right";
    public const string RunningLeft = "running-left";
    public const string Waving = "waving";
    public const string Jumping = "jumping";
    public const string Failed = "failed";
    public const string Waiting = "waiting";
    public const string Running = "running";
    public const string Review = "review";
}

/// <summary>One row of a sprite sheet: how many cells it really uses and how long each shows.</summary>
public sealed record PetAnimation(string Name, int Row, int FrameCount, int FrameDurationMs)
{
    public int CycleMs => FrameCount * FrameDurationMs;
}

/// <summary>
/// The Codex pet sheet: 8 columns by 9 rows, one animation per row, each row
/// using only its first N cells. The standard cell is 192×208.
/// </summary>
public static class CodexLayout
{
    public const int Columns = 8;
    public const int Rows = 9;
    public const int CellWidth = 192;
    public const int CellHeight = 208;

    /// <summary>Row order and the cells each row uses.</summary>
    public static readonly IReadOnlyList<(string Name, int Frames)> Specs =
    [
        (PetAnimations.Idle, 6),
        (PetAnimations.RunningRight, 8),
        (PetAnimations.RunningLeft, 8),
        (PetAnimations.Waving, 4),
        (PetAnimations.Jumping, 5),
        (PetAnimations.Failed, 8),
        (PetAnimations.Waiting, 6),
        (PetAnimations.Running, 6),
        (PetAnimations.Review, 6),
    ];

    /// <summary>
    /// Timing used when a pet carries none of its own. A measured cage-pet.json
    /// (from the source GIFs) replaces these per animation.
    /// </summary>
    public static readonly IReadOnlyDictionary<string, int> DefaultFrameDurationsMs = new Dictionary<string, int>
    {
        [PetAnimations.Idle] = 220,
        [PetAnimations.RunningRight] = 130,
        [PetAnimations.RunningLeft] = 130,
        [PetAnimations.Waving] = 220,
        [PetAnimations.Jumping] = 180,
        [PetAnimations.Failed] = 190,
        [PetAnimations.Waiting] = 230,
        [PetAnimations.Running] = 150,
        [PetAnimations.Review] = 150,
    };

    public static int Index(string name)
    {
        for (var i = 0; i < Specs.Count; i++) if (Specs[i].Name == name) return i;
        return -1;
    }
}
