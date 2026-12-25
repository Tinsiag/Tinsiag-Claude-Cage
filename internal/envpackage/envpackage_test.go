package envpackage

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/klauspost/compress/zstd"
)

const testPassword = "correct horse 电池"

func randomBytes(seed uint64, size int) []byte {
	data := make([]byte, size)
	source := rand.New(rand.NewPCG(seed, 1))
	for i := range data {
		data[i] = byte(source.Uint32())
	}
	return data
}

func testHeader() Header {
	return Header{CreatedAt: 1, CageVersion: "0.2.8", GOOS: "windows", Arch: "x86_64", VMType: "qemu", DiskFormat: "qcow2", DiskBytes: 24 << 30, RequiredBytes: 9}
}

// testPackage writes a package of several sealed chunks and returns its path
// and the content of its files.
func testPackage(t *testing.T) (string, Summary, map[string][]byte) {
	t.Helper()
	dir := t.TempDir()
	sparse := make([]byte, 5<<20+123)
	copy(sparse[1<<20+7:], "island")
	copy(sparse[4<<20:], randomBytes(3, 70<<10))
	content := map[string][]byte{
		"vm/disk":                      randomBytes(1, 3<<20+512),
		"vm/sparse":                    sparse,
		"vm/empty":                     {},
		"profile/config.json":          []byte(`{"proxy_url":"socks5://127.0.0.1:1"}`),
		"profile/companion/pets/猫 1/a": []byte("pet"),
	}
	var files []File
	for _, name := range []string{"vm/disk", "vm/sparse", "vm/empty", "profile/companion/pets/猫 1/a"} {
		path := filepath.Join(dir, strings.ReplaceAll(filepath.Base(name)+"-source", "/", "-"))
		if err := os.WriteFile(path, content[name], 0o600); err != nil {
			t.Fatal(err)
		}
		files = append(files, File{Name: name, Path: path})
	}
	files = append(files, File{Name: "profile/config.json", Data: content["profile/config.json"]})
	path := filepath.Join(dir, "test"+Extension)
	summary, err := Write(context.Background(), path, testPassword, testHeader(), files, nil)
	if err != nil {
		t.Fatal(err)
	}
	return path, summary, content
}

// readAll reads every file, and fails unless the end was authenticated.
func readAll(path, password string) (map[string][]byte, error) {
	r, err := Open(context.Background(), path, password, nil)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	files := map[string][]byte{}
	for {
		name, size, err := r.Next()
		if errors.Is(err, io.EOF) {
			return files, nil
		}
		if err != nil {
			return files, err
		}
		if files[name], err = r.Bytes(size); err != nil {
			return files, err
		}
	}
}

func TestRoundTrip(t *testing.T) {
	path, summary, content := testPackage(t)
	header, size, err := Inspect(path)
	if err != nil || size != summary.Bytes || header.ID != summary.Header.ID || header.Arch != "x86_64" || header.Format != Format || header.DiskBytes != 24<<30 {
		t.Fatalf("inspect: %+v %d %v", header, size, err)
	}
	var total int64
	for _, data := range content {
		total += int64(len(data))
	}
	if header.TotalBytes != total {
		t.Fatalf("total %d, want %d", header.TotalBytes, total)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte("proxy_url")) || bytes.Contains(raw, []byte("config.json")) {
		t.Fatal("private content is readable without the password")
	}
	var done, reported int64
	r, err := Open(context.Background(), path, testPassword, func(now, all int64) { done, reported = now, all })
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	out, marked := t.TempDir(), 0
	for range content {
		name, _, err := r.Next()
		if err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(out, "file")
		if err := r.Extract(target, func(*os.File) error { marked++; return nil }); err != nil {
			t.Fatal(name, err)
		}
		data, err := os.ReadFile(target)
		if err != nil || !bytes.Equal(data, content[name]) {
			t.Fatalf("%s differs after a round trip (%d bytes, %v)", name, len(data), err)
		}
		if err := os.Remove(target); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := r.Next(); !errors.Is(err, io.EOF) {
		t.Fatal(err)
	}
	if marked != 2 || done != total || reported != total {
		t.Fatalf("sparse %d, progress %d of %d", marked, done, reported)
	}
	if err := Verify(context.Background(), path, testPassword, summary, nil); err != nil {
		t.Fatal(err)
	}
	other := summary
	other.digest[0]++
	if err := Verify(context.Background(), path, testPassword, other, nil); !errors.Is(err, ErrDamaged) {
		t.Fatal("a package of other content was verified", err)
	}
}

func TestWrongPassword(t *testing.T) {
	path, summary, _ := testPackage(t)
	for _, password := range []string{"", "Correct horse 电池", testPassword + " "} {
		if _, err := readAll(path, password); !errors.Is(err, ErrPassword) {
			t.Fatalf("%q: %v", password, err)
		}
	}
	if err := Verify(context.Background(), path, "wrong password", summary, nil); !errors.Is(err, ErrPassword) {
		t.Fatal(err)
	}
}

// bounds returns the size of the header and the offset of each sealed chunk.
func bounds(raw []byte) (int, []int) {
	header := len(magic) + 4 + int(binary.BigEndian.Uint32(raw[len(magic):]))
	var chunks []int
	for at := header; at < len(raw); at += chunkBytes + 16 {
		chunks = append(chunks, at)
	}
	return header, chunks
}

func TestEveryChangeIsDetected(t *testing.T) {
	path, _, _ := testPackage(t)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	_, chunks := bounds(raw)
	if len(chunks) < 4 {
		t.Fatal("the test needs several chunks", len(chunks))
	}
	arch := bytes.Index(raw, []byte(`"x86_64"`))
	const sealed = chunkBytes + 16
	replace := func(at int, data ...byte) []byte {
		changed := bytes.Clone(raw)
		copy(changed[at:], data)
		return changed
	}
	for _, test := range []struct {
		name string
		data []byte
		want error
	}{
		{"header value", replace(arch+1, 'y'), ErrPassword},
		{"first chunk", replace(chunks[0]+5, raw[chunks[0]+5]^1), ErrPassword},
		{"second chunk", replace(chunks[1]+99, raw[chunks[1]+99]^0x80), ErrDamaged},
		{"last tag", replace(len(raw)-1, raw[len(raw)-1]^1), ErrDamaged},
		{"swapped chunks", append(append(append(bytes.Clone(raw[:chunks[1]]), raw[chunks[2]:chunks[2]+sealed]...), raw[chunks[1]:chunks[1]+sealed]...), raw[chunks[3]:]...), ErrDamaged},
		{"missing chunk", append(bytes.Clone(raw[:chunks[1]]), raw[chunks[2]:]...), ErrDamaged},
		{"cut between chunks", raw[:chunks[2]], ErrDamaged},
		{"cut before the last chunk", raw[:chunks[len(chunks)-1]], ErrDamaged},
		{"cut within a chunk", raw[:chunks[2]+1000], ErrDamaged},
		{"cut last byte", raw[:len(raw)-1], ErrDamaged},
		{"cut within the tag", raw[:chunks[2]+3], ErrDamaged},
		{"only the header", raw[:chunks[0]], ErrPassword},
		{"cut header", raw[:40], ErrDamaged},
		{"appended byte", append(bytes.Clone(raw), 0), ErrDamaged},
		{"appended chunk", append(bytes.Clone(raw), raw[chunks[1]:chunks[2]]...), ErrDamaged},
		{"empty", nil, ErrNotPackage},
		{"another file", []byte("PK\x03\x04 something else entirely"), ErrNotPackage},
		{"newer framing", replace(len(magic)-1, 2), ErrNewerFormat},
	} {
		t.Run(test.name, func(t *testing.T) {
			changed := filepath.Join(t.TempDir(), "changed"+Extension)
			if err := os.WriteFile(changed, test.data, 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := readAll(changed, testPassword); !errors.Is(err, test.want) {
				t.Fatalf("got %v, want %v", err, test.want)
			}
		})
	}
}

// forge seals a tar stream the way Write does, whatever it contains.
func forge(t *testing.T, edit func(*Header), build func(*tar.Writer)) string {
	t.Helper()
	header := testHeader()
	header.Format, header.ID, header.KDF = Format, "forged", formatKDF
	header.KDF.Salt, header.NoncePrefix = randomBytes(8, saltBytes), randomBytes(9, noncePrefixBytes)
	if edit != nil {
		edit(&header)
	}
	data, err := json.Marshal(header)
	if err != nil {
		t.Fatal(err)
	}
	start := binary.BigEndian.AppendUint32([]byte(magic), uint32(len(data)))
	var out bytes.Buffer
	out.Write(start)
	out.Write(data)
	aead, err := passwordAEAD(testPassword, formatKDFWith(header.KDF.Salt))
	if err != nil {
		t.Fatal(err)
	}
	sealed := &sealer{out: &out, aead: aead, aad: headerDigest(start, data), prefix: header.NoncePrefix}
	compressed, err := zstd.NewWriter(sealed)
	if err != nil {
		t.Fatal(err)
	}
	archive := tar.NewWriter(compressed)
	build(archive)
	for _, step := range []func() error{archive.Close, compressed.Close, sealed.close} {
		if err := step(); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(t.TempDir(), "forged"+Extension)
	if err := os.WriteFile(path, out.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func formatKDFWith(salt []byte) KDF {
	kdf := formatKDF
	kdf.Salt = salt
	return kdf
}

func addEntry(t *testing.T, archive *tar.Writer, entry *tar.Header, data string) {
	t.Helper()
	if entry.Typeflag == 0 {
		entry.Typeflag = tar.TypeReg
	}
	entry.Size, entry.Mode = int64(len(data)), 0o600
	if err := archive.WriteHeader(entry); err != nil {
		t.Fatal(err)
	}
	if _, err := archive.Write([]byte(data)); err != nil {
		t.Fatal(err)
	}
}

func addManifest(t *testing.T, archive *tar.Writer, files ...manifestFile) {
	t.Helper()
	data, err := json.Marshal(manifest{Version: 1, Files: files})
	if err != nil {
		t.Fatal(err)
	}
	addEntry(t, archive, &tar.Header{Name: manifestName}, string(data))
}

// A package someone else made is read as untrusted input even when its
// password is known.
func TestForgedPackagesAreRefused(t *testing.T) {
	total := func(size int64) func(*Header) { return func(h *Header) { h.TotalBytes = size } }
	accepted := forge(t, total(3), func(archive *tar.Writer) {
		addManifest(t, archive, manifestFile{"a", 3})
		addEntry(t, archive, &tar.Header{Name: "a"}, "abc")
	})
	if files, err := readAll(accepted, testPassword); err != nil || string(files["a"]) != "abc" {
		t.Fatal("the forged baseline must be readable", files, err)
	}
	for _, name := range []string{"../a", "/a", "a/../b", "a//b", "./a", `a\b`, "C:a", "C:/a", "a:stream", "a.", "a ", "a/. ", "NUL", "aux.txt", "com1/x", "LPT9", "a\x00b", "a\nb", "", ".", "a*", strings.Repeat("a", 241), "manifest.json", "MANIFEST.json"} {
		path := forge(t, total(3), func(archive *tar.Writer) { addManifest(t, archive, manifestFile{name, 3}) })
		if _, err := readAll(path, testPassword); !errors.Is(err, ErrDamaged) {
			t.Errorf("name %q: %v", name, err)
		}
	}
	for name, path := range map[string]string{
		"names that differ in case": forge(t, total(6), func(archive *tar.Writer) {
			addManifest(t, archive, manifestFile{"a", 3}, manifestFile{"A", 3})
		}),
		"file not in the list": forge(t, total(3), func(archive *tar.Writer) {
			addManifest(t, archive, manifestFile{"a", 3})
			addEntry(t, archive, &tar.Header{Name: "a"}, "abc")
			addEntry(t, archive, &tar.Header{Name: "b"}, "abc")
		}),
		"another name than listed": forge(t, total(3), func(archive *tar.Writer) {
			addManifest(t, archive, manifestFile{"a", 3})
			addEntry(t, archive, &tar.Header{Name: "../a"}, "abc")
		}),
		"another size than listed": forge(t, total(3), func(archive *tar.Writer) {
			addManifest(t, archive, manifestFile{"a", 3})
			addEntry(t, archive, &tar.Header{Name: "a"}, "abcd")
		}),
		"listed file missing": forge(t, total(6), func(archive *tar.Writer) {
			addManifest(t, archive, manifestFile{"a", 3}, manifestFile{"b", 3})
			addEntry(t, archive, &tar.Header{Name: "a"}, "abc")
		}),
		"more than the header says": forge(t, total(2), func(archive *tar.Writer) {
			addManifest(t, archive, manifestFile{"a", 3})
			addEntry(t, archive, &tar.Header{Name: "a"}, "abc")
		}),
		"negative size": forge(t, total(3), func(archive *tar.Writer) {
			addManifest(t, archive, manifestFile{"a", -1}, manifestFile{"b", 4})
		}),
		"link": forge(t, total(0), func(archive *tar.Writer) {
			addManifest(t, archive, manifestFile{"a", 0})
			addEntry(t, archive, &tar.Header{Name: "a", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"}, "")
		}),
		"hard link": forge(t, total(0), func(archive *tar.Writer) {
			addManifest(t, archive, manifestFile{"a", 0})
			addEntry(t, archive, &tar.Header{Name: "a", Typeflag: tar.TypeLink, Linkname: "b"}, "")
		}),
		"no manifest": forge(t, total(3), func(archive *tar.Writer) {
			addEntry(t, archive, &tar.Header{Name: "a"}, "abc")
		}),
		"nothing": forge(t, nil, func(*tar.Writer) {}),
		"content after the archive": forge(t, total(3), func(archive *tar.Writer) {
			addManifest(t, archive, manifestFile{"a", 3})
			addEntry(t, archive, &tar.Header{Name: "a"}, "abc")
			if err := archive.Close(); err != nil {
				t.Fatal(err)
			}
		}),
	} {
		files, err := readAll(path, testPassword)
		if name == "content after the archive" {
			// Closing twice writes nothing more: the control case of the loop.
			if err != nil || len(files) != 1 {
				t.Errorf("%s: %v", name, err)
			}
			continue
		}
		if !errors.Is(err, ErrDamaged) {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, edit := range map[string]func(*Header){
		"memory": func(h *Header) { h.KDF.MemoryKiB = 1 << 30 },
		"time":   func(h *Header) { h.KDF.Time = 1 << 30 },
		"salt":   func(h *Header) { h.KDF.Salt = nil },
		"prefix": func(h *Header) { h.NoncePrefix = []byte("short") },
		"text":   func(h *Header) { h.CageVersion = "0.2.8\nnext line" },
		"size":   func(h *Header) { h.TotalBytes = -1 },
	} {
		if _, _, err := Inspect(forge(t, edit, func(*tar.Writer) {})); !errors.Is(err, ErrDamaged) {
			t.Errorf("header %s: %v", name, err)
		}
	}
	if _, _, err := Inspect(forge(t, func(h *Header) { h.Format = Format + 1 }, func(*tar.Writer) {})); !errors.Is(err, ErrNewerFormat) {
		t.Error("newer format:", err)
	}
}

func TestFailedWriteLeavesNothing(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "source")
	if err := os.WriteFile(source, randomBytes(5, 3<<20), 0o600); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir, "out"+Extension)
	files := []File{{Name: "vm/disk", Path: source}}
	gone := func(what string) {
		t.Helper()
		if _, err := os.Lstat(target); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s left a file behind: %v", what, err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	if _, err := Write(ctx, target, testPassword, testHeader(), files, func(int64, int64) { cancel() }); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	gone("a cancelled export")
	grow := func(int64, int64) {
		f, err := os.OpenFile(source, os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if _, err := f.WriteString("more"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Write(context.Background(), target, testPassword, testHeader(), files, grow); !errors.Is(err, errSourceChanged) {
		t.Fatal(err)
	}
	gone("a source that grew")
	shrink := func(done, _ int64) {
		if done == 0 {
			if err := os.Truncate(source, 10); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := Write(context.Background(), target, testPassword, testHeader(), files, shrink); !errors.Is(err, errSourceChanged) {
		t.Fatal(err)
	}
	gone("a source that shrank")
	if _, err := Write(context.Background(), target, testPassword, testHeader(), append(files, File{Name: "b", Path: filepath.Join(dir, "missing")}), nil); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	gone("a missing source")
	for _, names := range [][]string{{"../a"}, {"a", "A"}, {"manifest.json"}} {
		var bad []File
		for _, name := range names {
			bad = append(bad, File{Name: name})
		}
		if _, err := Write(context.Background(), target, testPassword, testHeader(), bad, nil); err == nil {
			t.Fatal("packaged", names)
		}
	}
	gone("an invalid name")
	if err := os.WriteFile(target, []byte("the user's file"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Write(context.Background(), target, testPassword, testHeader(), files, nil); !errors.Is(err, os.ErrExist) {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(target); string(data) != "the user's file" {
		t.Fatal("an existing file was changed")
	}
}

// A full disk is reported as such and not as a wrong password or damage.
func TestWriteErrorIsReported(t *testing.T) {
	full := errors.New("disk full")
	aead, err := passwordAEAD(testPassword, formatKDFWith(randomBytes(1, saltBytes)))
	if err != nil {
		t.Fatal(err)
	}
	sealed := &sealer{out: failingWriter{full}, aead: aead, prefix: randomBytes(2, noncePrefixBytes)}
	compressed, err := zstd.NewWriter(sealed)
	if err != nil {
		t.Fatal(err)
	}
	_, err = compressed.Write(randomBytes(4, 4<<20))
	if err = errors.Join(err, compressed.Close(), sealed.close()); !errors.Is(err, full) {
		t.Fatal(err)
	}
}

type failingWriter struct{ err error }

func (w failingWriter) Write([]byte) (int, error) { return 0, w.err }

func TestCancelledExtractLeavesNothing(t *testing.T) {
	path, _, _ := testPackage(t)
	ctx, cancel := context.WithCancel(context.Background())
	r, err := Open(ctx, path, testPassword, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if _, _, err := r.Next(); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "disk")
	if err := r.Extract(target, func(*os.File) error { cancel(); return nil }); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := os.Lstat(target); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a cancelled import left a partial disk", err)
	}
	if _, _, err := r.Next(); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestEstimate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "disk")
	// One half cannot be compressed, the other is empty.
	data := append(randomBytes(9, 20<<20), make([]byte, 20<<20)...)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := Estimate(path)
	if err != nil || got < 18<<20 || got > 22<<20 {
		t.Fatalf("estimated %d MiB: %v", got>>20, err)
	}
	for _, size := range []int{0, 1, 1000} {
		if err := os.WriteFile(path, data[:size], 0o600); err != nil {
			t.Fatal(err)
		}
		if got, err := Estimate(path); err != nil || got < int64(size) || got > int64(size)+100 {
			t.Fatalf("%d bytes estimated as %d: %v", size, got, err)
		}
	}
	if _, err := Estimate(filepath.Join(t.TempDir(), "missing")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
}
