using Microsoft.Win32;
using static Cage.Companion.OverlayNativeMethods;

namespace Cage.Companion;

/// <summary>One monitor, in physical desktop pixels (which may be negative).</summary>
public sealed record DisplayInfo(int Index, string Device, Rectangle Bounds, Rectangle WorkArea, bool Primary, int Dpi)
{
    public double Scale => Dpi / 96.0;
    public override string ToString() => $"{Index + 1}{(Primary ? "（主）" : "")} {Bounds.Width}×{Bounds.Height} @ {Bounds.X},{Bounds.Y} {Math.Round(Scale * 100)}%";
}

/// <summary>Lists monitors and reports when they are added, removed or resized.</summary>
public sealed class DisplayManager : IDisposable
{
    private IReadOnlyList<DisplayInfo> displays = [];
    public event EventHandler? Changed;

    public DisplayManager()
    {
        Refresh();
        SystemEvents.DisplaySettingsChanged += OnDisplaySettingsChanged;
        SystemEvents.UserPreferenceChanged += OnUserPreferenceChanged;
    }

    public IReadOnlyList<DisplayInfo> Displays => displays;
    public DisplayInfo Primary => displays.FirstOrDefault(d => d.Primary) ?? displays[0];

    public DisplayInfo FromPoint(Point point)
    {
        foreach (var display in displays) if (display.Bounds.Contains(point)) return display;
        // Nearest by distance to the rectangle.
        return displays.MinBy(d => Distance(d.Bounds, point)) ?? Primary;
    }

    public DisplayInfo FromDevice(string? device) => displays.FirstOrDefault(d => d.Device == device) ?? Primary;

    private static double Distance(Rectangle r, Point p)
    {
        var dx = Math.Max(Math.Max(r.Left - p.X, 0), p.X - r.Right);
        var dy = Math.Max(Math.Max(r.Top - p.Y, 0), p.Y - r.Bottom);
        return Math.Sqrt(dx * dx + dy * dy);
    }

    public void Refresh()
    {
        var found = new List<DisplayInfo>();
        EnumDisplayMonitors(IntPtr.Zero, IntPtr.Zero, (IntPtr monitor, IntPtr _, ref RECT _, IntPtr _) =>
        {
            var info = new MONITORINFOEX { cbSize = System.Runtime.InteropServices.Marshal.SizeOf<MONITORINFOEX>() };
            if (!GetMonitorInfo(monitor, ref info)) return true;
            var dpi = GetDpiForMonitor(monitor, MDT_EFFECTIVE_DPI, out var dpiX, out _) == 0 ? (int)dpiX : 96;
            found.Add(new DisplayInfo(0, info.szDevice, info.rcMonitor.ToRectangle(), info.rcWork.ToRectangle(), (info.dwFlags & 1) != 0, dpi));
            return true;
        }, IntPtr.Zero);
        if (found.Count == 0)
        {
            var screen = Screen.PrimaryScreen!;
            found.Add(new DisplayInfo(0, screen.DeviceName, screen.Bounds, screen.WorkingArea, true, 96));
        }
        // Primary first, then left to right.
        displays = found.OrderByDescending(d => d.Primary).ThenBy(d => d.Bounds.X).ThenBy(d => d.Bounds.Y)
            .Select((d, i) => d with { Index = i }).ToList();
    }

    private void OnDisplaySettingsChanged(object? sender, EventArgs e) { Refresh(); Changed?.Invoke(this, EventArgs.Empty); }

    // The taskbar moving or auto-hiding changes work areas only.
    private void OnUserPreferenceChanged(object? sender, UserPreferenceChangedEventArgs e)
    {
        if (e.Category is UserPreferenceCategory.Desktop or UserPreferenceCategory.General) { Refresh(); Changed?.Invoke(this, EventArgs.Empty); }
    }

    public void Dispose()
    {
        SystemEvents.DisplaySettingsChanged -= OnDisplaySettingsChanged;
        SystemEvents.UserPreferenceChanged -= OnUserPreferenceChanged;
    }
}
