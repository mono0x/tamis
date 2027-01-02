package apply

import (
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mono0x/tamis/internal/plan"
	"pgregory.net/rapid"
)

func writeSynthetic(t *rapid.T, files map[string]string, path, content string) {
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	files[path] = content
}

func checkFiles(t *rapid.T, dir string, want map[string]string) {
	got := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if strings.HasPrefix(entry.Name(), ".tamis-") {
			return fmt.Errorf("temporary entry left at %s", path)
		}
		if entry.IsDir() || entry.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		// macOS stores extended attributes in AppleDouble files on exFAT.
		if name, ok := strings.CutPrefix(entry.Name(), "._"); ok {
			if _, expected := want[filepath.Join(filepath.Dir(path), name)]; expected {
				return nil
			}
		}
		if _, expected := want[path]; !expected {
			return fmt.Errorf("unexpected file %s", path)
		}
		data, err := os.ReadFile(path)
		got[path] = string(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if !maps.Equal(got, want) {
		t.Fatalf("files = %v, want %v", got, want)
	}
}

func TestValidateConflictProperties(t *testing.T) {
	rapid.Check(t, func(r *rapid.T) {
		dir := t.TempDir()
		sources := []string{filepath.Join(dir, "one"), filepath.Join(dir, "two")}
		files := map[string]string{}
		for _, source := range sources {
			writeSynthetic(r, files, source, filepath.Base(source))
		}
		ext := rapid.SampledFrom([]string{"", ".jpg"}).Draw(r, "extension")
		for _, name := range []string{"a", "a-2", "a-3", "a-5"} {
			if rapid.Bool().Draw(r, "exists") {
				writeSynthetic(r, files, filepath.Join(dir, name+ext), name)
			}
		}
		occupied := maps.Clone(files)
		var ops []plan.Op
		var want []string
		skips := 0
		conflict := ""
		count := rapid.IntRange(2, 12).Draw(r, "count")
		for range count {
			stem := rapid.SampledFrom([]string{"a", "a", "a-2", "a-3"}).Draw(r, "stem")
			policy := rapid.SampledFrom([]string{"rename", "rename", "rename", "skip", "skip", "fail", ""}).Draw(r, "policy")
			dest := filepath.Join(dir, stem+ext)
			ops = append(ops, plan.Op{Kind: plan.Copy, Dest: dest, OnConflict: policy})
			if occupied[dest] != "" {
				switch policy {
				case "fail", "":
					conflict = dest
				case "skip":
					skips++
				case "rename":
					for n := 2; occupied[dest] != ""; n++ {
						dest = filepath.Join(dir, fmt.Sprintf("%s-%d%s", stem, n, ext))
					}
				}
			}
			if conflict != "" {
				break
			}
			occupied[dest] = "reserved"
			want = append(want, dest)
		}
		var input plan.Plan
		for i, op := range ops {
			input.Items = append(input.Items, plan.Item{Source: sources[i%len(sources)], Ops: []plan.Op{op}})
		}
		v, err := Validate(input, Options{})
		checkFiles(r, dir, files)
		for i, item := range input.Items {
			if !slices.Equal(item.Ops, ops[i:i+1]) {
				r.Fatal("Validate modified input operations")
			}
		}
		if conflict != "" {
			if err == nil || err.Error() != "destination exists: "+conflict {
				r.Fatalf("expected conflict at %s, got %v", conflict, err)
			}
			return
		}
		if err != nil {
			r.Fatal(err)
		}
		resolved := v.Plan.Items
		if len(v.Warnings) != skips || len(resolved) != len(want) {
			r.Fatalf("got %d warnings and %d items, want %d and %d", len(v.Warnings), len(resolved), skips, len(want))
		}
		for i, path := range want {
			if resolved[i].Ops[0].Dest != path {
				r.Fatalf("op %d: got %q, want %q", i, resolved[i].Ops[0].Dest, path)
			}
		}
	})
}
