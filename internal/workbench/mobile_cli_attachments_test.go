package workbench

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/jpeg"
	"image/png"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestSessionOptionsNeverSkipPermissions(t *testing.T) {
	for _, tc := range []struct {
		options sessionOptions
		want    bool
	}{
		{sessionOptions{}, true}, {sessionOptions{"opus", "xhigh", "plan"}, true}, {sessionOptions{"haiku", "", "acceptEdits"}, true},
		{sessionOptions{PermissionMode: "bypassPermissions"}, false}, {sessionOptions{PermissionMode: "dontAsk"}, false},
		{sessionOptions{Model: "--dangerously-skip-permissions"}, false}, {sessionOptions{Model: "opus --x"}, false}, {sessionOptions{Effort: "9"}, false},
	} {
		if tc.options.valid() != tc.want {
			t.Errorf("%+v", tc.options)
		}
	}
	f := newLiveFixture(t)
	if w := request(f.s, "POST", f.url+"/options", f.s.origin, `{"permission_mode":"bypassPermissions"}`, true); w.Code != 400 {
		t.Fatal("skipping permissions was accepted", w.Code)
	}
	// Nothing runs yet, so the choice is only saved for the next start.
	if w := request(f.s, "POST", f.url+"/options", f.s.origin, `{"model":"opus","effort":"high","permission_mode":"plan"}`, true); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	record, err := f.s.mobileCLI.record(f.s.profile, f.url[len("/api/mobile/cli/sessions/"):])
	if err != nil || record.Options != (sessionOptions{"opus", "high", "plan"}) {
		t.Fatal(record.Options, err)
	}
}

func TestAttachmentPiecesBelongToOneSession(t *testing.T) {
	f := newLiveFixture(t)
	post := func(url string, body any) (int, map[string]any) {
		data, _ := json.Marshal(body)
		w := request(f.s, "POST", url+"/attachments", f.s.origin, string(data), true)
		reply := map[string]any{}
		_ = json.Unmarshal(w.Body.Bytes(), &reply)
		return w.Code, reply
	}
	if code, _ := post(f.url, map[string]any{"op": "start", "size": maxMobileAttachment + 1}); code != 400 {
		t.Fatal("oversized picture accepted", code)
	}
	if code, _ := post(f.url, map[string]any{"op": "start", "size": maxMobileFile + 1, "name": "a.pdf"}); code != 400 {
		t.Fatal("oversized file accepted", code)
	}
	if code, reply := post(f.url, map[string]any{"op": "start", "size": maxMobileAttachment + 1, "name": "a.pdf"}); code != 200 {
		t.Fatal("a larger file was refused", code)
	} else if code, _ = post(f.url, map[string]any{"op": "cancel", "upload_id": reply["upload_id"]}); code != 200 {
		t.Fatal(code)
	}
	code, reply := post(f.url, map[string]any{"op": "start", "size": 6})
	id, _ := reply["upload_id"].(string)
	if code != 200 || !mobileID(id) {
		t.Fatal(code, reply)
	}
	piece := base64.StdEncoding.EncodeToString([]byte("abc"))
	if code, reply = post(f.url, map[string]any{"op": "chunk", "upload_id": id, "offset": 0, "data": piece}); code != 200 || reply["received"] != 3.0 {
		t.Fatal(code, reply)
	}
	for name, body := range map[string]map[string]any{
		"changed":  {"op": "chunk", "upload_id": id, "offset": 0, "data": base64.StdEncoding.EncodeToString([]byte("abd"))},
		"negative": {"op": "chunk", "upload_id": id, "offset": -1, "data": piece},
		"too long": {"op": "chunk", "upload_id": id, "offset": 3, "data": base64.StdEncoding.EncodeToString([]byte("abcd"))},
		"unknown":  {"op": "chunk", "upload_id": uuid.NewString(), "offset": 3, "data": piece},
	} {
		if code, _ := post(f.url, body); code != 409 && code != 410 {
			t.Fatal(name, code)
		}
	}
	if code, _ := post(f.url, map[string]any{"op": "finish", "upload_id": id}); code != 410 {
		t.Fatal("incomplete picture accepted", code)
	}
	if len(f.s.mobileAttachments.uploads) != 0 {
		t.Fatal("a failed upload was kept")
	}
}

func TestAttachmentPiecesArriveInAnyOrder(t *testing.T) {
	data := bytes.Repeat([]byte("0123456789"), 13)
	up := &mobileAttachment{size: int64(len(data))}
	for _, at := range []int{80, 0, 120, 40, 0, 80} { // two are repeated
		if !up.add(int64(at), data[at:min(at+40, len(data))]) {
			t.Fatal("refused the piece at", at)
		}
	}
	if !bytes.Equal(up.whole(), data) {
		t.Fatalf("%q", up.whole())
	}
	gap := &mobileAttachment{size: 9}
	if !gap.add(0, []byte("abc")) || !gap.add(6, []byte("ghi")) || gap.whole() != nil {
		t.Fatal("a file with a gap counts as whole")
	}
	overlap := &mobileAttachment{size: 6}
	if !overlap.add(0, []byte("abcd")) || overlap.add(2, []byte("cdef")) || overlap.whole() != nil {
		t.Fatal("overlapping pieces were joined")
	}
	if up.add(130, []byte("x")) || up.add(-1, []byte("x")) || up.add(0, nil) {
		t.Fatal("a piece outside the file was taken")
	}
}

func TestAttachedFilesAreCleanedOrRefused(t *testing.T) {
	var photo bytes.Buffer
	_ = jpeg.Encode(&photo, image.NewNRGBA(image.Rect(0, 0, 4, 4)), nil)
	exif := append(append([]byte{0xff, 0xd8, 0xff, 0xe1, 0, 18}, []byte("Exif\x00\x00SECRETPLACE"[:16])...), photo.Bytes()[2:]...)
	for _, tc := range []struct{ name, want, data string }{
		{"报告 v1.txt", "报告 v1.txt", "text"},
		{"IMG_20261227_101112.JPG", "image.jpg", string(exif)},
		{"../../etc/passwd", "passwd", "text"},
		{`C:\Users\me\notes.md`, "notes.md", "text"},
		{"a\"b<c>\n.txt", "a_b_c__.txt", "text"},
		{".bashrc", "file.bashrc", "text"},
		{"...", "file", "text"},
		{strings.Repeat("长", 200) + ".csv", strings.Repeat("长", 58) + ".csv", "text"},
	} {
		name, data, err := cleanAttachedFile(tc.name, []byte(tc.data))
		if err != nil || name != tc.want || bytes.Contains(data, []byte("SECRET")) {
			t.Errorf("%q became %q: %v", tc.name, name, err)
		}
	}
	for name, data := range map[string]string{"a.rar": "Rar!\x1a\x07\x00", "a.doc": "\xd0\xcf\x11\xe0\xa1\xb1\x1a\xe1", "a.mkv": "\x1a\x45\xdf\xa3", "a.pdf": "%PDF-1.7 broken"} {
		if _, data, err := cleanAttachedFile(name, []byte(data)); err == nil || data != nil || strings.Contains(err.Error(), "设置") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestAttachmentsArePicturesWithoutMetadata(t *testing.T) {
	var asPNG, asJPEG bytes.Buffer
	picture := image.NewNRGBA(image.Rect(0, 0, 4, 4))
	_ = png.Encode(&asPNG, picture)
	_ = jpeg.Encode(&asJPEG, picture, nil)
	if _, extension, err := cleanAttachment(asPNG.Bytes()); err != nil || extension != "png" {
		t.Fatal(extension, err)
	}
	exif := append([]byte{0xff, 0xd8, 0xff, 0xe1, 0, 18}, []byte("Exif\x00\x00SECRETPLACE"[:16])...)
	data, extension, err := cleanAttachment(append(exif, asJPEG.Bytes()[2:]...))
	if err != nil || extension != "jpg" || bytes.Contains(data, []byte("SECRET")) {
		t.Fatal(extension, err, "metadata kept")
	}
	for _, bad := range [][]byte{nil, []byte("<svg/>"), []byte("GIF89a"), asPNG.Bytes()[:40]} {
		if _, _, err := cleanAttachment(bad); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
}
