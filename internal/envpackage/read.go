package envpackage

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"sync"

	"github.com/klauspost/compress/zstd"
)

// Reader reads the files of a package in the order they were packaged. Next
// moves to the next file; Read, Bytes and Extract then return its content.
// The package is only known to be complete once Next has returned io.EOF.
type Reader struct {
	Header Header

	ctx      context.Context
	file     *os.File
	chunks   *opener
	unpacked *zstd.Decoder
	archive  *tar.Reader
	files    []manifestFile
	next     int
	size     int64 // of the current file
	left     int64 // of it not yet read
	report   *reporter
}

// Open checks the password and reads the list of files.
func Open(ctx context.Context, path, password string, progress Progress) (_ *Reader, err error) {
	f, _, err := openRegular(path)
	if err != nil {
		return nil, err
	}
	r := &Reader{ctx: ctx, file: f}
	defer func() {
		if err != nil {
			r.Close()
		}
	}()
	header, aad, err := readHeader(f)
	if err != nil {
		return nil, err
	}
	r.Header = header
	aead, err := passwordAEAD(password, header.KDF)
	if err != nil {
		return nil, err
	}
	r.chunks = &opener{in: contextReader{ctx, f}, aead: aead, aad: aad, prefix: header.NoncePrefix, sealed: make([]byte, chunkBytes+aead.Overhead()+1)}
	// The first chunk decides whether the password is right. Read it here, so
	// that the decoder cannot replace the answer with an error of its own.
	if err := r.chunks.open(); err != nil {
		return nil, err
	}
	r.unpacked, err = zstd.NewReader(r.chunks, zstd.WithDecoderConcurrency(workers()), zstd.WithDecoderMaxWindow(64<<20))
	if err != nil {
		return nil, r.fail(err)
	}
	r.archive = tar.NewReader(r.unpacked)
	entry, err := r.entry()
	if err != nil {
		return nil, r.fail(err)
	}
	if entry.Name != manifestName || entry.Size > maxManifestBytes {
		return nil, ErrDamaged
	}
	index, err := io.ReadAll(io.LimitReader(r.archive, maxManifestBytes+1))
	if err != nil {
		return nil, r.fail(err)
	}
	var list manifest
	if json.Unmarshal(index, &list) != nil {
		return nil, ErrDamaged
	}
	if err := list.validate(header.TotalBytes); err != nil {
		return nil, err
	}
	r.files = list.Files
	r.report = newReporter(header.TotalBytes, progress)
	return r, nil
}

// Close stops reading. The files already extracted stay.
func (r *Reader) Close() error {
	if r.unpacked != nil {
		r.unpacked.Close()
	}
	return r.file.Close()
}

// Files lists the names and sizes of the packaged files.
func (r *Reader) Files() map[string]int64 {
	files := make(map[string]int64, len(r.files))
	for _, file := range r.files {
		files[file.Name] = file.Size
	}
	return files
}

// fail returns why reading stopped. Errors of the disk, a cancelled context
// and failed authentication come from below the decoder; anything else is
// content that does not decode.
func (r *Reader) fail(err error) error {
	if r.ctx.Err() != nil {
		return r.ctx.Err()
	}
	if cause := r.chunks.failure(); cause != nil {
		return cause
	}
	return ErrDamaged
}

// entry accepts plain files only: no links, directories or sparse maps.
func (r *Reader) entry() (*tar.Header, error) {
	entry, err := r.archive.Next()
	if err != nil {
		return nil, err
	}
	if entry.Typeflag != tar.TypeReg || entry.Size < 0 || entry.Linkname != "" {
		return nil, ErrDamaged
	}
	for key := range entry.PAXRecords {
		if strings.HasPrefix(key, "GNU.") {
			return nil, ErrDamaged
		}
	}
	return entry, nil
}

// Next moves to the next file. It returns io.EOF after the last one, once the
// end of the package has been authenticated too.
func (r *Reader) Next() (string, int64, error) {
	if r.left > 0 {
		if _, err := io.Copy(io.Discard, r); err != nil {
			return "", 0, err
		}
	}
	entry, err := r.entry()
	if r.next == len(r.files) {
		if !errors.Is(err, io.EOF) {
			if err == nil {
				return "", 0, ErrDamaged
			}
			return "", 0, r.fail(err)
		}
		if n, err := io.CopyN(io.Discard, r.unpacked, chunkBytes); n == chunkBytes || !errors.Is(err, io.EOF) {
			return "", 0, r.fail(err)
		}
		if !r.chunks.complete() {
			return "", 0, r.fail(ErrDamaged)
		}
		r.report.finish()
		return "", 0, io.EOF
	}
	if err != nil {
		return "", 0, r.fail(err)
	}
	want := r.files[r.next]
	if entry.Name != want.Name || entry.Size != want.Size {
		return "", 0, ErrDamaged
	}
	r.next++
	r.size, r.left = want.Size, want.Size
	return want.Name, want.Size, nil
}

// Read reads the current file.
func (r *Reader) Read(p []byte) (int, error) {
	if r.left == 0 {
		return 0, io.EOF
	}
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := r.archive.Read(p)
	r.left -= int64(n)
	r.report.add(n)
	if err == nil || errors.Is(err, io.EOF) && r.left == 0 {
		return n, nil
	}
	return n, r.fail(err)
}

// Bytes returns the current file, which must not be longer than limit.
func (r *Reader) Bytes(limit int64) ([]byte, error) {
	if r.left > limit {
		return nil, ErrDamaged
	}
	data := make([]byte, r.left)
	if _, err := io.ReadFull(r, data); err != nil {
		return nil, err
	}
	return data, nil
}

// sparseBytes is the unit in which zeros are left out of an extracted file.
const sparseBytes = 64 << 10

// Extract writes the current file to path, which must not exist yet, and
// flushes it to disk. Long runs of zeros become holes; sparse, when given,
// first marks a large file as one that may have them. A failed extraction
// leaves nothing at path.
func (r *Reader) Extract(path string, sparse func(*os.File) error) (err error) {
	out, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := out.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			_ = os.Remove(path)
		}
	}()
	if r.size >= chunkBytes && sparse != nil {
		if err = sparse(out); err != nil {
			return err
		}
	}
	size := r.left
	buffer, zero := make([]byte, chunkBytes), make([]byte, sparseBytes)
	for r.left > 0 {
		data := buffer[:min(r.left, chunkBytes)]
		if _, err = io.ReadFull(r, data); err != nil {
			return err
		}
		if err = writeSparse(out, data, zero); err != nil {
			return err
		}
	}
	if err = out.Truncate(size); err != nil {
		return err
	}
	return out.Sync()
}

func writeSparse(out *os.File, data, zero []byte) error {
	for len(data) > 0 {
		run, hole := 0, 0
		for run < len(data) {
			part := data[run:min(run+sparseBytes, len(data))]
			if bytes.Equal(part, zero[:len(part)]) {
				hole = len(part)
				break
			}
			run += len(part)
		}
		if run > 0 {
			if _, err := out.Write(data[:run]); err != nil {
				return err
			}
		}
		if hole > 0 {
			if _, err := out.Seek(int64(hole), io.SeekCurrent); err != nil {
				return err
			}
		}
		data = data[run+hole:]
	}
	return nil
}

// Verify reads the whole package back from disk and compares it with what
// Write read from the source files.
func Verify(ctx context.Context, path, password string, want Summary, progress Progress) error {
	r, err := Open(ctx, path, password, progress)
	if err != nil {
		return err
	}
	defer r.Close()
	digest := sha256.New()
	buffer := make([]byte, chunkBytes)
	for {
		name, size, err := r.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		digestFile(digest, manifestFile{Name: name, Size: size})
		if _, err := io.CopyBuffer(digest, struct{ io.Reader }{r}, buffer); err != nil {
			return err
		}
	}
	if [sha256.Size]byte(digest.Sum(nil)) != want.digest || r.Header.ID != want.Header.ID {
		return ErrDamaged
	}
	return nil
}

type contextReader struct {
	ctx context.Context
	in  io.Reader
}

func (c contextReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.in.Read(p)
}

// opener is the reverse of sealer. It returns only authenticated bytes. The
// decoder reads it from a goroutine of its own, hence the lock.
type opener struct {
	in     io.Reader
	aead   cipher.AEAD
	aad    []byte
	prefix []byte
	sealed []byte // one chunk, and one byte that tells whether more follow
	ahead  int    // bytes already in sealed
	buffer []byte

	mu      sync.Mutex
	counter uint32
	plain   []byte // opened, not yet returned
	last    bool
	err     error
}

func (o *opener) Read(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	for len(o.plain) == 0 {
		if o.err != nil {
			return 0, o.err
		}
		if o.last {
			return 0, io.EOF
		}
		o.err = o.openLocked()
	}
	n := copy(p, o.plain)
	o.plain = o.plain[n:]
	return n, nil
}

func (o *opener) open() error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.err = o.openLocked()
	return o.err
}

func (o *opener) openLocked() error {
	n, err := io.ReadFull(o.in, o.sealed[o.ahead:])
	size := o.ahead + n
	last := errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
	if err != nil && !last {
		return err
	}
	if !last {
		size--
	}
	wrong := ErrDamaged
	if o.counter == 0 {
		wrong = ErrPassword
	}
	if size < o.aead.Overhead() {
		return wrong
	}
	o.buffer, err = o.aead.Open(o.buffer[:0], chunkNonce(o.prefix, o.counter, last), o.sealed[:size], o.aad)
	if err != nil {
		return wrong
	}
	o.plain, o.last, o.ahead = o.buffer, last, 0
	if !last {
		o.sealed[0], o.ahead = o.sealed[size], 1
	}
	o.counter++
	return nil
}

func (o *opener) failure() error {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.err
}

func (o *opener) complete() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.last && len(o.plain) == 0 && o.err == nil
}
