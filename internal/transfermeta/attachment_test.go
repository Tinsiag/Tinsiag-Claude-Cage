package transfermeta

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image/jpeg"
	"strings"
	"testing"

	"github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"
)

// Everything here names a person, a device, a program or a time.
var privateValues = []string{"Zhang San", "Secret Company", "AcmePhone", "AC9000", "2026:12:27", "D:2026", "31,23N", "+31.2300", "zhangsan", "Private Studio"}

func cleanOf(t *testing.T, name string, data []byte) []byte {
	t.Helper()
	clean, err := CleanAttachment(name, data)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	for _, value := range privateValues {
		if bytes.Contains(clean, []byte(value)) {
			t.Fatalf("%s kept %q", name, value)
		}
	}
	return clean
}

func photoWithOwner(t *testing.T) []byte {
	t.Helper()
	data := jpegWithMetadata(t)
	return append(appendJPEGSegment(append([]byte{}, data[:2]...), 0xe1, []byte("Exif\x00\x00AcmePhone AC9000 2026:12:27 31,23N Zhang San")), data[2:]...)
}

func TestAttachmentPhotosLoseEverythingButTheirPixels(t *testing.T) {
	photo := photoWithOwner(t)
	before, err := jpeg.Decode(bytes.NewReader(photo))
	if err != nil {
		t.Fatal(err)
	}
	after, err := jpeg.Decode(bytes.NewReader(cleanOf(t, "IMG_20261227.jpg", photo)))
	if err != nil || !imagesEqual(before, after) {
		t.Fatal("pixels changed", err)
	}
	cleanOf(t, "x.png", append(pngWithMetadata(t)[:33], append(pngChunk("tEXt", []byte("Author\x00Zhang San")), pngWithMetadata(t)[33:]...)...))
	cleanOf(t, "x.gif", gifWithMetadata(t))
	cleanOf(t, "x.webp", webpWithMetadata())
	// A wrong extension does not hide a photo.
	cleanOf(t, "notes.txt", photo)
}

func pdfWithOwner(t *testing.T) []byte {
	t.Helper()
	photo, content := photoWithOwner(t), "BT /F1 12 Tf 30 40 Td (Readable text) Tj ET /Im1 Do"
	xmp := strings.Replace(string(regionalXMP()), "Readable title", "Zhang San   ", 1)
	objects := []string{
		`<< /Type /Catalog /Pages 2 0 R /Lang (zh-CN) /Metadata 7 0 R /PieceInfo << /Private << /Private (Private Studio) >> >> >>`,
		`<< /Type /Pages /Count 1 /Kids [3 0 R] >>`,
		`<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 200] /Resources << /Font << /F1 5 0 R >> /XObject << /Im1 8 0 R >> >> /Contents 4 0 R /Metadata 7 0 R /LastModified (D:20261227010203+08'00') >>`,
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(content), content),
		`<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>`,
		`<< /Title (zhangsan CV) /Author (Zhang San) /Company (Secret Company) /Creator (Private Studio) /Producer (Private Studio) /CreationDate (D:20261227010203+08'00') >>`,
		fmt.Sprintf("<< /Type /Metadata /Subtype /XML /Length %d >>\nstream\n%s\nendstream", len(xmp), xmp),
		fmt.Sprintf("<< /Type /XObject /Subtype /Image /Width 8 /Height 6 /ColorSpace /DeviceRGB /BitsPerComponent 8 /Filter /DCTDecode /Metadata 7 0 R /Length %d >>\nstream\n%s\nendstream", len(photo), photo),
	}
	var out bytes.Buffer
	out.WriteString("%PDF-1.7\n")
	var offsets []int
	for i, object := range objects {
		offsets = append(offsets, out.Len())
		fmt.Fprintf(&out, "%d 0 obj\n%s\nendobj\n", i+1, object)
	}
	xref := out.Len()
	fmt.Fprintf(&out, "xref\n0 %d\n0000000000 65535 f \n", len(objects)+1)
	for _, offset := range offsets {
		fmt.Fprintf(&out, "%010d 00000 n \n", offset)
	}
	fmt.Fprintf(&out, "trailer\n<< /Size %d /Root 1 0 R /Info 6 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, xref)
	return out.Bytes()
}

func TestAttachmentPDFKeepsItsPagesOnly(t *testing.T) {
	clean := cleanOf(t, "report.pdf", pdfWithOwner(t))
	ctx, err := api.ReadContext(context.Background(), bytes.NewReader(clean), model.NewStatelessConfiguration())
	if err != nil {
		t.Fatal(err)
	}
	if err := api.ValidateContext(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	page, _, _, err := ctx.PageDict(context.Background(), 1, false)
	if err != nil {
		t.Fatal(err)
	}
	if content, err := ctx.PageContent(page, 1); err != nil || !strings.HasPrefix(string(content), "BT /F1 12 Tf 30 40 Td (Readable text) Tj ET") {
		t.Fatalf("page changed: %q %v", content, err)
	}
	if ctx.Info != nil {
		if info, err := ctx.DereferenceDict(*ctx.Info); err != nil || len(info) != 0 {
			t.Fatal("document properties remained", info, err)
		}
	}
	if bytes.Contains(clean, []byte("/Metadata")) || bytes.Contains(clean, []byte("/PieceInfo")) || !bytes.Contains(clean, []byte("/DCTDecode")) {
		t.Fatal("descriptions remained or the picture was lost")
	}
	if _, err := CleanAttachment("signed.pdf", testPDF(true)); err == nil {
		t.Fatal("a signed document was rewritten")
	}
}

func TestAttachmentVideoKeepsItsSamplesInPlace(t *testing.T) {
	media := box("mdat", []byte("encoded audio video sample bytes"))
	when := binary.BigEndian.AppendUint32(nil, 0xe5f6a7b8)
	header := func(kind string, version byte) []byte {
		times := append(append([]byte{version, 0, 0, 0}, when...), when...)
		if version == 1 {
			times = append(times, append(when, when...)...)
		}
		return box(kind, times, []byte("rest of the header"))
	}
	keys := append([]byte{0, 0, 0, 0, 0, 0, 0, 1}, box("mdta", []byte("com.android.manufacturer"))...)
	meta := box("meta", make([]byte, 4), box("keys", keys), box("ilst", box("\x00\x00\x00\x01", box("data", make([]byte, 8), []byte("AcmePhone")))))
	sampleTable := box("stbl", box("stco", []byte{0, 0, 0, 0, 0, 0, 0, 1, 0, 0, 0, 32}))
	moov := box("moov", header("mvhd", 0), meta,
		box("udta", box("\xa9mod", []byte("AC9000")), box("\xa9xyz", []byte("+31.2300+121.4700/"))),
		box("trak", header("tkhd", 1), box("udta", []byte("Zhang San")), box("mdia", header("mdhd", 0), box("hdlr", make([]byte, 8), []byte("vide"), make([]byte, 13)), box("minf", sampleTable))),
		box("acme", []byte("AcmePhone private")))
	data := bytes.Join([][]byte{box("ftyp", []byte("isom\x00\x00\x00\x00isom")), media, moov, box("uuid", make([]byte, 16), []byte("AC9000 2026:12:27")), box("vndr", []byte("Zhang San"))}, nil)
	for _, name := range []string{"VID_20261227.mp4", "clip.mov", "voice.m4a"} {
		clean := cleanOf(t, name, data)
		if len(clean) != len(data) || !bytes.Contains(clean, media) || !bytes.Contains(clean, sampleTable) || bytes.Contains(clean, when) || bytes.Count(clean, []byte("rest of the header")) != 3 {
			t.Fatal(name, "samples, offsets or times are wrong")
		}
	}
	timed := box("moov", box("trak", box("mdia", box("hdlr", make([]byte, 8), []byte("meta"), make([]byte, 13)))))
	if _, err := CleanAttachment("drone.mp4", append(box("ftyp", []byte("isom\x00\x00\x00\x00")), timed...)); err == nil {
		t.Fatal("a track of positions was let through")
	}
}

func TestAttachmentHEICKeepsItsPicture(t *testing.T) {
	exif := append([]byte{0, 0, 0, 6}, []byte("Exif\x00\x00II*\x00\x08\x00\x00\x00 AcmePhone AC9000 2026:12:27 31,23N")...)
	xmp := []byte(`<x:xmpmeta xmlns:x="adobe:ns:meta/"><creator>Zhang San</creator></x:xmpmeta>`)
	private, pixels := []byte("AcmePhone private"), []byte("coded picture bytes")
	item := func(id byte, kind string, rest string) []byte {
		return box("infe", []byte{2, 0, 0, 0, 0, id, 0, 0}, []byte(kind), []byte("\x00"+rest))
	}
	iinf := box("iinf", []byte{0, 0, 0, 0, 0, 4}, item(1, "Exif", ""), item(2, "mime", "application/rdf+xml\x00\x00"), item(3, "uri ", "urn:acme\x00"), item(4, "hvc1", ""))
	parts := [][]byte{exif, xmp, private, pixels}
	locate := func(start int) []byte {
		v := []byte{0, 0, 0, 0, 0x44, 0, 0, byte(len(parts))}
		for i, part := range parts {
			v = append(binary.BigEndian.AppendUint16(v, uint16(i+1)), 0, 0, 0, 1)
			v = binary.BigEndian.AppendUint32(binary.BigEndian.AppendUint32(v, uint32(start)), uint32(len(part)))
			start += len(part)
		}
		return box("iloc", v)
	}
	ftyp := box("ftyp", []byte("heic\x00\x00\x00\x00mif1"))
	size := len(box("meta", make([]byte, 4), iinf, locate(0)))
	meta := box("meta", make([]byte, 4), iinf, locate(len(ftyp)+size+8))
	data := bytes.Join([][]byte{ftyp, meta, box("mdat", parts...)}, nil)
	clean := cleanOf(t, "IMG_1.heic", data)
	if len(clean) != len(data) || !bytes.HasSuffix(clean, pixels) || !bytes.Contains(clean, meta) || bytes.Contains(clean, private) || !bytes.Contains(clean, []byte("MM\x00*\x00\x00\x00\x08")) {
		t.Fatal("the picture moved or private data remained")
	}
	if AttachmentMedia("a.heic", data) != "image" || AttachmentMedia("a.mp4", box("ftyp", []byte("isom\x00\x00\x00\x00"))) != "video" || AttachmentMedia("a", box("ftyp", []byte("M4A \x00\x00\x00\x00"))) != "audio" || AttachmentMedia("a.txt", []byte("text")) != "" {
		t.Fatal("kind of recording not recognized")
	}
}

func TestAttachmentAudioKeepsItsFrames(t *testing.T) {
	audio := append([]byte{255, 251, 144, 100}, bytes.Repeat([]byte{1, 2, 3, 4}, 60)...)
	ape := func() []byte {
		body := append([]byte("artist Zhang San"), []byte("APETAGEX")...)
		body = binary.LittleEndian.AppendUint32(body, 2000)
		body = binary.LittleEndian.AppendUint32(body, uint32(16+32))
		return append(body, make([]byte, 16)...)
	}()
	v1 := append([]byte("TAGZhang San"), make([]byte, 116)...)
	data := bytes.Join([][]byte{append([]byte("ID3\x04\x00\x00\x00\x00\x00\x20"), []byte("TPE1 Zhang San, Secret Company  ")...), audio, ape, v1}, nil)
	if clean := cleanOf(t, "song.mp3", data); !bytes.Equal(clean, audio) {
		t.Fatalf("%d bytes left of %d", len(clean), len(audio))
	}
	block := func(kind byte, body string) []byte {
		return append([]byte{kind, 0, 0, byte(len(body))}, body...)
	}
	info := string(make([]byte, 34))
	flac := bytes.Join([][]byte{[]byte("fLaC"), block(0, info), block(4, "ARTIST=Zhang San"), block(3, "seek points here  "), block(0x80|6, "AcmePhone"), {255, 248, 9, 9}}, nil)
	want := bytes.Join([][]byte{[]byte("fLaC"), block(0, info), block(0x80|3, "seek points here  "), {255, 248, 9, 9}}, nil)
	if clean := cleanOf(t, "song.flac", flac); !bytes.Equal(clean, want) {
		t.Fatalf("%q", clean)
	}
}

func officeFile(t *testing.T, extra map[string]string) []byte {
	entries := map[string]string{
		"[Content_Types].xml": `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"/>`,
		"docProps/core.xml":   `<cp:coreProperties xmlns:cp="http://schemas.openxmlformats.org/package/2006/metadata/core-properties" xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:creator>Zhang San</dc:creator></cp:coreProperties>`,
		"docProps/app.xml":    `<Properties xmlns="http://schemas.openxmlformats.org/officeDocument/2006/extended-properties"><Company>Secret Company</Company></Properties>`,
	}
	for name, content := range extra {
		entries[name] = content
	}
	return makeZip(t, entries)
}

func TestAttachmentDocumentsAreCleanedInside(t *testing.T) {
	sheet := officeFile(t, map[string]string{"xl/workbook.xml": `<workbook><x15ac:absPath url="C:\Users\zhangsan\Documents\" xmlns:x15ac="x"/><sheets/></workbook>`})
	document := officeFile(t, map[string]string{
		"word/document.xml":                  "<w:document>Readable text</w:document>",
		"word/media/image1.jpg":              string(photoWithOwner(t)),
		"word/embeddings/Sheet1.xlsx":        string(sheet), // every chart has one
		"word/_rels/settings.xml.rels":       `<Relationships><Relationship Id="rId1" Target="file:///C:\Users\zhangsan\Templates\Normal.dotm" TargetMode="External"/></Relationships>`,
		"word/_rels/document.xml.rels":       `<Relationships><Relationship Id="rId2" Target="https://example.com/a" TargetMode="External"/></Relationships>`,
		"word/embeddings/oleObject.bin.note": "plain",
	})
	for _, name := range []string{"report.docx", "report.docx.1", "report.zip"} {
		entries := readZipEntries(t, cleanOf(t, name, document))
		if string(entries["word/document.xml"]) != "<w:document>Readable text</w:document>" || !strings.Contains(string(entries["word/_rels/settings.xml.rels"]), `Target="Normal.dotm"`) || !strings.Contains(string(entries["word/_rels/document.xml.rels"]), `Target="https://example.com/a"`) {
			t.Fatal(name, "content changed")
		}
		inner := readZipEntries(t, entries["word/embeddings/Sheet1.xlsx"])
		for part, content := range inner {
			for _, value := range privateValues {
				if bytes.Contains(content, []byte(value)) {
					t.Fatalf("%s: embedded %s kept %q", name, part, value)
				}
			}
		}
		if !strings.Contains(string(inner["xl/workbook.xml"]), `absPath url="" xmlns`) || !strings.Contains(string(inner["xl/workbook.xml"]), "<sheets/>") {
			t.Fatalf("%s", inner["xl/workbook.xml"])
		}
	}
	// Outside a phone's attachments the old rule stands.
	if _, err := SanitizeBytes("report.docx", document); err == nil {
		t.Fatal("embedded documents are not opened by the ordinary scrub")
	}
}

func TestAttachmentArchivesAreCleanedOneByOne(t *testing.T) {
	inner := makeZip(t, map[string]string{"photos/b.jpg": string(photoWithOwner(t)), "readme.txt": "Readable text"})
	data := makeZip(t, map[string]string{
		"a.jpg": string(photoWithOwner(t)), "docs/report.docx": string(officeFile(t, map[string]string{"word/document.xml": "text"})), "inner.zip": string(inner),
		"notes.txt": "Readable text", "__MACOSX/._a.jpg": "where from zhangsan", ".DS_Store": "zhangsan",
	})
	clean := cleanOf(t, "photos.zip", data)
	entries := readZipEntries(t, clean)
	if len(entries) != 4 || string(entries["notes.txt"]) != "Readable text" || string(readZipEntries(t, entries["inner.zip"])["readme.txt"]) != "Readable text" {
		t.Fatalf("%d entries", len(entries))
	}
	for name, content := range readZipEntries(t, entries["inner.zip"]) {
		if bytes.Contains(content, []byte("AC9000")) {
			t.Fatal("inner archive kept a device name in", name)
		}
	}
	reader, _ := zip.NewReader(bytes.NewReader(clean), int64(len(clean)))
	for _, entry := range reader.File {
		// The writer repeats the fixed time in the extra field.
		if entry.Modified.Year() != 1980 || len(entry.Extra) != 0 && !bytes.HasPrefix(entry.Extra, []byte("UT\x05\x00\x01\x00\xa6\xce\x12")) {
			t.Fatal("entry kept its time or owner", entry.Name, entry.Modified, entry.Extra)
		}
	}
	deep := []byte("text")
	for range 6 {
		deep = makeZip(t, map[string]string{"next.zip": string(deep)})
	}
	if _, err := CleanAttachment("deep.zip", deep); err == nil {
		t.Fatal("an endless nest was opened")
	}
	locked := makeZip(t, map[string]string{"a.jpg": "x"})
	for at := bytes.Index(locked, []byte("PK\x01\x02")); at >= 0; at = -1 {
		locked[at+10], locked[at+11] = 99, 0 // AES
	}
	if _, err := CleanAttachment("locked.zip", locked); !errors.Is(err, ErrOpaque) {
		t.Fatal(err)
	}
	// A program keeps its signature.
	if clean, err := CleanAttachment("app.apk", data); err != nil || !bytes.Equal(clean, data) {
		t.Fatal("program rewritten", err)
	}
}

func TestAttachmentRefusesWhatItCannotCheck(t *testing.T) {
	for name, tc := range map[string]struct {
		data []byte
		want error
	}{
		"a.rar":  {[]byte("Rar!\x1a\x07\x01\x00"), ErrOpaque},
		"a.7z":   {[]byte("7z\xbc\xaf\x27\x1c1234"), ErrOpaque},
		"a.tgz":  {[]byte{0x1f, 0x8b, 8, 0}, ErrOpaque},
		"a.tar":  {append(append(make([]byte, 257), "ustar"...), make([]byte, 300)...), ErrOpaque},
		"a.doc":  {append([]byte{0xd0, 0xcf, 0x11, 0xe0, 0xa1, 0xb1, 0x1a, 0xe1}, "Zhang San"...), ErrLegacyOffice},
		"a.rtf":  {[]byte(`{\rtf1{\info{\author Zhang San}}}`), ErrUnsupported},
		"a.tiff": {tiffWithGPS(t), ErrUnsupported},
		"a.mkv":  {[]byte{0x1a, 0x45, 0xdf, 0xa3}, ErrUnsupported},
		"a.ogg":  {[]byte("OggS1234"), ErrUnsupported},
		"a.jpg":  {[]byte("not a photo"), ErrUnsupported},
		"b.zip":  {makeZip(t, map[string]string{"a.rar": "Rar!\x1a\x07\x01\x00"}), ErrOpaque},
	} {
		if clean, err := CleanAttachment(name, tc.data); !errors.Is(err, tc.want) || clean != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, data := range map[string][]byte{"main.go": []byte("package main"), "数据.csv": []byte("a,b\n1,2\n"), "empty": nil, "tool.bin": {0x7f, 'E', 'L', 'F', 1, 2}} {
		if clean, err := CleanAttachment(name, data); err != nil || !bytes.Equal(clean, data) {
			t.Errorf("%s changed: %v", name, err)
		}
	}
}
