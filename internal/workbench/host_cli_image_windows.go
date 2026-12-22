//go:build windows

package workbench

import (
	"errors"
	"runtime"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	clipboardUser32   = windows.NewLazySystemDLL("user32.dll")
	clipboardKernel32 = windows.NewLazySystemDLL("kernel32.dll")
	openClipboard     = clipboardUser32.NewProc("OpenClipboard")
	closeClipboard    = clipboardUser32.NewProc("CloseClipboard")
	clipboardHas      = clipboardUser32.NewProc("IsClipboardFormatAvailable")
	clipboardData     = clipboardUser32.NewProc("GetClipboardData")
	clipboardFormat   = clipboardUser32.NewProc("RegisterClipboardFormatW")
	globalLock        = clipboardKernel32.NewProc("GlobalLock")
	globalUnlock      = clipboardKernel32.NewProc("GlobalUnlock")
	globalSize        = clipboardKernel32.NewProc("GlobalSize")
	copyMemory        = clipboardKernel32.NewProc("RtlMoveMemory")
)

const clipboardDIB = 8 // CF_DIB

// hostClipboardImage returns the clipboard image as PNG, or nothing when the
// clipboard holds no image.
func hostClipboardImage() ([]byte, error) {
	name, err := windows.UTF16PtrFromString("PNG")
	if err != nil {
		return nil, err
	}
	pngFormat, _, _ := clipboardFormat.Call(uintptr(unsafe.Pointer(name)))
	raw, dib, err := readClipboardImage(pngFormat)
	if err != nil {
		return nil, err
	}
	if img := trimPNG(raw); img != nil {
		return img, nil
	}
	if dib == nil {
		return nil, nil
	}
	return dibPNG(dib)
}

// readClipboardImage copies the data out and closes the clipboard before any
// conversion, so other programs are not kept waiting for it.
func readClipboardImage(pngFormat uintptr) (raw, dib []byte, err error) {
	has := func(format uintptr) bool {
		ok, _, _ := clipboardHas.Call(format)
		return format != 0 && ok != 0
	}
	if !has(pngFormat) && !has(clipboardDIB) {
		return nil, nil, nil
	}
	// The clipboard belongs to the thread that opened it.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	for attempt := 0; ; attempt++ {
		if ok, _, _ := openClipboard.Call(0); ok != 0 {
			break
		}
		if attempt == 20 {
			return nil, nil, errors.New("剪贴板正被其他程序占用，请重试")
		}
		time.Sleep(20 * time.Millisecond)
	}
	defer closeClipboard.Call()
	if has(pngFormat) {
		if raw, err = clipboardBytes(pngFormat, maxImageBytes+4096); err == nil && trimPNG(raw) != nil {
			return raw, nil, nil
		}
	}
	if has(clipboardDIB) {
		dib, err = clipboardBytes(clipboardDIB, maxImagePixels*4+4096)
	}
	return nil, dib, err
}

func clipboardBytes(format uintptr, limit int) ([]byte, error) {
	handle, _, _ := clipboardData.Call(format)
	if handle == 0 {
		return nil, errors.New("剪贴板图片无法读取，请重新复制")
	}
	size, _, _ := globalSize.Call(handle)
	if size == 0 {
		return nil, errors.New("剪贴板图片无法读取，请重新复制")
	}
	if size > uintptr(limit) {
		return nil, errCLIImageSize
	}
	memory, _, _ := globalLock.Call(handle)
	if memory == 0 {
		return nil, errors.New("剪贴板图片无法读取，请重新复制")
	}
	defer globalUnlock.Call(handle)
	data := make([]byte, size)
	_, _, _ = copyMemory.Call(uintptr(unsafe.Pointer(&data[0])), memory, size)
	return data, nil
}
