package workbench

import (
	"io"
	"os"
	"os/exec"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

const rawConsoleLFHelper = "CAGE_TEST_RAW_CONSOLE_LF"

// ConPTY output moves the cursor down within a column with a bare LF. The host
// terminal must keep the column, or full-screen programs leave stale text in
// the left margin while scrolling.
func TestRawCLIConsoleKeepsColumnOnLineFeed(t *testing.T) {
	if os.Getenv(rawConsoleLFHelper) == "1" {
		rawConsoleLFChild()
		return
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=^TestRawCLIConsoleKeepsColumnOnLineFeed$")
	cmd.Env = append(os.Environ(), rawConsoleLFHelper+"=1")
	terminal, err := startTerminal(cmd, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = terminal.Kill(); _ = terminal.Close() })
	output := make(chan string, 1)
	go func() { b, _ := io.ReadAll(terminal); output <- string(b) }()
	select {
	case text := <-output:
		if err := terminal.Wait(); err != nil {
			t.Fatalf("LF did not keep the column in the raw console: %v\n%q", err, text)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("raw console helper did not exit")
	}
}

func rawConsoleLFChild() {
	// Open the console directly: go test may have replaced the std handles.
	in, err := os.OpenFile("CONIN$", os.O_RDWR, 0)
	if err != nil {
		os.Exit(3)
	}
	out, err := os.OpenFile("CONOUT$", os.O_RDWR, 0)
	if err != nil {
		os.Exit(4)
	}
	handle := windows.Handle(out.Fd())
	var before, after uint32
	if windows.GetConsoleMode(handle, &before) != nil {
		os.Exit(5)
	}
	restore, err := rawCLIConsole(in, out)
	if err != nil {
		os.Exit(6)
	}
	_, _ = out.WriteString("\x1b[H\x1b[2Cab\ncd")
	var info windows.ConsoleScreenBufferInfo
	err = windows.GetConsoleScreenBufferInfo(handle, &info)
	column, row := info.CursorPosition.X, info.CursorPosition.Y-info.Window.Top
	restore()
	if err != nil || windows.GetConsoleMode(handle, &after) != nil {
		os.Exit(7)
	}
	if column != 6 || row != 1 {
		os.Exit(8)
	}
	if after != before {
		os.Exit(9)
	}
	os.Exit(0)
}
