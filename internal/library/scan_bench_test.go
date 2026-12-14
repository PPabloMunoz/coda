package library

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

// BenchmarkScanRoots walks 4 roots of 2,000 files each (8,000 total).
func BenchmarkScanRoots(b *testing.B) {
	roots := make([]string, 4)
	for r := range roots {
		root := filepath.Join(b.TempDir(), fmt.Sprintf("root%d", r))
		for d := 0; d < 20; d++ {
			dir := filepath.Join(root, fmt.Sprintf("artist%02d", d))
			if err := os.MkdirAll(dir, 0o755); err != nil {
				b.Fatal(err)
			}
			for i := 0; i < 100; i++ {
				p := filepath.Join(dir, fmt.Sprintf("track%03d.mp3", i))
				if err := os.WriteFile(p, []byte{0, 1, 2, 3}, 0o644); err != nil {
					b.Fatal(err)
				}
			}
		}
		roots[r] = root
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		var n atomic.Int64
		_, err := Scan(context.Background(), roots, func(f File) error { n.Add(1); return nil })
		if err != nil {
			b.Fatal(err)
		}
		if got := n.Load(); got != 8000 {
			b.Fatalf("n=%d, want 8000", got)
		}
	}
}
