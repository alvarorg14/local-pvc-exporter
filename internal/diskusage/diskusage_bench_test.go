package diskusage

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func BenchmarkMeasure(b *testing.B) {
	for _, entries := range []int{1_000, 10_000, 100_000} {
		b.Run(fmt.Sprint(entries), func(b *testing.B) {
			root := b.TempDir()
			var inodes int64 = 1 // Root directory.
			for offset := 0; offset < entries; offset += 100 {
				dir := filepath.Join(root, fmt.Sprint(offset))
				if err := os.Mkdir(dir, 0o700); err != nil {
					b.Fatal(err)
				}
				inodes++
				base := filepath.Join(dir, "base")
				if err := os.WriteFile(base, []byte("payload"), 0o600); err != nil {
					b.Fatal(err)
				}
				inodes++
				for i := 1; i < 100; i++ {
					path := filepath.Join(dir, fmt.Sprint(i))
					var err error
					switch i % 10 {
					case 0:
						err = os.Link(base, path)
					case 1:
						err = os.Symlink("base", path)
					case 2:
						err = os.WriteFile(path, nil, 0o600)
						if err == nil {
							err = os.Truncate(path, 16<<20)
						}
						inodes++
					default:
						err = os.WriteFile(path, nil, 0o600)
						inodes++
					}
					if err != nil {
						b.Fatal(err)
					}
				}
			}
			walker := New(time.Minute, root)
			ctx := b.Context()
			for b.Loop() {
				result := walker.Measure(ctx, root)
				if result.DirectoryErr != nil || result.FilesystemErr != nil || result.Directory.InodesUsed != inodes {
					b.Fatalf("measurement %+v, want %d unique measured inodes", result, inodes)
				}
			}
			b.ReportMetric(float64(inodes), "inodes/op")
		})
	}
	b.Run("canceled", func(b *testing.B) {
		root := b.TempDir()
		walker := New(time.Minute, root)
		ctx, cancel := context.WithCancel(b.Context())
		cancel()
		for b.Loop() {
			if result := walker.Measure(ctx, root); !errors.Is(result.DirectoryErr, context.Canceled) {
				b.Fatalf("measurement error = %v, want cancellation", result.DirectoryErr)
			}
		}
	})
}
