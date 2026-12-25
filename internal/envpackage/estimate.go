package envpackage

import (
	"errors"
	"io"

	"github.com/klauspost/compress/zstd"
)

// Estimate returns about how large the file at path becomes in a package. It
// compresses parts spread evenly over the file, which takes a moment for a
// disk of any size.
func Estimate(path string) (int64, error) {
	const samples = 32
	f, size, err := openRegular(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	encoder, err := zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedDefault), zstd.WithEncoderConcurrency(1))
	if err != nil {
		return 0, err
	}
	defer encoder.Close()
	sample := make([]byte, chunkBytes/2)
	step := max(int64(len(sample)), (size-int64(len(sample)))/(samples-1))
	var read, written int64
	var out []byte
	for offset := int64(0); offset < size; offset += step {
		n, err := f.ReadAt(sample, offset)
		if err != nil && !errors.Is(err, io.EOF) {
			return 0, err
		}
		if n == 0 {
			break
		}
		out = encoder.EncodeAll(sample[:n], out[:0])
		read, written = read+int64(n), written+int64(len(out))
	}
	if read == 0 {
		return 0, nil
	}
	return int64(float64(size) * float64(written) / float64(read)), nil
}
