package apply

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/mono0x/tamis/internal/plan"
	"pgregory.net/rapid"
)

func TestRunTerminalProperties(t *testing.T) {
	rapid.Check(t, func(r *rapid.T) {
		dir := t.TempDir()
		opts := Options{TrashDir: filepath.Join(dir, "trash")}
		var input plan.Plan
		want := map[string]string{}
		completed, skipped := 0, 0
		count := rapid.IntRange(1, 3).Draw(r, "sources")
		failAt := rapid.IntRange(-count, count-1).Draw(r, "failure source")
		var terminals []int
		blocked := map[string]bool{}
		for i := range count {
			name := fmt.Sprintf("source-%d", i)
			source := filepath.Join(dir, name)
			writeSynthetic(r, want, source, name)
			add := func(ops ...plan.Op) {
				input.Items = append(input.Items, plan.Item{Source: source, Ops: ops})
			}
			copies := rapid.IntRange(0, 3).Draw(r, "copies")
			for j := range copies {
				dest := filepath.Join(dir, fmt.Sprintf("copy-%d-%d", i, j))
				add(plan.Op{Kind: plan.Copy, Dest: dest, OnConflict: "skip"})
				if rapid.Bool().Draw(r, "existing copy") {
					writeSynthetic(r, want, dest, "existing")
					blocked[source] = true
					if failAt < 0 || i <= failAt {
						skipped++
					}
				} else if failAt < 0 || i <= failAt {
					want[dest] = name
					completed++
				}
			}
			if i == failAt {
				archive, alias := filepath.Join(dir, "archive"), filepath.Join(dir, "alias")
				if err := os.Mkdir(archive, 0o700); err != nil {
					r.Fatal(err)
				}
				if err := os.Symlink(archive, alias); err != nil {
					r.Fatal(err)
				}
				dest := filepath.Join(archive, "duplicate")
				add(plan.Op{Kind: plan.Copy, Dest: dest}, plan.Op{Kind: plan.Copy, Dest: filepath.Join(alias, "duplicate")})
				want[dest] = name
				completed++
			}
			kind := rapid.SampledFrom([]plan.OpKind{plan.Move, plan.Trash}).Draw(r, "terminal")
			terminals = append(terminals, len(input.Items))
			terminal := plan.Op{Kind: kind}
			if kind == plan.Move {
				terminal.Dest = filepath.Join(dir, "final-"+name)
				if rapid.Bool().Draw(r, "existing move destination") {
					terminal.OnConflict = "skip"
					writeSynthetic(r, want, terminal.Dest, "existing move")
				}
			}
			add(terminal)
		}
		v, err := Validate(input, opts)
		if err != nil {
			r.Fatal(err)
		}
		for _, index := range terminals {
			item := input.Items[index]
			op := item.Ops[0]
			if op.Kind == plan.Trash {
				op.Dest = v.Plan.Items[index].Ops[0].Dest
				if filepath.Dir(op.Dest) != opts.TrashDir {
					r.Fatalf("unsafe trash path %q", op.Dest)
				}
			}
			if failAt >= 0 {
				continue
			}
			if blocked[item.Source] || want[op.Dest] != "" {
				skipped++
				continue
			}
			want[op.Dest] = want[item.Source]
			delete(want, item.Source)
			completed++
		}
		result, err := v.Run(r.Context(), opts)
		if failAt >= 0 && !errors.Is(err, os.ErrExist) || failAt < 0 && err != nil {
			r.Fatalf("failure source %d: unexpected error %v", failAt, err)
		}
		checkFiles(r, dir, want)
		if result.Completed != completed || len(result.Skipped) != skipped {
			r.Fatalf("result %+v, want %d completed, %d skipped", result, completed, skipped)
		}
	})
}
