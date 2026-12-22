package workbench

import (
	"bytes"
	"context"
	"image/color"
	"image/png"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	clipboardImageHelper = "CAGE_TEST_CLIPBOARD_IMAGE"
	consolePasteHelper   = "CAGE_TEST_CONSOLE_PASTE"
)

// The clipboard belongs to a window station. The child uses a new one, so the
// clipboard of the person running the tests is neither read nor changed.
func TestHostClipboardImage(t *testing.T) {
	if os.Getenv(clipboardImageHelper) != "1" {
		cmd := exec.Command(os.Args[0], "-test.run=^TestHostClipboardImage$", "-test.v")
		cmd.Env = append(os.Environ(), clipboardImageHelper+"=1")
		out, err := cmd.CombinedOutput()
		if err != nil || !bytes.Contains(out, []byte("--- PASS")) {
			t.Fatalf("%v\n%s", err, out)
		}
		return
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	call := func(proc *windows.LazyProc, args ...uintptr) uintptr {
		t.Helper()
		result, _, err := proc.Call(args...)
		if result == 0 {
			t.Fatalf("%s: %v", proc.Name, err)
		}
		return result
	}
	station := call(clipboardUser32.NewProc("CreateWindowStationW"), 0, 0, windows.GENERIC_ALL, 0)
	call(clipboardUser32.NewProc("SetProcessWindowStation"), station)
	name, _ := windows.UTF16PtrFromString("fixture")
	desktop := call(clipboardUser32.NewProc("CreateDesktopW"), uintptr(unsafe.Pointer(name)), 0, 0, 0, windows.GENERIC_ALL, 0)
	call(clipboardUser32.NewProc("SetThreadDesktop"), desktop)
	pngName, _ := windows.UTF16PtrFromString("PNG")
	pngFormat := call(clipboardFormat, uintptr(unsafe.Pointer(pngName)))
	set := func(formats map[uintptr][]byte) {
		t.Helper()
		call(openClipboard, 0)
		defer closeClipboard.Call()
		call(clipboardUser32.NewProc("EmptyClipboard"))
		for format, data := range formats {
			memory := call(clipboardKernel32.NewProc("GlobalAlloc"), 2, uintptr(len(data)))
			_, _, _ = copyMemory.Call(call(globalLock, memory), uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)))
			_, _, _ = globalUnlock.Call(memory)
			call(clipboardUser32.NewProc("SetClipboardData"), format, memory)
		}
	}
	set(nil)
	if img, err := hostClipboardImage(); img != nil || err != nil {
		t.Fatalf("empty clipboard: %d bytes, %v", len(img), err)
	}
	set(map[uintptr][]byte{13: {'h', 0, 'i', 0, 0, 0}}) // CF_UNICODETEXT
	if img, err := hostClipboardImage(); img != nil || err != nil {
		t.Fatalf("text clipboard: %d bytes, %v", len(img), err)
	}
	want := clipboardPNG(t)
	set(map[uintptr][]byte{pngFormat: append(bytes.Clone(want), 0, 0, 0)})
	if img, err := hostClipboardImage(); err != nil || !bytes.Equal(img, want) {
		t.Fatalf("PNG clipboard: %d bytes, %v", len(img), err)
	}
	check := func(label string, formats map[uintptr][]byte) {
		t.Helper()
		set(formats)
		img, err := hostClipboardImage()
		if err != nil {
			t.Fatalf("%s: %v", label, err)
		}
		decoded, err := png.Decode(bytes.NewReader(img))
		if err != nil {
			t.Fatalf("%s: %d bytes, %v", label, len(img), err)
		}
		if got := color.NRGBAModel.Convert(decoded.At(0, 0)); got != (color.NRGBA{R: 255, A: 255}) || decoded.Bounds().Dx() != 2 {
			t.Fatalf("%s: %v %v", label, decoded.Bounds(), got)
		}
	}
	red := []byte{0, 0, 0xff, 0, 0, 0, 0xff, 0}
	check("bitmap", map[uintptr][]byte{clipboardDIB: testDIB(40, 2, 1, 32, 0, 0, red...)})
	check("unusable PNG beside a bitmap", map[uintptr][]byte{pngFormat: []byte("bad"), clipboardDIB: testDIB(40, 2, 1, 32, 0, 0, red...)})
	// Windows derives the plain bitmap from the version 5 one.
	masks := append([]byte{0, 0, 0xff, 0, 0, 0xff, 0, 0, 0xff, 0, 0, 0, 0, 0, 0, 0xff}, make([]byte, 124-56)...)
	copy(masks[56-40:], "BGRs")
	check("version 5 bitmap", map[uintptr][]byte{17: testDIB(124, 2, 1, 32, 3, 0, append(masks, red...)...)})
}

// Paste keys must survive the console's own input translation, which sits
// between Windows Terminal and the raw read.
func TestConsolePasteKeysReachImagePaste(t *testing.T) {
	if os.Getenv(consolePasteHelper) == "1" {
		consolePasteChild()
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestConsolePasteKeysReachImagePaste$")
	cmd.Env = append(os.Environ(), consolePasteHelper+"=1")
	terminal, err := startTerminal(cmd, 120, 24)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = terminal.Kill(); _ = terminal.Close() })
	chunks := make(chan string, 64)
	go func() {
		defer close(chunks)
		buf := make([]byte, 4096)
		for {
			n, err := terminal.Read(buf)
			if n > 0 {
				chunks <- string(buf[:n])
			}
			if err != nil {
				return
			}
		}
	}()
	var screen string
	timeout := time.After(20 * time.Second)
	until := func(want string) {
		t.Helper()
		for !strings.Contains(screen, want) {
			select {
			case text, ok := <-chunks:
				if !ok {
					t.Fatalf("console closed before %q: %q", want, screen)
				}
				screen += text
			case <-timeout:
				t.Fatalf("no %q in %q", want, screen)
			}
		}
	}
	until("ready")
	for _, step := range [][2]string{{"\x16", "<pasted 1>"}, {"\x1bv", "<pasted 2>"}, {"\x1b[200~\x1b[201~", "<pasted 3>"}, {"plain", "plain"}} {
		if _, err := io.WriteString(terminal, step[0]); err != nil {
			t.Fatal(err)
		}
		until(step[1])
	}
}

func consolePasteChild() {
	in, err := os.OpenFile("CONIN$", os.O_RDWR, 0)
	if err != nil {
		os.Exit(3)
	}
	out, err := os.OpenFile("CONOUT$", os.O_RDWR, 0)
	if err != nil {
		os.Exit(4)
	}
	restore, err := rawCLIConsole(in, out)
	if err != nil {
		os.Exit(5)
	}
	defer restore()
	_, _ = out.WriteString("ready")
	count := 0
	paste := &cliImagePaste{enabled: func() bool { return true }, clipboard: func() ([]byte, error) { return []byte("image"), nil },
		upload: func(context.Context, []byte) (string, error) { count++; return string(rune('0' + count)), nil }}
	_ = pumpCLIInput(context.Background(), in, func(data []byte) error {
		return paste.filter(context.Background(), data, func(b []byte) error {
			text := strings.NewReplacer("\x1b[200~'", "<pasted ", "' \x1b[201~", ">").Replace(string(b))
			_, err := out.WriteString(text)
			return err
		})
	})
}
