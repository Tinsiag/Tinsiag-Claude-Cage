using System.Runtime.InteropServices;

namespace Cage.Companion.Pets;

/// <summary>
/// Decodes PNG and WebP through the Windows Imaging Component, which ships a
/// WebP decoder on current Windows. Pixels come back premultiplied BGRA, the
/// layout GDI+ (Format32bppPArgb) and UpdateLayeredWindow use.
/// </summary>
internal static class WicImage
{
    public sealed record Decoded(int Width, int Height, byte[] Pbgra, string Container);

    private static readonly Guid ClsidImagingFactory = new("cacaf262-9370-4615-a13b-9f5539da4c0a");
    private static readonly Guid PixelFormat32bppPBGRA = new("6fddc324-4e03-4bfe-b185-3d77768dc910");
    private static readonly Guid ContainerPng = new("1b7cfaf4-713f-473c-bbcd-6137425faeaf");
    private static readonly Guid ContainerWebp = new("e094b0e2-67f2-45b3-b0ea-115337ca7cf3");

    public static Decoded Decode(string path, int maxPixels = 16_000_000)
    {
        var factoryType = Type.GetTypeFromCLSID(ClsidImagingFactory, throwOnError: true)!;
        var factory = (IWICImagingFactory)Activator.CreateInstance(factoryType)!;
        IWICBitmapDecoder? decoder = null;
        IWICBitmapFrameDecode? frame = null;
        IWICFormatConverter? converter = null;
        try
        {
            // GENERIC_READ, WICDecodeMetadataCacheOnDemand
            Check(factory.CreateDecoderFromFilename(path, IntPtr.Zero, 0x80000000, 0, out decoder), "无法识别图片格式");
            Check(decoder!.GetContainerFormat(out var container), "无法读取图片格式");
            var name = container == ContainerWebp ? "webp" : container == ContainerPng ? "png" : "";
            if (name == "") throw new InvalidDataException("只支持 WebP 或 PNG 精灵图");
            Check(decoder.GetFrame(0, out frame), "无法读取图片帧");
            Check(frame!.GetSize(out var width, out var height), "无法读取图片尺寸");
            if (width == 0 || height == 0 || (long)width * height > maxPixels) throw new InvalidDataException($"图片尺寸 {width}×{height} 超出限制");
            Check(factory.CreateFormatConverter(out converter), "无法创建像素转换");
            var format = PixelFormat32bppPBGRA;
            // WICBitmapDitherTypeNone, no palette, alpha threshold 0, WICBitmapPaletteTypeCustom
            Check(converter!.Initialize(frame, ref format, 0, IntPtr.Zero, 0.0, 0), "无法转换为带透明通道的像素");
            var stride = (int)width * 4;
            var pixels = new byte[stride * (int)height];
            var handle = GCHandle.Alloc(pixels, GCHandleType.Pinned);
            try { Check(converter.CopyPixels(IntPtr.Zero, (uint)stride, (uint)pixels.Length, handle.AddrOfPinnedObject()), "无法解码图片像素"); }
            finally { handle.Free(); }
            return new Decoded((int)width, (int)height, pixels, name);
        }
        catch (COMException error)
        {
            throw new InvalidDataException("系统图像组件无法解码该图片（0x" + error.HResult.ToString("X8") + "）", error);
        }
        finally
        {
            if (converter != null) Marshal.ReleaseComObject(converter);
            if (frame != null) Marshal.ReleaseComObject(frame);
            if (decoder != null) Marshal.ReleaseComObject(decoder);
            Marshal.ReleaseComObject(factory);
        }
    }

    private static void Check(int hr, string message)
    {
        if (hr < 0) throw new InvalidDataException(message + "（0x" + hr.ToString("X8") + "）");
    }

    // Only the methods used are typed; earlier vtable slots are placeholders so
    // the slot order matches wincodec.h.
    [ComImport, Guid("ec5ec8a9-c395-4314-9c77-54d7a935ff70"), InterfaceType(ComInterfaceType.InterfaceIsIUnknown)]
    private interface IWICImagingFactory
    {
        [PreserveSig] int CreateDecoderFromFilename([MarshalAs(UnmanagedType.LPWStr)] string filename, IntPtr vendor, uint access, int options, out IWICBitmapDecoder? decoder);
        void CreateDecoderFromStream();
        void CreateDecoderFromFileHandle();
        void CreateComponentInfo();
        void CreateDecoder();
        void CreateEncoder();
        void CreatePalette();
        [PreserveSig] int CreateFormatConverter(out IWICFormatConverter? converter);
    }

    [ComImport, Guid("9edde9e7-8dee-47ea-99df-e6faf2ed44bf"), InterfaceType(ComInterfaceType.InterfaceIsIUnknown)]
    private interface IWICBitmapDecoder
    {
        void QueryCapability();
        void Initialize();
        [PreserveSig] int GetContainerFormat(out Guid format);
        void GetDecoderInfo();
        void CopyPalette();
        void GetMetadataQueryReader();
        void GetPreview();
        void GetColorContexts();
        void GetThumbnail();
        void GetFrameCount();
        [PreserveSig] int GetFrame(uint index, out IWICBitmapFrameDecode? frame);
    }

    [ComImport, Guid("00000120-a8f2-4877-ba0a-fd2b6645fb94"), InterfaceType(ComInterfaceType.InterfaceIsIUnknown)]
    private interface IWICBitmapSource
    {
        [PreserveSig] int GetSize(out uint width, out uint height);
        void GetPixelFormat();
        void GetResolution();
        void CopyPalette();
        [PreserveSig] int CopyPixels(IntPtr rect, uint stride, uint size, IntPtr buffer);
    }

    [ComImport, Guid("3b16811b-6a43-4ec9-a813-3d930c13b940"), InterfaceType(ComInterfaceType.InterfaceIsIUnknown)]
    private interface IWICBitmapFrameDecode : IWICBitmapSource
    {
        [PreserveSig] new int GetSize(out uint width, out uint height);
        new void GetPixelFormat();
        new void GetResolution();
        new void CopyPalette();
        [PreserveSig] new int CopyPixels(IntPtr rect, uint stride, uint size, IntPtr buffer);
        void GetMetadataQueryReader();
        void GetColorContexts();
        void GetThumbnail();
    }

    [ComImport, Guid("00000301-a8f2-4877-ba0a-fd2b6645fb94"), InterfaceType(ComInterfaceType.InterfaceIsIUnknown)]
    private interface IWICFormatConverter : IWICBitmapSource
    {
        [PreserveSig] new int GetSize(out uint width, out uint height);
        new void GetPixelFormat();
        new void GetResolution();
        new void CopyPalette();
        [PreserveSig] new int CopyPixels(IntPtr rect, uint stride, uint size, IntPtr buffer);
        [PreserveSig] int Initialize(IWICBitmapSource source, ref Guid destinationFormat, int dither, IntPtr palette, double alphaThreshold, int paletteType);
        void CanConvert();
    }
}
