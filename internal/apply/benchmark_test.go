package apply

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/mono0x/tamis/internal/plan"
)

// BenchmarkRun archives photo-sized synthetic files the two common ways: copy
// only, and copy followed by trash into a holding directory. Sources sit on the
// same volume as the destinations, so the cost is the per-file syncs rather
// than the bytes written.
func BenchmarkRun(b *testing.B) {
	const files, size = 50, 30 << 20
	for _, trash := range []bool{false, true} {
		b.Run(fmt.Sprint("trash=", trash), func(b *testing.B) {
			dir := b.TempDir()
			original := filepath.Join(dir, "original")
			if err := os.WriteFile(original, make([]byte, size), 0o600); err != nil {
				b.Fatal(err)
			}
			b.SetBytes(files * size)
			round := 0
			for b.Loop() {
				b.StopTimer()
				round++
				root := filepath.Join(dir, fmt.Sprint(round))
				p := plan.Plan{}
				for i := range files {
					source := filepath.Join(root, "inbox", fmt.Sprintf("meaningless-%02d", i))
					if err := os.MkdirAll(filepath.Dir(source), 0o700); err != nil {
						b.Fatal(err)
					}
					if err := copyFileWith(b.Context(), original, source, cloneFile, func(string) error { return nil }); err != nil {
						b.Fatal(err)
					}
					ops := []plan.Op{{Kind: plan.Copy, Dest: filepath.Join(root, "archive", filepath.Base(source)), OnConflict: "fail"}}
					if trash {
						ops = append(ops, plan.Op{Kind: plan.Trash, OnConflict: "fail"})
					}
					p.Items = append(p.Items, plan.Item{Source: source, Ops: ops})
				}
				opts := Options{TrashDir: filepath.Join(root, "trash")}
				v, err := Validate(p, opts)
				if err != nil {
					b.Fatal(err)
				}
				b.StartTimer()
				if _, err := v.Run(context.Background(), opts); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkValidateRename(b *testing.B) {
	dir := b.TempDir()
	source := filepath.Join(dir, "source")
	if err := os.WriteFile(source, nil, 0o600); err != nil {
		b.Fatal(err)
	}
	dest := filepath.Join(dir, "same.jpg")
	ops := make([]plan.Op, 1000)
	for i := range ops {
		ops[i] = plan.Op{Kind: plan.Copy, Dest: dest, OnConflict: "rename"}
	}
	input := plan.Plan{Items: []plan.Item{{Source: source, Ops: ops}}}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := Validate(input, Options{}); err != nil {
			b.Fatal(err)
		}
	}
}
