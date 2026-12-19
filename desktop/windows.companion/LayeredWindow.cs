using System.Drawing.Imaging;
using static Cage.Companion.OverlayNativeMethods;

namespace Cage.Companion;

/// <summary>
/// A 32-bit premultiplied top-down DIB that GDI+ draws into directly and
/// UpdateLayeredWindow presents without copying.
/// </summary>
internal sealed class LayeredSurface : IDisposable
{
    private IntPtr dc, dib, previous;
    public int Width { get; private set; }
    public int Height { get; private set; }
    public IntPtr Bits { get; private set; }
    public Bitmap? Bitmap { get; private set; }
    public int Stride => Width * 4;

    public void EnsureSize(int width, int height)
    {
        width = Math.Max(1, width);
        height = Math.Max(1, height);
        if (width == Width && height == Height && Bitmap != null) return;
        Release();
        var header = new BITMAPINFOHEADER
        {
            biSize = System.Runtime.InteropServices.Marshal.SizeOf<BITMAPINFOHEADER>(),
            biWidth = width, biHeight = -height, biPlanes = 1, biBitCount = 32,
        };
        dc = CreateCompatibleDC(IntPtr.Zero);
        dib = CreateDIBSection(dc, ref header, 0, out var bits, IntPtr.Zero, 0);
        if (dib == IntPtr.Zero) { DeleteDC(dc); dc = IntPtr.Zero; throw new OutOfMemoryException("CreateDIBSection failed"); }
        previous = SelectObject(dc, dib);
        Bits = bits;
        Width = width;
        Height = height;
        Bitmap = new Bitmap(width, height, width * 4, PixelFormat.Format32bppPArgb, bits);
        // Sizes here are physical pixels; a bitmap made on a high-DPI screen would
        // otherwise scale point-sized fonts and images a second time.
        Bitmap.SetResolution(96, 96);
    }

    public unsafe void Clear()
    {
        if (Bits == IntPtr.Zero) return;
        new Span<byte>((void*)Bits, Stride * Height).Clear();
    }

    public unsafe Span<uint> Pixels => Bits == IntPtr.Zero ? Span<uint>.Empty : new Span<uint>((void*)Bits, Width * Height);

    /// <summary>Presents the surface at a screen position with an overall opacity.</summary>
    public bool Present(IntPtr hwnd, int x, int y, byte opacity)
    {
        if (Bitmap == null || hwnd == IntPtr.Zero) return false;
        var position = new POINT(x, y);
        var size = new SIZE(Width, Height);
        var source = new POINT(0, 0);
        var blend = new BLENDFUNCTION { BlendOp = AC_SRC_OVER, SourceConstantAlpha = opacity, AlphaFormat = AC_SRC_ALPHA };
        return UpdateLayeredWindow(hwnd, IntPtr.Zero, ref position, ref size, dc, ref source, 0, ref blend, ULW_ALPHA);
    }

    /// <summary>Moves or fades an already presented window without redrawing it.</summary>
    public static bool Reposition(IntPtr hwnd, int x, int y, byte opacity)
    {
        var position = new POINT(x, y);
        var blend = new BLENDFUNCTION { BlendOp = AC_SRC_OVER, SourceConstantAlpha = opacity, AlphaFormat = AC_SRC_ALPHA };
        return UpdateLayeredWindow(hwnd, IntPtr.Zero, ref position, IntPtr.Zero, IntPtr.Zero, IntPtr.Zero, 0, ref blend, ULW_ALPHA);
    }

    private void Release()
    {
        Bitmap?.Dispose();
        Bitmap = null;
        if (dc != IntPtr.Zero)
        {
            SelectObject(dc, previous);
            DeleteDC(dc);
            dc = IntPtr.Zero;
        }
        if (dib != IntPtr.Zero) { DeleteObject(dib); dib = IntPtr.Zero; }
        Bits = IntPtr.Zero;
        Width = Height = 0;
    }

    public void Dispose() => Release();
}

/// <summary>
/// A borderless, topmost, per-pixel-alpha window that never takes focus and
/// stays out of the taskbar and Alt+Tab. Fully transparent pixels let the mouse
/// through; with clickThrough every pixel does.
/// </summary>
internal class LayeredWindow : NativeWindow, IDisposable
{
    protected readonly LayeredSurface Surface = new();
    private bool excluded;
    public Rectangle Bounds { get; private set; }
    public byte Opacity { get; private set; } = 255;
    public bool Visible { get; private set; }
    public bool Disposed { get; private set; }

    public LayeredWindow(bool clickThrough)
    {
        var parameters = new CreateParams
        {
            Caption = "",
            Style = WS_POPUP,
            ExStyle = WS_EX_LAYERED | WS_EX_TOOLWINDOW | WS_EX_NOACTIVATE | WS_EX_TOPMOST | (clickThrough ? WS_EX_TRANSPARENT : 0),
            X = -32000, Y = -32000, Width = 1, Height = 1,
        };
        CreateHandle(parameters);
    }

    /// <summary>Keeps the window out of screen captures (Windows 10 2004 and later).</summary>
    public bool ExcludeFromCapture
    {
        get => excluded;
        set
        {
            excluded = value;
            if (Handle != IntPtr.Zero) SetWindowDisplayAffinity(Handle, value ? WDA_EXCLUDEFROMCAPTURE : WDA_NONE);
        }
    }

    /// <summary>Lets every click through (or not), as while Claude's pointer acts on the desktop.</summary>
    public void SetClickThrough(bool through)
    {
        if (Handle == IntPtr.Zero) return;
        var style = (long)GetWindowLongPtr(Handle, GWL_EXSTYLE);
        var next = through ? style | WS_EX_TRANSPARENT : style & ~(long)WS_EX_TRANSPARENT;
        if (next != style) SetWindowLongPtr(Handle, GWL_EXSTYLE, new IntPtr(next));
    }

    public uint QueryDisplayAffinity() => Handle != IntPtr.Zero && GetWindowDisplayAffinity(Handle, out var value) ? value : uint.MaxValue;

    /// <summary>Presents what was drawn into Surface at the given position.</summary>
    protected void Commit(int x, int y, byte opacity)
    {
        if (Handle == IntPtr.Zero) return;
        Surface.Present(Handle, x, y, opacity);
        Bounds = new Rectangle(x, y, Surface.Width, Surface.Height);
        Opacity = opacity;
        EnsureShown();
    }

    /// <summary>Moves or fades without redrawing.</summary>
    public void Place(int x, int y, byte opacity)
    {
        if (Handle == IntPtr.Zero || Surface.Bitmap == null) return;
        LayeredSurface.Reposition(Handle, x, y, opacity);
        Bounds = new Rectangle(x, y, Surface.Width, Surface.Height);
        Opacity = opacity;
    }

    private void EnsureShown()
    {
        if (Visible) return;
        ShowWindow(Handle, SW_SHOWNOACTIVATE);
        SetWindowPos(Handle, HWND_TOPMOST, 0, 0, 0, 0, SWP_NOMOVE | SWP_NOSIZE | SWP_NOACTIVATE | SWP_NOOWNERZORDER);
        Visible = true;
    }

    public void Hide()
    {
        if (!Visible || Handle == IntPtr.Zero) return;
        ShowWindow(Handle, SW_HIDE);
        Visible = false;
    }

    /// <summary>Raises the window above other topmost windows again.</summary>
    public void BringToTop()
    {
        if (Visible && Handle != IntPtr.Zero)
            SetWindowPos(Handle, HWND_TOPMOST, 0, 0, 0, 0, SWP_NOMOVE | SWP_NOSIZE | SWP_NOACTIVATE | SWP_NOOWNERZORDER);
    }

    protected override void WndProc(ref Message m)
    {
        if (m.Msg == WM_MOUSEACTIVATE) { m.Result = new IntPtr(MA_NOACTIVATE); return; }
        // Overlays are destroyed only by their owner. A WM_CLOSE from outside
        // (Process.CloseMainWindow may pick an overlay as the "main window")
        // must not leave a running companion without its window.
        if (m.Msg == WM_CLOSE) { m.Result = IntPtr.Zero; return; }
        // Positions are physical pixels owned by this code; ignore the
        // system's suggested rectangle when the window crosses monitors.
        if (m.Msg == WM_DPICHANGED) { m.Result = IntPtr.Zero; return; }
        base.WndProc(ref m);
    }

    public virtual void Dispose()
    {
        if (Disposed) return;
        Disposed = true;
        if (Handle != IntPtr.Zero) DestroyHandle();
        Surface.Dispose();
        GC.SuppressFinalize(this);
    }
}
