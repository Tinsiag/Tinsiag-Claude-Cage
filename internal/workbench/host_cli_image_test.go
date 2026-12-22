package workbench

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"image/png"
	"testing"
)

func clipboardPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 3, 2))
	img.Set(1, 1, color.NRGBA{R: 200, G: 100, B: 50, A: 255})
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestCLIImagePasteReplacesOnlyPasteKeys(t *testing.T) {
	const path = "\x1b[200~'/a/image-1.png' \x1b[201~"
	img := []byte("image")
	for _, test := range []struct {
		name     string
		disabled bool
		image    []byte
		readErr  error
		sendErr  error
		in       []string
		want     string
		reads    int
	}{
		{name: "ctrl+v", image: img, in: []string{"\x16"}, want: path, reads: 1},
		{name: "alt+v", image: img, in: []string{"\x1bv"}, want: path, reads: 1},
		{name: "empty paste", image: img, in: []string{"\x1b[200~\x1b[201~"}, want: path, reads: 1},
		{name: "empty paste in two reads", image: img, in: []string{"\x1b[200~", "\x1b[201~"}, want: path, reads: 1},
		{name: "empty paste cut inside its end", image: img, in: []string{"a\x1b[200~\x1b[2", "01~b"}, want: "a" + path + "b", reads: 1},
		{name: "keeps surrounding keys in order", image: img, in: []string{"see \x16\r"}, want: "see " + path + "\r", reads: 1},
		{name: "no image", in: []string{"\x16", "\x1bv", "\x1b[200~\x1b[201~"}, want: "\x16\x1bv\x1b[200~\x1b[201~", reads: 3},
		{name: "unreadable clipboard", readErr: errors.New("busy"), in: []string{"\x16"}, want: "\x16", reads: 1},
		{name: "failed upload", image: img, sendErr: errors.New("closed"), in: []string{"\x1bv"}, want: "\x1bv", reads: 1},
		{name: "program without paste mode", disabled: true, image: img, in: []string{"\x16\x1bv"}, want: "\x16\x1bv"},
		{name: "pasted text is not a key", image: img, in: []string{"\x1b[200~a\x16b\x1bv", "c\x16\x1b[20", "1~d"}, want: "\x1b[200~a\x16b\x1bvc\x16\x1b[201~d"},
		{name: "key after pasted text", image: img, in: []string{"\x1b[200~a\x1b[201~\x16"}, want: "\x1b[200~a\x1b[201~" + path, reads: 1},
		{name: "escape is not delayed", image: img, in: []string{"\x1b"}, want: "\x1b"},
		{name: "other keys", image: img, in: []string{"v\x1b[A\x1b[<0;1;1M\x03"}, want: "v\x1b[A\x1b[<0;1;1M\x03"},
	} {
		t.Run(test.name, func(t *testing.T) {
			reads := 0
			p := &cliImagePaste{
				enabled:   func() bool { return !test.disabled },
				clipboard: func() ([]byte, error) { reads++; return test.image, test.readErr },
				upload: func(_ context.Context, got []byte) (string, error) {
					if !bytes.Equal(got, test.image) {
						t.Errorf("uploaded %q", got)
					}
					return "/a/image-1.png", test.sendErr
				},
			}
			var got bytes.Buffer
			for _, chunk := range test.in {
				if err := p.filter(t.Context(), []byte(chunk), func(b []byte) error { got.Write(b); return nil }); err != nil {
					t.Fatal(err)
				}
			}
			if got.String() != test.want || reads != test.reads {
				t.Errorf("sent %q after %d clipboard reads, want %q after %d", got.String(), reads, test.want, test.reads)
			}
			if failed := test.readErr != nil || test.sendErr != nil; (p.err != nil) != failed {
				t.Errorf("recorded error %v", p.err)
			}
		})
	}
}

func TestCLIScreenTracksBracketedPaste(t *testing.T) {
	var screen cliScreen
	for _, step := range []struct {
		out  string
		want bool
	}{{"\x1b[?25l", false}, {"\x1b[?20", false}, {"04h", true}, {"\x1b[?1049h", true}, {"\x1b[?1004;2004l", false}} {
		screen.filter([]byte(step.out), false)
		if got := screen.bracketed.Load(); got != step.want {
			t.Errorf("after %q: %v", step.out, got)
		}
	}
}

func TestTrimPNG(t *testing.T) {
	img := clipboardPNG(t)
	if got := trimPNG(append(bytes.Clone(img), make([]byte, 40)...)); !bytes.Equal(got, img) {
		t.Errorf("padded PNG was not restored: %d bytes, want %d", len(got), len(img))
	}
	for _, bad := range [][]byte{nil, []byte("text"), img[:len(img)-1], img[:20]} {
		if trimPNG(bad) != nil {
			t.Errorf("accepted %d invalid bytes", len(bad))
		}
	}
}

// testDIB is a packed bitmap with 40 header bytes, or more for larger headers.
func testDIB(header, width, height, depth, compression, used int, rest ...byte) []byte {
	b := make([]byte, 40)
	binary.LittleEndian.PutUint32(b, uint32(header))
	binary.LittleEndian.PutUint32(b[4:], uint32(int32(width)))
	binary.LittleEndian.PutUint32(b[8:], uint32(int32(height)))
	binary.LittleEndian.PutUint16(b[12:], 1)
	binary.LittleEndian.PutUint16(b[14:], uint16(depth))
	binary.LittleEndian.PutUint32(b[16:], uint32(compression))
	binary.LittleEndian.PutUint32(b[32:], uint32(used))
	return append(b, rest...)
}

func TestDIBToPNG(t *testing.T) {
	masks := []byte{0, 0, 0xff, 0, 0, 0xff, 0, 0, 0xff, 0, 0, 0}
	quad := []byte{0, 0, 0xff, 0, 0, 0xff, 0, 0, 0xff, 0, 0, 0, 0, 0, 0, 0}
	red, green := color.NRGBA{R: 255, A: 255}, color.NRGBA{G: 255, A: 255}
	blue, black := color.NRGBA{B: 255, A: 255}, color.NRGBA{A: 255}
	long := append(append([]byte{}, masks...), make([]byte, 124-52)...)
	for name, test := range map[string]struct {
		dib  []byte
		want [4]color.NRGBA // row by row from the top
	}{
		"32 bit bottom-up":  {testDIB(40, 2, 2, 32, 0, 0, quad...), [4]color.NRGBA{blue, black, red, green}},
		"32 bit top-down":   {testDIB(40, 2, -2, 32, 0, 0, quad...), [4]color.NRGBA{red, green, blue, black}},
		"32 bit with masks": {testDIB(40, 2, -2, 32, 3, 0, append(append([]byte{}, masks...), quad...)...), [4]color.NRGBA{red, green, blue, black}},
		"version 5 header":  {testDIB(124, 2, -2, 32, 3, 0, append(long, quad...)...), [4]color.NRGBA{red, green, blue, black}},
		"24 bit rows are padded": {testDIB(40, 2, -2, 24, 0, 0,
			0, 0, 0xff, 0, 0xff, 0, 9, 9, 0xff, 0, 0, 0, 0, 0, 9, 9), [4]color.NRGBA{red, green, blue, black}},
		"16 bit 565": {testDIB(40, 2, -2, 16, 3, 0,
			0, 0xf8, 0, 0, 0xe0, 7, 0, 0, 0x1f, 0, 0, 0, 0, 0xf8, 0xe0, 7, 0x1f, 0, 0, 0), [4]color.NRGBA{red, green, blue, black}},
		"8 bit palette": {testDIB(40, 2, -2, 8, 0, 4,
			append(append([]byte{}, quad...), 0, 1, 9, 9, 2, 3, 9, 9)...), [4]color.NRGBA{red, green, blue, black}},
		"1 bit palette": {testDIB(40, 2, -2, 1, 0, 2,
			append(append([]byte{}, quad[:8]...), 0x40, 0, 0, 0, 0x80, 0, 0, 0)...), [4]color.NRGBA{red, green, green, red}},
	} {
		encoded, err := dibPNG(test.dib)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if _, err := validateInputImage(encoded); err != nil {
			t.Errorf("%s: the service refuses the result: %v", name, err)
		}
		img, err := png.Decode(bytes.NewReader(encoded))
		if err != nil || img.Bounds().Dx() != 2 || img.Bounds().Dy() != 2 {
			t.Errorf("%s: %v %v", name, img, err)
			continue
		}
		for i, want := range test.want {
			if got := color.NRGBAModel.Convert(img.At(i%2, i/2)); got != want {
				t.Errorf("%s: pixel %d is %v, want %v", name, i, got, want)
			}
		}
	}
	for name, dib := range map[string][]byte{
		"empty": nil, "short header": make([]byte, 39), "truncated pixels": testDIB(40, 2, 2, 32, 0, 0, quad[:12]...),
		"no width": testDIB(40, 0, 2, 32, 0, 0, quad...), "huge": testDIB(40, 1<<30, 1<<30, 32, 0, 0),
		"minimum height": testDIB(40, 1, -1<<31, 32, 0, 0), "run length": testDIB(40, 2, 2, 8, 1, 0, make([]byte, 2048)...),
		"palette too long": testDIB(40, 2, 2, 8, 0, 1<<30, quad...), "palette index": testDIB(40, 1, 1, 8, 0, 1, 0, 0, 0, 0, 7, 0, 0, 0),
		"header past end": testDIB(1<<30, 2, 2, 32, 0, 0, quad...), "bad depth": testDIB(40, 2, 2, 7, 0, 0, quad...),
	} {
		if _, err := dibPNG(dib); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
