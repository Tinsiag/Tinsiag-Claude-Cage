package envpackage

import (
	"archive/tar"
	"context"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"math"
	"os"
	"runtime"
	"time"

	"github.com/klauspost/compress/zstd"
)

// File is one file to package: the file at Path, or Data when Path is empty.
type File struct {
	Name string
	Path string
	Data []byte
}

// Summary identifies the content that was packaged, for Verify.
type Summary struct {
	Header Header
	Bytes  int64 // length of the package itself
	digest [sha256.Size]byte
}

var errSourceChanged = errors.New("导出期间源文件发生变化，请重试")

// Write creates the package at path, which must not exist yet. header tells
// what the environment is; the fields that describe the file itself are
// filled in here. A failed or cancelled write leaves nothing at path.
func Write(ctx context.Context, path, password string, header Header, files []File, progress Progress) (_ Summary, err error) {
	input, err := openSources(files)
	defer input.close()
	if err != nil {
		return Summary{}, err
	}
	header.Format, header.TotalBytes = Format, input.total
	if header.CreatedAt == 0 {
		header.CreatedAt = time.Now().Unix()
	}
	header.KDF = formatKDF
	header.KDF.Salt = make([]byte, saltBytes)
	header.NoncePrefix = make([]byte, noncePrefixBytes)
	id := make([]byte, 8)
	for _, random := range [][]byte{header.KDF.Salt, header.NoncePrefix, id} {
		if _, err := rand.Read(random); err != nil {
			return Summary{}, err
		}
	}
	header.ID = hex.EncodeToString(id)
	if err := header.validate(); err != nil {
		return Summary{}, fmt.Errorf("invalid package header: %w", err)
	}

	out, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return Summary{}, err
	}
	defer func() {
		if closeErr := out.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			_ = os.Remove(path)
		}
	}()
	data, err := json.Marshal(header)
	if err != nil {
		return Summary{}, err
	}
	start := binary.BigEndian.AppendUint32([]byte(magic), uint32(len(data)))
	if _, err = out.Write(append(append([]byte{}, start...), data...)); err != nil {
		return Summary{}, err
	}
	aead, err := passwordAEAD(password, header.KDF)
	if err != nil {
		return Summary{}, err
	}
	sealed := &sealer{out: out, aead: aead, aad: headerDigest(start, data), prefix: header.NoncePrefix, plain: make([]byte, 0, chunkBytes)}
	compressed, err := zstd.NewWriter(sealed, zstd.WithEncoderLevel(zstd.SpeedDefault), zstd.WithEncoderConcurrency(workers()))
	if err != nil {
		return Summary{}, err
	}
	digest := sha256.New()
	if err = input.archive(ctx, compressed, digest, progress); err != nil {
		// Stop the encoder's goroutines; what they still write is discarded.
		_ = compressed.Close()
		return Summary{}, err
	}
	if err = compressed.Close(); err != nil {
		return Summary{}, err
	}
	if err = sealed.close(); err != nil {
		return Summary{}, err
	}
	if err = out.Sync(); err != nil {
		return Summary{}, err
	}
	info, err := out.Stat()
	if err != nil {
		return Summary{}, err
	}
	return Summary{Header: header, Bytes: info.Size(), digest: [sha256.Size]byte(digest.Sum(nil))}, nil
}

// workers keeps most of a many-core computer free while a package is written
// or read: the user may go on working in the environment during an import.
func workers() int { return max(1, min(4, runtime.GOMAXPROCS(0)/2)) }

type source struct {
	file *os.File
	data []byte
	manifestFile
}

type sources struct {
	files []source
	total int64
}

// openSources opens every file first, so one that is missing or unreadable is
// reported before anything is written.
func openSources(files []File) (*sources, error) {
	s := &sources{}
	seen := map[string]bool{foldName(manifestName): true}
	if len(files) == 0 || len(files) > maxFiles {
		return s, errors.New("没有可导出的文件，或文件过多")
	}
	for _, file := range files {
		if !ValidName(file.Name) || seen[foldName(file.Name)] {
			return s, fmt.Errorf("无法导出名称无效或重复的文件：%s", file.Name)
		}
		seen[foldName(file.Name)] = true
		next := source{data: file.Data, manifestFile: manifestFile{Name: file.Name, Size: int64(len(file.Data))}}
		if file.Path != "" {
			f, err := os.Open(file.Path)
			if err != nil {
				return s, err
			}
			next.file, next.data = f, nil
			info, err := f.Stat()
			if err == nil && !info.Mode().IsRegular() {
				err = fmt.Errorf("无法导出特殊文件：%s", file.Name)
			}
			if err != nil {
				f.Close()
				return s, err
			}
			next.Size = info.Size()
		}
		if next.Size > math.MaxInt64-s.total {
			if next.file != nil {
				next.file.Close()
			}
			return s, errSourceChanged
		}
		s.files, s.total = append(s.files, next), s.total+next.Size
	}
	return s, nil
}

func (s *sources) close() {
	for _, file := range s.files {
		if file.file != nil {
			file.file.Close()
		}
	}
}

func (s *sources) archive(ctx context.Context, out io.Writer, digest hash.Hash, progress Progress) error {
	list := manifest{Version: 1}
	for _, file := range s.files {
		list.Files = append(list.Files, file.manifestFile)
	}
	index, err := json.Marshal(list)
	if err != nil {
		return err
	}
	if len(index) > maxManifestBytes {
		return errors.New("没有可导出的文件，或文件过多")
	}
	archive := tar.NewWriter(out)
	if err := archive.WriteHeader(tarHeader(manifestName, int64(len(index)))); err != nil {
		return err
	}
	if _, err := archive.Write(index); err != nil {
		return err
	}
	report := newReporter(s.total, progress)
	buffer := make([]byte, chunkBytes)
	for _, file := range s.files {
		if err := archive.WriteHeader(tarHeader(file.Name, file.Size)); err != nil {
			return err
		}
		digestFile(digest, file.manifestFile)
		if file.file == nil {
			if _, err := archive.Write(file.data); err != nil {
				return err
			}
			digest.Write(file.data)
			report.add(len(file.data))
			continue
		}
		for left := file.Size; left > 0; {
			if err := ctx.Err(); err != nil {
				return err
			}
			part := buffer[:min(left, int64(len(buffer)))]
			if _, err := io.ReadFull(file.file, part); err != nil {
				return shortFile(err, errSourceChanged)
			}
			if _, err := archive.Write(part); err != nil {
				return err
			}
			digest.Write(part)
			left -= int64(len(part))
			report.add(len(part))
		}
		if n, _ := file.file.Read(buffer[:1]); n != 0 {
			return errSourceChanged
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	report.finish()
	return archive.Close()
}

func tarHeader(name string, size int64) *tar.Header {
	return &tar.Header{Typeflag: tar.TypeReg, Name: name, Size: size, Mode: 0o600, Format: tar.FormatPAX}
}

func digestFile(digest hash.Hash, file manifestFile) {
	fmt.Fprintf(digest, "%s\x00%d\x00", file.Name, file.Size)
}

type reporter struct {
	done, total int64
	progress    Progress
	last        time.Time
}

func newReporter(total int64, progress Progress) *reporter {
	if progress != nil {
		progress(0, total)
	}
	return &reporter{total: total, progress: progress, last: time.Now()}
}

func (r *reporter) add(n int) {
	r.done += int64(n)
	if r.progress != nil && time.Since(r.last) > 250*time.Millisecond {
		r.progress(r.done, r.total)
		r.last = time.Now()
	}
}

func (r *reporter) finish() {
	if r.progress != nil {
		r.progress(r.done, r.total)
	}
}

// sealer writes its input as authenticated chunks. A full chunk is held back
// until more input arrives, because the final chunk is sealed differently.
type sealer struct {
	out     io.Writer
	aead    cipher.AEAD
	aad     []byte
	prefix  []byte
	counter uint32
	plain   []byte
	sealed  []byte
}

func (s *sealer) Write(p []byte) (int, error) {
	written := 0
	for len(p) > 0 {
		if len(s.plain) == chunkBytes {
			if err := s.flush(false); err != nil {
				return written, err
			}
		}
		n := min(len(p), chunkBytes-len(s.plain))
		s.plain = append(s.plain, p[:n]...)
		p, written = p[n:], written+n
	}
	return written, nil
}

func (s *sealer) flush(last bool) error {
	if !last && s.counter == math.MaxUint32 {
		return errors.New("导出包过大")
	}
	s.sealed = s.aead.Seal(s.sealed[:0], chunkNonce(s.prefix, s.counter, last), s.plain, s.aad)
	s.counter++
	s.plain = s.plain[:0]
	_, err := s.out.Write(s.sealed)
	return err
}

func (s *sealer) close() error { return s.flush(true) }
