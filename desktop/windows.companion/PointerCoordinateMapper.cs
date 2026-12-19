using System.Text.Json;

namespace Cage.Companion;

/// <summary>What a full screenshot covered: the picture's size, and its area of the desktop in physical pixels.</summary>
public sealed record PointerShot(int Width, int Height, int X, int Y, int Wide, int High);

/// <summary>
/// A pointer or keyboard call as the host reports it: only where and what
/// kind. Typed text, keys and window names never reach this process.
/// </summary>
public sealed record PointerAction(string Action, int Display, double? X = null, double? Y = null, double? ToX = null, double? ToY = null,
    string Button = "", int Count = 1, int Down = 0, int Right = 0, PointerShot? Shot = null, bool Desktop = false)
{
    internal static PointerAction? Parse(JsonElement e)
    {
        var action = CompanionProtocol.Text(e, "action");
        if (action.Length == 0) return null;
        PointerShot? shot = null;
        if (e.TryGetProperty("shot", out var s) && s.ValueKind == JsonValueKind.Object)
        {
            int N(string name) => (int)Math.Clamp(CompanionProtocol.Number(s, name), -1_000_000, 1_000_000);
            shot = new PointerShot(N("width"), N("height"), N("x"), N("y"), N("wide"), N("high"));
            if (shot is not { Width: > 0, Height: > 0, Wide: > 0, High: > 0 }) return null;
        }
        int I(string name) => (int)Math.Clamp(CompanionProtocol.Number(e, name), -1000, 1000);
        var space = CompanionProtocol.Text(e, "space");
        if (space.Length > 0 && space != "screenshot") return null; // coordinates this version cannot place
        return new PointerAction(action, I("display"), CompanionProtocol.RealOrNull(e, "x"), CompanionProtocol.RealOrNull(e, "y"),
            CompanionProtocol.RealOrNull(e, "to_x"), CompanionProtocol.RealOrNull(e, "to_y"), CompanionProtocol.Text(e, "button"),
            Math.Max(1, I("count")), I("down"), I("right"), shot);
    }
}

/// <summary>Where a call acts, in physical desktop pixels. Start is null for a press or release at the pointer's own place.</summary>
public sealed record PointerPlan(Point? Start, Point? End);

/// <summary>
/// Turns a call's coordinates into physical desktop pixels exactly as the
/// desktop-control plugin does: pixels of the display's latest full
/// screenshot, scaled to the area that picture covered. Before any
/// screenshot the plugin assumes the picture it would take: the display
/// scaled so that its longer side is at most 1568 pixels.
/// </summary>
public static class PointerCoordinateMapper
{
    internal const int LongestSide = 1568;

    public static PointerShot DefaultShot(Rectangle bounds)
    {
        var shrink = Math.Max(1.0, Math.Max(bounds.Width, bounds.Height) / (double)LongestSide);
        return new PointerShot(Math.Max(1, (int)Math.Round(bounds.Width / shrink)), Math.Max(1, (int)Math.Round(bounds.Height / shrink)),
            bounds.X, bounds.Y, bounds.Width, bounds.Height);
    }

    public static Point Map(PointerShot shot, double x, double y) => new(
        Math.Min(shot.X + (int)Math.Round(x * shot.Wide / shot.Width), shot.X + shot.Wide - 1),
        Math.Min(shot.Y + (int)Math.Round(y * shot.High / shot.Height), shot.Y + shot.High - 1));

    /// <summary>Null when the call names a display that is not there: the plugin refuses it as well.</summary>
    public static PointerPlan? Plan(PointerAction action, IReadOnlyList<DisplayInfo> displays)
    {
        if (action.X is not { } x || action.Y is not { } y) return new PointerPlan(null, null);
        Func<double, double, Point> map;
        if (action.Desktop) map = (a, b) => new Point((int)a, (int)b);
        else
        {
            if (action.Display < 0 || action.Display >= displays.Count) return null;
            var shot = action.Shot ?? DefaultShot(displays[action.Display].Bounds);
            map = (a, b) => Map(shot, a, b);
        }
        return new PointerPlan(map(x, y), action.ToX is { } tx && action.ToY is { } ty ? map(tx, ty) : null);
    }
}
