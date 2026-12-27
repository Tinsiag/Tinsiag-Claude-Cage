package transfermeta

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"errors"
	"path"
	"regexp"
	"strings"

	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/types"
)

var (
	// ErrOpaque names a container whose files cannot be looked at.
	ErrOpaque = errors.New("无法检查这种压缩包里的文件，请解压后逐个发送，或改用没有密码的 ZIP。")
	// ErrLegacyOffice names the binary Office formats. They store the author,
	// the company and earlier editors in places a rewrite could damage.
	ErrLegacyOffice = errors.New("旧版 Office 文档带有作者等信息，无法安全清除。请另存为 docx、xlsx、pptx 或 PDF 后再发送。")
)

// strictness makes the scrub complete instead of limited to places and time
// zones: nothing may remain that names a person, a device, a program or a
// time, and what cannot be looked at is refused.
type strictness struct {
	nested int    // levels of documents and archives that may still be opened
	budget *int64 // bytes all their entries may still unpack to
}

// CleanAttachment prepares a file that a phone sends to Claude. Text, pixels,
// sound and layout stay as they are; names in the text, in comments and in
// tracked changes are content and stay too.
func CleanAttachment(name string, data []byte) ([]byte, error) {
	budget := int64(256 << 20)
	return SanitizeBytes(name, data, Options{strict: &strictness{nested: 3, budget: &budget}})
}

// AttachmentMedia returns image, video or audio for a recording. The names
// cameras give their files hold the time, so callers choose a neutral one.
func AttachmentMedia(name string, data []byte) string {
	switch detectFormat(name, data) {
	case formatJPEG, formatPNG, formatGIF, formatWebP, formatTIFF:
		return "image"
	case formatMP3, formatWAV, formatFLAC:
		return "audio"
	case formatBMFF:
		if len(data) >= 12 && string(data[4:8]) == "ftyp" {
			switch brand := string(data[8:12]); {
			case strings.HasPrefix(brand, "hei"), strings.HasPrefix(brand, "hev"), strings.HasPrefix(brand, "mif"), strings.HasPrefix(brand, "msf"), strings.HasPrefix(brand, "avi"):
				return "image"
			case strings.HasPrefix(brand, "M4A"), strings.HasPrefix(brand, "M4B"):
				return "audio"
			}
		}
		return "video"
	}
	return ""
}

// check refuses what the strict scrub cannot vouch for and recognizes plain
// ZIP archives, also documents that carry another extension.
func (s *strictness) check(name string, data []byte, kind format) (format, error) {
	switch kind {
	case formatTIFF, formatBlocked:
		return kind, ErrUnsupported
	case formatUnknown:
	default:
		return kind, nil
	}
	for _, signature := range [][]byte{
		[]byte("Rar!\x1a\x07"), {'7', 'z', 0xbc, 0xaf, 0x27, 0x1c}, {0x1f, 0x8b}, {0x1f, 0x9d}, []byte("BZh"),
		{0xfd, '7', 'z', 'X', 'Z', 0}, {0x28, 0xb5, 0x2f, 0xfd}, {0x04, 0x22, 0x4d, 0x18}, []byte("MSCF"), []byte("xar!"),
	} {
		if bytes.HasPrefix(data, signature) {
			return kind, ErrOpaque
		}
	}
	switch {
	case len(data) > 262 && string(data[257:262]) == "ustar":
		return kind, ErrOpaque
	case bytes.HasPrefix(data, []byte{0xd0, 0xcf, 0x11, 0xe0, 0xa1, 0xb1, 0x1a, 0xe1}):
		return kind, ErrLegacyOffice
	case bytes.HasPrefix(bytes.TrimSpace(data[:min(len(data), 64)]), []byte(`{\rtf`)), bytes.HasPrefix(data, []byte("%!PS")):
		return kind, ErrUnsupported
	case !bytes.HasPrefix(data, []byte("PK\x03\x04")) && !bytes.HasPrefix(data, []byte("PK\x05\x06")):
		return kind, nil
	}
	switch strings.ToLower(path.Ext(name)) {
	case ".apk", ".aab", ".aar", ".jar", ".war", ".whl", ".ipa", ".xpi", ".vsix", ".nupkg":
		return kind, nil // Programs: a rewrite would break their signature.
	}
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return kind, ErrOpaque
	}
	for _, entry := range reader.File {
		switch entry.Name {
		case "[Content_Types].xml":
			return formatOOXML, nil
		case "mimetype":
			if content, err := readZipEntry(entry); err == nil && bytes.HasPrefix(content, []byte("application/vnd.oasis.opendocument")) {
				return formatODF, nil
			}
		}
	}
	return formatArchive, nil
}

// spend takes the unpacked size of one entry from the shared budget.
func (s *strictness) spend(size uint64) bool {
	if size > uint64(*s.budget) {
		return false
	}
	*s.budget -= int64(size)
	return true
}

func (s *strictness) inner() *strictness { return &strictness{nested: s.nested - 1, budget: s.budget} }

// Files a computer adds on its own: macOS keeps there where a file came from.
func archiveLitter(name string) bool {
	base := path.Base(name)
	return strings.HasPrefix(name, "__MACOSX/") || strings.HasPrefix(base, "._") || base == ".DS_Store" || strings.EqualFold(base, "Thumbs.db") || strings.EqualFold(base, "desktop.ini")
}

var (
	officeSavedPath = regexp.MustCompile(`(absPath\s[^>]*?\burl=")[^"]*"`)
	officeLocalFile = regexp.MustCompile(`(\bTarget=")(?i:file:)[^"]*?([^"/\\]*")`)
)

// cleanOfficePart removes the paths of the computer that saved a document;
// they contain the name of its user.
func cleanOfficePart(name string, data []byte) []byte {
	switch {
	case name == "xl/workbook.xml":
		return officeSavedPath.ReplaceAll(data, []byte(`${1}"`))
	case strings.HasSuffix(name, ".rels"):
		return officeLocalFile.ReplaceAll(data, []byte(`${1}${2}`))
	}
	return data
}

// cleanPDFObject removes what describes an object rather than draws it.
func cleanPDFObject(entry *model.XRefTableEntry, object types.Object) (changed bool, err error) {
	strip := func(dict types.Dict) bool {
		found := false
		for _, key := range []string{"Metadata", "PieceInfo", "LastModified"} {
			if dict[key] != nil {
				delete(dict, key)
				found = true
			}
		}
		return found
	}
	switch v := object.(type) {
	case types.Dict:
		if strip(v) {
			entry.Object, changed = v, true
		}
	case types.StreamDict:
		if v.Type() != nil && *v.Type() == "EmbeddedFile" {
			return false, ErrUnsupported
		}
		changed = strip(v.Dict)
		// Scanning apps store the photo as it was taken, with its location.
		if len(v.Raw) > 0 && v.HasSoleFilterNamed("DCTDecode") {
			clean, err := SanitizeBytes("image.jpg", v.Raw)
			if err != nil {
				return false, ErrUnsupported
			}
			if !bytes.Equal(clean, v.Raw) {
				length := int64(len(clean))
				v.Raw, v.StreamLength, v.StreamLengthObjNr = clean, &length, nil
				v.Update("Length", types.Integer(length))
				changed = true
			}
		}
		if changed {
			entry.Object = v
		}
	}
	return changed, nil
}

// strictBMFF blanks every description of a film, a recording or a HEIC photo.
// Boxes keep their size, so that no offset to picture or sound moves.
func (b *bmffCleaner) strictBox(box mediaBox, parent string) (done bool, err error) {
	switch box.kind {
	case "udta", "uuid", "XMP_", "\xa9xyz", "loci", "gps ", "gdat", "gdir", "gpri":
		if parent == "moof" || parent == "traf" {
			return false, ErrUnsupported // may be needed to play it
		}
		return true, b.free(box)
	case "meta":
		if parent != "" {
			return true, b.free(box)
		}
	case "mvhd", "tkhd", "mdhd":
		head, err := b.read(box.payload, 4)
		if err != nil {
			return false, err
		}
		size := int64(8) // created and changed, 32 bits each
		if head[0] == 1 {
			size = 16
		}
		if box.payload+4+size > box.end {
			return false, ErrUnsupported
		}
		b.patches = append(b.patches, filePatch{box.payload + 4, make([]byte, size)})
		return true, nil
	case "ftyp", "styp", "moov", "mdat", "free", "skip", "wide", "moof", "mfra", "sidx", "ssix", "pdin", "prft", "emsg":
	default:
		// Makers add boxes of their own next to the standard ones.
		if parent == "" || parent == "moov" && box.kind != "trak" && box.kind != "mvex" && box.kind != "iods" && box.kind != "cmov" && box.kind != "pssh" {
			return true, b.free(box)
		}
	}
	return false, nil
}

// blankItem is an item of a HEIC photo with the same size and no content.
func blankItem(kind string, value []byte) []byte {
	clean := make([]byte, len(value))
	switch kind {
	case "exif":
		start := uint64(4) + uint64(binary.BigEndian.Uint32(value))
		copy(clean, value[:4])
		if start+14 <= uint64(len(value)) {
			copy(clean[4:start], value[4:start]) // "Exif\0\0", if it is there
			copy(clean[start:], []byte{'M', 'M', 0, 42, 0, 0, 0, 8, 0, 0, 0, 0, 0, 0})
		}
	case "xmp":
		for i := range clean {
			clean[i] = ' '
		}
		copy(clean, `<x:xmpmeta xmlns:x="adobe:ns:meta/"/>`)
		if len(clean) < 37 {
			clear(clean)
		}
	}
	return clean
}

// strictMP3 keeps the audio frames only.
func strictMP3(data []byte) ([]byte, error) {
	for bytes.HasPrefix(data, []byte("ID3")) {
		if len(data) < 10 {
			return nil, ErrMalformed
		}
		size := 10 + int(data[6]&0x7f)<<21 + int(data[7]&0x7f)<<14 + int(data[8]&0x7f)<<7 + int(data[9]&0x7f)
		if data[5]&0x10 != 0 {
			size += 10
		}
		if size >= len(data) {
			return nil, ErrMalformed
		}
		data = data[size:]
	}
	data = bytes.TrimLeft(data, "\x00")
	for {
		n := len(data)
		switch {
		case n >= 128 && string(data[n-128:n-125]) == "TAG":
			data = data[:n-128]
			if n := len(data); n >= 227 && string(data[n-227:n-223]) == "TAG+" {
				data = data[:n-227]
			}
			continue
		case n >= 32 && string(data[n-32:n-24]) == "APETAGEX":
			size := int(binary.LittleEndian.Uint32(data[n-20:]))
			if binary.LittleEndian.Uint32(data[n-12:])&(1<<31) != 0 {
				size += 32
			}
			if size < 32 || size > n {
				return nil, ErrMalformed
			}
			data = data[:n-size]
			continue
		}
		break
	}
	if len(data) < 4 || data[0] != 0xff || data[1]&0xe0 != 0xe0 || bytes.Contains(data, []byte("APETAGEX")) || bytes.Contains(data, []byte("LYRICSBEGIN")) {
		return nil, ErrUnsupported
	}
	return data, nil
}

// strictFLAC keeps the description of the stream and its seek table.
func strictFLAC(data []byte) ([]byte, error) {
	out, at, last := bytes.NewBufferString("fLaC"), 4, -1
	for {
		if len(data)-at < 4 {
			return nil, ErrMalformed
		}
		size := int(data[at+1])<<16 | int(data[at+2])<<8 | int(data[at+3])
		if size > len(data)-at-4 {
			return nil, ErrMalformed
		}
		if kind := data[at] & 0x7f; kind == 0 || kind == 3 {
			last = out.Len()
			out.WriteByte(kind)
			out.Write(data[at+1 : at+4+size])
		}
		end := data[at]&0x80 != 0
		at += 4 + size
		if end {
			break
		}
	}
	if last < 0 {
		return nil, ErrMalformed
	}
	out.Bytes()[last] |= 0x80
	out.Write(data[at:])
	return out.Bytes(), nil
}
