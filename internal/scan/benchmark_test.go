package scan

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/mono0x/tamis/internal/meta"
)

// benchmarkTree writes n copies of the committed synthetic samples across
// nested directories, alongside an excluded thumbnail directory per folder.
func benchmarkTree(b *testing.B, n int) string {
	root := b.TempDir()
	formats := []string{"jpg", "png", "mp4"}
	samples := map[string][]byte{}
	for _, format := range formats {
		data, err := os.ReadFile(filepath.Join("..", "..", "testdata", "samples", "meaningless."+format))
		if err != nil {
			b.Fatal(err)
		}
		samples[format] = data
	}
	for i := range n {
		dir := filepath.Join(root, fmt.Sprintf("Synthetic %02d", i%20), fmt.Sprintf("%02d", i%7))
		format := formats[i%len(formats)]
		for _, path := range []string{filepath.Join(dir, fmt.Sprintf("meaningless-%05d.%s", i, format)), filepath.Join(dir, "@eaDir", fmt.Sprintf("thumb-%05d.jpg", i))} {
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				b.Fatal(err)
			}
			if err := os.WriteFile(path, samples[format], 0o600); err != nil {
				b.Fatal(err)
			}
		}
	}
	return root
}

func benchmarkSource(root string) Source {
	return Source{Path: root, Recursive: true, Include: []string{"**/*.jpg", "**/*.png", "**/*.mp4"}, Exclude: []string{"**/@eaDir/**", "**/.DS_Store"}}
}

func BenchmarkWalk(b *testing.B) {
	source := benchmarkSource(benchmarkTree(b, 5000))
	b.ReportAllocs()
	for b.Loop() {
		candidates, err := Walk(source)
		if err != nil || len(candidates) != 5000 {
			b.Fatalf("walk found %d candidates: %v", len(candidates), err)
		}
	}
}

func BenchmarkExtract(b *testing.B) {
	candidates, err := Walk(benchmarkSource(benchmarkTree(b, 1000)))
	if err != nil {
		b.Fatal(err)
	}
	chain := meta.NewChain(time.UTC, time.UTC)
	chain.RequiredFields = func(string) meta.Fields { return meta.Fields{meta.FieldCaptured: true} }
	b.ReportAllocs()
	for b.Loop() {
		records, err := Extract(context.Background(), candidates, chain, runtime.NumCPU(), 10*time.Second)
		if err != nil || len(records) != len(candidates) {
			b.Fatalf("extracted %d of %d: %v", len(records), len(candidates), err)
		}
	}
}
