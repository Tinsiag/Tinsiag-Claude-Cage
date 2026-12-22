//go:build !windows

package workbench

import (
	"bytes"
	"context"
	"encoding/hex"
	"os"
	"os/exec"
	"runtime"
	"time"
)

// hostClipboardImage returns the clipboard image as PNG, or nothing when the
// clipboard holds no image or this system has no tool that can read it.
func hostClipboardImage() ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if runtime.GOOS == "darwin" {
		// AppleScript converts any clipboard image and prints «data PNGf89504E…».
		out, err := exec.CommandContext(ctx, "/usr/bin/osascript", "-e", "the clipboard as «class PNGf»").Output()
		if err != nil {
			return nil, ctx.Err()
		}
		return appleScriptPNG(out), nil
	}
	var tools [][]string
	if os.Getenv("WAYLAND_DISPLAY") != "" {
		tools = append(tools, []string{"wl-paste", "--no-newline", "--type", "image/png"})
	}
	if os.Getenv("DISPLAY") != "" {
		tools = append(tools, []string{"xclip", "-selection", "clipboard", "-target", "image/png", "-out"})
	}
	for _, tool := range tools {
		out, err := exec.CommandContext(ctx, tool[0], tool[1:]...).Output()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if img := trimPNG(out); err == nil && img != nil {
			return img, nil
		}
	}
	return nil, nil
}

func appleScriptPNG(out []byte) []byte {
	_, text, ok := bytes.Cut(out, []byte("«data PNGf"))
	text, _, closed := bytes.Cut(text, []byte("»"))
	if !ok || !closed {
		return nil
	}
	data := make([]byte, hex.DecodedLen(len(text)))
	if _, err := hex.Decode(data, text); err != nil {
		return nil
	}
	return trimPNG(data)
}
