//go:build !windows

package workbench

import (
	"bytes"
	"context"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/creack/pty"

	"github.com/Lee-xeo/Claude-Cage/internal/desktopclient"
)

func TestAppleScriptPNG(t *testing.T) {
	img := clipboardPNG(t)
	if got := appleScriptPNG([]byte("«data PNGf" + strings.ToUpper(hex.EncodeToString(img)) + "»\n")); !bytes.Equal(got, img) {
		t.Errorf("decoded %d bytes, want %d", len(got), len(img))
	}
	for _, bad := range []string{"", "text", "«data PNGf", "«data PNGfzz»", "«data PNGf00»"} {
		if appleScriptPNG([]byte(bad)) != nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

// A paste key at a real PTY uploads the host clipboard image through the
// authenticated controller, and the guest program receives the saved path.
func TestHostCLIPastesClipboardImage(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the clipboard tool stand-in is the Linux one")
	}
	img, tools := clipboardPNG(t), t.TempDir()
	if err := os.WriteFile(filepath.Join(tools, "clip.png"), img, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tools, "xclip"), []byte("#!/bin/sh\nexec cat '"+tools+"/clip.png'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", tools+":"+os.Getenv("PATH"))
	t.Setenv("DISPLAY", ":fixture")
	t.Setenv("WAYLAND_DISPLAY", "")

	s := agentTestController(t)
	s.ready = true
	s.claudeAccounts.probe = func(context.Context, string) (claudeGuestSnapshot, error) {
		return claudeGuestSnapshot{LoggedIn: true, Email: "fixture@example.test"}, nil
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s.projectShares = map[string]*projectShare{dir: {}}
	saved, err := s.linuxTemplate("/home/cage/.local/share/workbench/attachments/image-fixture.png")
	if err != nil {
		t.Fatal(err)
	}
	received := filepath.Join(tools, "received.png")
	mobileTestSSHRewrite(t, s, t.TempDir(), []string{"PATH=/usr/bin:/bin"}, func(script string) string {
		if strings.Contains(script, "image-input save") {
			return "cat > '" + received + "'; printf '{\"path\":\"" + saved + "\"}'"
		}
		return "stty raw -echo; printf '\\033[?2004hguest-ready'; dd bs=1 count=4 2>/dev/null | od -An -c; exec cat -v"
	})
	t.Cleanup(s.terminals.close)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	c, err := desktopclient.AgentConnect(ctx, s.configPath)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	host, tty, err := pty.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close()
	defer tty.Close()
	output := make(chan string, 64)
	go func() {
		defer close(output)
		buf := make([]byte, 4096)
		for {
			n, err := host.Read(buf)
			if err != nil {
				return
			}
			output <- string(buf[:n])
		}
	}()
	var screen string
	until := func(want string) {
		t.Helper()
		for !strings.Contains(screen, want) {
			select {
			case text := <-output:
				screen += text
			case <-ctx.Done():
				t.Fatalf("no %q in %q", want, screen)
			}
		}
	}
	finished := make(chan error, 1)
	go func() {
		_, err := cliMessages{}.cliExchange(ctx, c, hostCLIRequest{Action: "run", Directory: dir, TTY: true, Cols: 80, Rows: 24}, tty, tty, io.Discard, tty)
		finished <- err
	}()
	until("guest-ready")
	if _, err := io.WriteString(host, "text"); err != nil {
		t.Fatal(err)
	}
	until("t   e   x   t")
	if _, err := io.WriteString(host, "\x16go"); err != nil {
		t.Fatal(err)
	}
	until("^[[200~'" + saved + "' ^[[201~go")
	got, err := os.ReadFile(received)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := validateInputImage(got); err != nil {
		t.Fatalf("guest received %d bytes: %v", len(got), err)
	}
	cancel()
	<-finished
}
