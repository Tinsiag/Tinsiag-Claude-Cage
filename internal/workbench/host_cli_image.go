package workbench

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/png"
	"math/bits"
	"net/http"
	"strings"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/desktopclient"
)

const (
	cliPasteOpen  = "\x1b[200~"
	cliPasteClose = "\x1b[201~"
	// Ctrl+V as a terminal without its own paste shortcut sends it.
	cliCtrlV = "\x16"
	// Alt+V, for terminals that keep Ctrl+V to themselves.
	cliAltV = "\x1bv"
)

const maxImagePixels = 40_000_000

var errCLIImageSize = errors.New("图片不能超过 20 MB 或 4000 万像素")

// cliImagePaste delivers an image on the host clipboard to a guest program.
// The guest cannot read that clipboard and a terminal only carries text, so a
// paste key typed while it holds an image is replaced with the path of an
// uploaded copy, exactly as the workbench terminal does. The clipboard is read
// only for a paste typed at the host terminal. Without an image, or when the
// upload fails, the original bytes reach the program unchanged.
type cliImagePaste struct {
	// enabled reports whether the program accepts bracketed pastes.
	enabled   func() bool
	clipboard func() ([]byte, error)
	upload    func(context.Context, []byte) (string, error)

	inside bool
	held   []byte
	err    error
}

// filter forwards data through send. It runs on the input goroutine, so keys
// typed during an upload stay queued behind the path.
func (p *cliImagePaste) filter(ctx context.Context, data []byte, send func([]byte) error) error {
	if len(p.held) > 0 {
		data = append(p.held, data...)
		p.held = nil
	}
	if !p.enabled() {
		p.inside = false
		return cliSend(data, send)
	}
	for len(data) > 0 {
		if p.inside {
			i := bytes.Index(data, []byte(cliPasteClose))
			if i < 0 {
				keep := cliPasteCloseSuffix(data)
				p.held = bytes.Clone(data[len(data)-keep:])
				return cliSend(data[:len(data)-keep], send)
			}
			i += len(cliPasteClose)
			p.inside = false
			if err := cliSend(data[:i], send); err != nil {
				return err
			}
			data = data[i:]
			continue
		}
		at, token := len(data), ""
		for _, t := range []string{cliPasteOpen, cliCtrlV, cliAltV} {
			if i := bytes.Index(data, []byte(t)); i >= 0 && i < at {
				at, token = i, t
			}
		}
		if err := cliSend(data[:at], send); err != nil {
			return err
		}
		data = data[at:]
		if token == "" {
			return nil
		}
		if token == cliPasteOpen {
			rest := data[len(token):]
			if len(rest) < len(cliPasteClose) && strings.HasPrefix(cliPasteClose, string(rest)) {
				p.held = bytes.Clone(data)
				return nil
			}
			if !bytes.HasPrefix(rest, []byte(cliPasteClose)) {
				p.inside = true
				if err := cliSend(data[:len(token)], send); err != nil {
					return err
				}
				data = rest
				continue
			}
			// A terminal reports pasting a clipboard without text as an empty paste.
			token += cliPasteClose
		}
		data = data[len(token):]
		if err := send([]byte(p.replace(ctx, token))); err != nil {
			return err
		}
	}
	return nil
}

func (p *cliImagePaste) replace(ctx context.Context, token string) string {
	img, err := p.clipboard()
	if err == nil && len(img) == 0 {
		return token
	}
	var path string
	if err == nil {
		path, err = p.upload(ctx, img)
	}
	if err != nil {
		if ctx.Err() == nil { // Ending the session during an upload is no failure.
			p.err = err
		}
		return token
	}
	p.err = nil
	return cliPasteOpen + "'" + path + "' " + cliPasteClose
}

func cliSend(data []byte, send func([]byte) error) error {
	if len(data) == 0 {
		return nil
	}
	return send(data)
}

// cliPasteCloseSuffix is the length of a closing mark cut off at the end of data.
func cliPasteCloseSuffix(data []byte) int {
	for n := min(len(data), len(cliPasteClose)-1); n > 0; n-- {
		if strings.HasPrefix(cliPasteClose, string(data[len(data)-n:])) {
			return n
		}
	}
	return 0
}

func uploadCLIImage(ctx context.Context, c *desktopclient.Controller, session string, img []byte) (string, error) {
	if len(img) > maxImageBytes {
		return "", errCLIImageSize
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var result struct {
		Path string `json:"path"`
	}
	request := imageInputRequest{PNG: base64.StdEncoding.EncodeToString(img), Target: "terminal", ID: session}
	code, reason, err := c.CallReason(ctx, http.MethodPost, "/api/input/image", request, &result)
	if err != nil {
		return "", err
	}
	if code != http.StatusOK {
		if reason == "" {
			reason = fmt.Sprintf("HTTP %d", code)
		}
		return "", errors.New(reason)
	}
	if result.Path == "" || strings.ContainsAny(result.Path, "'\r\n\x00\x1b") {
		return "", errors.New("图片保存路径无效")
	}
	return result.Path, nil
}

// trimPNG drops what follows the last chunk: global memory is often larger
// than the data stored in it. It returns nil for anything but a whole PNG.
func trimPNG(data []byte) []byte {
	const signature = "\x89PNG\r\n\x1a\n"
	if !bytes.HasPrefix(data, []byte(signature)) {
		return nil
	}
	for at := len(signature); len(data)-at >= 12; {
		size := int64(binary.BigEndian.Uint32(data[at:])) + 12
		if size > int64(len(data)-at) {
			return nil
		}
		end := at + int(size)
		if string(data[at+4:at+8]) == "IEND" {
			return data[:end]
		}
		at = end
	}
	return nil
}

// dibPNG converts a packed device-independent bitmap (CF_DIB) to PNG. Windows
// derives this format from every other bitmap format on the clipboard. Its
// fourth byte is usually left at zero, so the image is treated as opaque.
func dibPNG(dib []byte) ([]byte, error) {
	invalid := errors.New("剪贴板图片格式不受支持")
	if len(dib) < 40 {
		return nil, invalid
	}
	u32 := func(at int) uint32 { return binary.LittleEndian.Uint32(dib[at:]) }
	header := int64(u32(0))
	width, height := int64(int32(u32(4))), int64(int32(u32(8)))
	depth, compression, used := int64(binary.LittleEndian.Uint16(dib[14:])), u32(16), int64(u32(32))
	bottomUp := height > 0
	if !bottomUp {
		height = -height
	}
	if header < 40 || header > int64(len(dib)) || width <= 0 || height <= 0 {
		return nil, invalid
	}
	if width > maxImagePixels || height > maxImagePixels || width*height > maxImagePixels {
		return nil, errCLIImageSize
	}
	masks := [3]uint32{0xff0000, 0xff00, 0xff}
	if depth == 16 {
		masks = [3]uint32{0x7c00, 0x3e0, 0x1f}
	}
	offset := header
	switch {
	case compression == 0:
	case (compression == 3 || compression == 6) && (depth == 16 || depth == 32) && len(dib) >= 52:
		// The masks follow a 40-byte header and are fields of the longer ones.
		masks = [3]uint32{u32(40), u32(44), u32(48)}
		if header == 40 {
			offset += 12
			if compression == 6 {
				offset += 4
			}
		}
	default:
		return nil, invalid
	}
	var palette []byte
	switch depth {
	case 1, 4, 8:
		if used == 0 {
			used = 1 << depth
		}
		if used > 1<<depth || offset+used*4 > int64(len(dib)) {
			return nil, invalid
		}
		palette = dib[offset : offset+used*4]
	case 16, 24, 32:
	default:
		return nil, invalid
	}
	if used > 256 {
		return nil, invalid
	}
	offset += used * 4
	stride := (width*depth + 31) / 32 * 4
	if offset+stride*height > int64(len(dib)) {
		return nil, invalid
	}
	channel := func(pixel, mask uint32) byte {
		if mask == 0 {
			return 0
		}
		shift := bits.TrailingZeros32(mask)
		return byte(uint64(pixel&mask>>shift) * 255 / uint64(mask>>shift))
	}
	out := image.NewNRGBA(image.Rect(0, 0, int(width), int(height)))
	plain := masks == [3]uint32{0xff0000, 0xff00, 0xff}
	for y := range int(height) {
		from := y
		if bottomUp {
			from = int(height) - 1 - y
		}
		row := dib[offset+int64(from)*stride:][:stride]
		dst := out.Pix[y*out.Stride:]
		for x := range int(width) {
			px := dst[x*4 : x*4+4]
			px[3] = 0xff
			switch {
			case depth <= 8:
				bit := x * int(depth)
				index := int(row[bit/8]>>(8-int(depth)-bit%8)) & (1<<depth - 1)
				if index*4+4 > len(palette) {
					return nil, invalid
				}
				px[0], px[1], px[2] = palette[index*4+2], palette[index*4+1], palette[index*4]
			case depth == 24 || depth == 32 && plain:
				at := x * int(depth) / 8
				px[0], px[1], px[2] = row[at+2], row[at+1], row[at]
			default:
				var pixel uint32
				if depth == 16 {
					pixel = uint32(binary.LittleEndian.Uint16(row[x*2:]))
				} else {
					pixel = binary.LittleEndian.Uint32(row[x*4:])
				}
				px[0], px[1], px[2] = channel(pixel, masks[0]), channel(pixel, masks[1]), channel(pixel, masks[2])
			}
		}
	}
	var encoded bytes.Buffer
	encoder := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := encoder.Encode(&encoded, out); err != nil {
		return nil, err
	}
	return encoded.Bytes(), nil
}
