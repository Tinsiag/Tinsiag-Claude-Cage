// Package envpackage reads and writes .cagepkg files: one Cage environment,
// its virtual disk and its settings, encrypted with a password the user chose.
//
// A file starts with a short plain header, shown before the password is
// entered. A tar stream follows, compressed with zstd and sealed in chunks
// with AES-256-GCM under a key Argon2id derives from the password. Every chunk
// authenticates the header, its own position and whether it is the last one,
// so a changed, reordered or shortened file is always detected.
package envpackage

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"
)

// Extension is the file name extension of a package.
const Extension = ".cagepkg"

// Format is the newest file format this version reads and the one it writes.
const Format = 1

const (
	magic            = "CAGEPKG\x01"
	maxHeaderBytes   = 64 << 10
	chunkBytes       = 1 << 20
	saltBytes        = 16
	noncePrefixBytes = 7
	keyBytes         = 32

	manifestName     = "manifest.json"
	maxManifestBytes = 8 << 20
	maxFiles         = 50000
)

var (
	ErrNotPackage  = errors.New("这不是 Cage 导出包，请选择 .cagepkg 文件")
	ErrNewerFormat = errors.New("这个导出包由更新版本的 Cage 创建，请先更新本机的 Cage")
	// ErrPassword is a first chunk that does not open. A wrong password and a
	// file damaged at its beginning cannot be told apart.
	ErrPassword = errors.New("导出包密码不正确，或文件已损坏")
	ErrDamaged  = errors.New("导出包已损坏或不完整，请重新复制文件，或在原电脑重新导出")
)

// KDF is how the key is derived from the password. Format 1 accepts exactly
// one set of parameters, so a file cannot ask for unbounded memory or time.
type KDF struct {
	Name      string `json:"name"`
	Time      uint32 `json:"time"`
	MemoryKiB uint32 `json:"memory_kib"`
	Threads   uint8  `json:"threads"`
	Salt      []byte `json:"salt"`
}

var formatKDF = KDF{Name: "argon2id", Time: 3, MemoryKiB: 64 * 1024, Threads: 2}

// Header describes a package without its password. It holds nothing private,
// and nothing in it may be trusted until Open has authenticated it.
type Header struct {
	Format      int    `json:"format"`
	ID          string `json:"id"`
	CreatedAt   int64  `json:"created_at"`
	CageVersion string `json:"cage_version"`
	GOOS        string `json:"goos"`
	Arch        string `json:"arch"`
	VMType      string `json:"vm_type"`
	DiskFormat  string `json:"disk_format"`
	// DiskBytes is the capacity the guest sees.
	DiskBytes int64 `json:"disk_bytes"`
	// TotalBytes is the length of all files, RequiredBytes the space they
	// take once unpacked: a sparse disk is longer than what it stores.
	TotalBytes    int64  `json:"total_bytes"`
	RequiredBytes int64  `json:"required_bytes"`
	KDF           KDF    `json:"kdf"`
	NoncePrefix   []byte `json:"nonce_prefix"`
}

// Progress reports how many bytes of the packaged files are done.
type Progress func(done, total int64)

func (h Header) validate() error {
	if h.Format > Format {
		return ErrNewerFormat
	}
	kdf := h.KDF
	kdf.Salt = nil
	if h.Format != Format || kdf.Name != formatKDF.Name || kdf.Time != formatKDF.Time || kdf.MemoryKiB != formatKDF.MemoryKiB || kdf.Threads != formatKDF.Threads ||
		len(h.KDF.Salt) != saltBytes || len(h.NoncePrefix) != noncePrefixBytes ||
		h.CreatedAt < 0 || h.DiskBytes < 0 || h.TotalBytes < 0 || h.RequiredBytes < 0 {
		return ErrDamaged
	}
	for _, text := range []string{h.ID, h.CageVersion, h.GOOS, h.Arch, h.VMType, h.DiskFormat} {
		if len(text) > 64 || strings.ContainsFunc(text, func(r rune) bool { return r <= ' ' || r > '~' }) {
			return ErrDamaged
		}
	}
	return nil
}

// Inspect reads the header and the size of the package at path.
func Inspect(path string) (Header, int64, error) {
	f, size, err := openRegular(path)
	if err != nil {
		return Header{}, 0, err
	}
	defer f.Close()
	h, _, err := readHeader(f)
	return h, size, err
}

func openRegular(path string) (*os.File, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, err
	}
	info, err := f.Stat()
	if err == nil && !info.Mode().IsRegular() {
		err = ErrNotPackage
	}
	if err != nil {
		f.Close()
		return nil, 0, err
	}
	return f, info.Size(), nil
}

// readHeader returns the header and the digest every chunk authenticates.
func readHeader(r io.Reader) (Header, []byte, error) {
	start := make([]byte, len(magic)+4)
	if _, err := io.ReadFull(r, start); err != nil {
		return Header{}, nil, shortFile(err, ErrNotPackage)
	}
	// The last byte of the magic is the version of this framing.
	if !bytes.Equal(start[:len(magic)-1], []byte(magic[:len(magic)-1])) {
		return Header{}, nil, ErrNotPackage
	}
	if start[len(magic)-1] != magic[len(magic)-1] {
		return Header{}, nil, ErrNewerFormat
	}
	size := binary.BigEndian.Uint32(start[len(magic):])
	if size == 0 || size > maxHeaderBytes {
		return Header{}, nil, ErrDamaged
	}
	data := make([]byte, size)
	if _, err := io.ReadFull(r, data); err != nil {
		return Header{}, nil, shortFile(err, ErrDamaged)
	}
	var h Header
	if json.Unmarshal(data, &h) != nil {
		return Header{}, nil, ErrDamaged
	}
	if err := h.validate(); err != nil {
		return Header{}, nil, err
	}
	return h, headerDigest(start, data), nil
}

func headerDigest(start, data []byte) []byte {
	digest := sha256.New()
	digest.Write(start)
	digest.Write(data)
	return digest.Sum(nil)
}

// shortFile names a file that ended too early; other errors come from the disk.
func shortFile(err, ended error) error {
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return ended
	}
	return err
}

func passwordAEAD(password string, kdf KDF) (cipher.AEAD, error) {
	key := argon2.IDKey([]byte(password), kdf.Salt, kdf.Time, kdf.MemoryKiB, kdf.Threads, keyBytes)
	defer clear(key)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// chunkNonce is unique per chunk of a file. The last byte separates the final
// chunk from one that others follow, so a cut file does not open.
func chunkNonce(prefix []byte, counter uint32, last bool) []byte {
	nonce := make([]byte, noncePrefixBytes+5)
	copy(nonce, prefix)
	binary.BigEndian.PutUint32(nonce[noncePrefixBytes:], counter)
	if last {
		nonce[len(nonce)-1] = 1
	}
	return nonce
}

type manifest struct {
	Version int            `json:"version"`
	Files   []manifestFile `json:"files"`
}

type manifestFile struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

// validate checks every name and size before any file is written.
func (m manifest) validate(total int64) error {
	if m.Version != 1 || len(m.Files) == 0 || len(m.Files) > maxFiles {
		return ErrDamaged
	}
	seen := map[string]bool{foldName(manifestName): true}
	var sum int64
	for _, file := range m.Files {
		if !ValidName(file.Name) || seen[foldName(file.Name)] || file.Size < 0 || file.Size > total-sum {
			return ErrDamaged
		}
		seen[foldName(file.Name)] = true
		sum += file.Size
	}
	if sum != total {
		return ErrDamaged
	}
	return nil
}

// foldName is equal for names that are one file on Windows and macOS.
func foldName(name string) string { return strings.ToLower(name) }

// ValidName reports whether name may be stored in a package: a relative path
// with forward slashes that means the same file on every supported system.
func ValidName(name string) bool {
	if name == "" || name == "." || len(name) > 240 || !utf8.ValidString(name) || path.Clean(name) != name || path.IsAbs(name) ||
		strings.ContainsAny(name, "\\:*?\"<>|") || strings.ContainsFunc(name, unicode.IsControl) || !filepath.IsLocal(filepath.FromSlash(name)) {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if part == ".." || strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") || reservedName(part) {
			return false
		}
	}
	return true
}

// reservedName reports a Windows device name, which another system would accept.
func reservedName(part string) bool {
	base, _, _ := strings.Cut(strings.ToUpper(part), ".")
	base = strings.TrimRight(base, " ")
	switch base {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
		return true
	}
	if number, ok := strings.CutPrefix(base, "COM"); ok || strings.HasPrefix(base, "LPT") {
		if !ok {
			number = strings.TrimPrefix(base, "LPT")
		}
		return len(number) == 1 && number[0] >= '0' && number[0] <= '9' || number == "¹" || number == "²" || number == "³"
	}
	return false
}
