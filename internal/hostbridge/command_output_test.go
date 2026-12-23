package hostbridge

import (
	"fmt"
	"strings"
	"testing"
)

func TestCommandOutputAfterRepeatedWraps(t *testing.T) {
	buf := &jobBuffer{summary: cappedBuffer{limit: 16}, ringMax: 23}
	all := ""
	for _, piece := range []string{"first", "0123456789", "abcdef", "6789", "hello", "world", "abcd", "x", strings.Repeat("XYZ", 10), "last"} {
		_, _ = buf.Write([]byte(piece))
		all += piece
		want := all
		if len(all) > 16 {
			want = all[:4] + "\n[... output truncated ...]\n" + all[len(all)-12:]
		}
		if got, dropped, next := buf.snapshot(); got != want || dropped != (len(all) > 16) || next != len(all) {
			t.Fatalf("summary %q, truncated %v, offset %d for %q", got, dropped, next, all)
		}
		for at := 0; at <= len(all); at++ {
			start := max(at, len(all)-23)
			end := min(start+7, len(all))
			got, next, skipped, truncated := buf.readFrom(at, 7)
			if got != all[start:end] || next != end || skipped != start-at || truncated != (start != at || end < len(all)) {
				t.Fatalf("read %q at %d: %q next=%d skipped=%d truncated=%v", all, at, got, next, skipped, truncated)
			}
		}
	}
}

func BenchmarkBackgroundCommandOutput(b *testing.B) {
	for _, size := range []int{128, 4096, 32768} {
		b.Run(fmt.Sprint(size), func(b *testing.B) {
			buf := newJobBuffer()
			chunk := make([]byte, size)
			_, _ = buf.Write(make([]byte, jobRingBufferLimit))
			b.SetBytes(int64(size))
			b.ReportAllocs()
			for b.Loop() {
				_, _ = buf.Write(chunk)
			}
		})
	}
}
