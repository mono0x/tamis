package apply

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mono0x/tamis/internal/plan"
)

func TestRejectUnsupportedOperationsBeforeMutation(t *testing.T) {
	for _, kind := range []plan.OpKind{"clone", "hardlink", "symlink", "unknown"} {
		for _, force := range []bool{false, true} {
			dir := t.TempDir()
			source, dest := filepath.Join(dir, "source"), filepath.Join(dir, "dest")
			if err := os.WriteFile(source, []byte("synthetic"), 0o600); err != nil {
				t.Fatal(err)
			}
			p := plan.Plan{Items: []plan.Item{{Source: source, Ops: []plan.Op{
				{Kind: plan.Copy, Dest: dest}, {Kind: kind, Dest: dest + "-unsupported"},
			}}}}
			result, err := Run(context.Background(), p, Options{Force: force})
			if err == nil || !strings.Contains(err.Error(), "unsupported operation") || result.Completed != 0 {
				t.Fatalf("kind=%s force=%v: result=%+v error=%v", kind, force, result, err)
			}
			assertContents(t, source, "synthetic")
			assertNoCopyTemps(t, dir, 1)
		}
	}
}

func TestRejectDestinationUsedAsDirectory(t *testing.T) {
	for _, reverse := range []bool{false, true} {
		for _, force := range []bool{false, true} {
			dir := t.TempDir()
			a, b := filepath.Join(dir, "a"), filepath.Join(dir, "b")
			for _, path := range []string{a, b} {
				if err := os.WriteFile(path, []byte("synthetic"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			dest := filepath.Join(dir, "output")
			p := plan.Plan{Items: []plan.Item{
				{Source: a, Ops: []plan.Op{{Kind: plan.Move, Dest: dest}}},
				{Source: b, Ops: []plan.Op{{Kind: plan.Move, Dest: filepath.Join(dest, "nested", "child")}}},
			}}
			if reverse {
				p.Items[0], p.Items[1] = p.Items[1], p.Items[0]
			}
			result, err := Run(context.Background(), p, Options{Force: force})
			if err == nil || result.Completed != 0 {
				t.Fatalf("reverse=%v force=%v: result=%+v err=%v", reverse, force, result, err)
			}
			assertContents(t, a, "synthetic")
			assertContents(t, b, "synthetic")
			if _, err := os.Stat(dest); !os.IsNotExist(err) {
				t.Fatalf("invalid plan created destination: %v", err)
			}
		}
	}
}

// Destination directories are answered once and cached, so a writable one must
// not vouch for an unwritable one in the same plan.
func TestRejectUnwritableDestinationPerDirectory(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root bypasses the write permission check")
	}
	dir := t.TempDir()
	open, locked := filepath.Join(dir, "open"), filepath.Join(dir, "locked")
	for _, path := range []string{open, locked} {
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	source := filepath.Join(dir, "source")
	if err := os.WriteFile(source, []byte("synthetic"), 0o600); err != nil {
		t.Fatal(err)
	}
	existing := filepath.Join(locked, "existing")
	if err := os.WriteFile(existing, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(locked, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })
	p := plan.Plan{Items: []plan.Item{{Source: source, Ops: []plan.Op{
		{Kind: plan.Copy, Dest: filepath.Join(open, "a")},
		{Kind: plan.Copy, Dest: filepath.Join(locked, "b")},
	}}}}
	if _, err := Validate(p, Options{}); err == nil || !strings.Contains(err.Error(), "not writable") {
		t.Fatalf("unwritable destination accepted: %v", err)
	}
	skip := plan.Plan{Items: []plan.Item{{Source: source, Ops: []plan.Op{{Kind: plan.Copy, Dest: existing, OnConflict: "skip"}}}}}
	if skipped, err := Validate(skip, Options{}); err != nil || len(skipped.Warnings) != 1 {
		t.Fatalf("skipped copy required a writable destination: %+v %v", skipped, err)
	}
	v, err := Validate(p, Options{Force: true})
	if err != nil || len(v.Warnings) != 1 || !strings.Contains(v.Warnings[0], "not writable") {
		t.Fatalf("force did not downgrade exactly one directory: %v, %v", v.Warnings, err)
	}
}

func TestValidateDoesNotMutateInput(t *testing.T) {
	dir := t.TempDir()
	source, dest := filepath.Join(dir, "source"), filepath.Join(dir, "dest")
	for _, path := range []string{source, dest} {
		if err := os.WriteFile(path, []byte("synthetic"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	p := plan.Plan{Items: []plan.Item{{Source: source, Ops: []plan.Op{{Kind: plan.Copy, Dest: dest, OnConflict: "rename"}}}}}
	v, err := Validate(p, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if p.Items[0].Ops[0].Dest != dest || p.Items[0].SourceInfo != nil || v.Plan.Items[0].Ops[0].Dest == dest {
		t.Fatal("validation did not keep the input plan independent")
	}
	result, err := v.Run(context.Background(), Options{})
	if err != nil || result.Completed != 1 {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	assertContents(t, v.Plan.Items[0].Ops[0].Dest, "synthetic")
}

func TestRenameWithGapsAndReservations(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "source")
	for _, path := range []string{source, filepath.Join(dir, "x-2.jpg"), filepath.Join(dir, "x-5.jpg")} {
		if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	var ops []plan.Op
	for _, name := range []string{"x.jpg", "x.jpg", "x-4.jpg", "x.jpg", "x.jpg"} {
		ops = append(ops, plan.Op{Kind: plan.Copy, Dest: filepath.Join(dir, name), OnConflict: "rename"})
	}
	v, err := Validate(plan.Plan{Items: []plan.Item{{Source: source, Ops: ops}}}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{"x.jpg", "x-3.jpg", "x-4.jpg", "x-6.jpg", "x-7.jpg"} {
		if got := filepath.Base(v.Plan.Items[0].Ops[i].Dest); got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	}
}

func TestSkipReservedMoveBeforeCopy(t *testing.T) {
	dir := t.TempDir()
	a, b, dest := filepath.Join(dir, "a"), filepath.Join(dir, "b"), filepath.Join(dir, "out")
	for _, path := range []string{a, b} {
		if err := os.WriteFile(path, []byte(filepath.Base(path)), 0600); err != nil {
			t.Fatal(err)
		}
	}
	p := plan.Plan{Items: []plan.Item{
		{Source: a, Ops: []plan.Op{{Kind: plan.Move, Dest: dest}}},
		{Source: b, Ops: []plan.Op{{Kind: plan.Copy, Dest: dest, OnConflict: "skip"}, {Kind: plan.Trash}}},
	}}
	result, err := Run(t.Context(), p, Options{TrashDir: filepath.Join(dir, "trash")})
	if err != nil || result.Completed != 1 || len(result.Skipped) != 2 {
		t.Fatalf("%+v %v", result, err)
	}
	assertContents(t, dest, "a")
	assertContents(t, b, "b")
}

func TestVolumeNameComparison(t *testing.T) {
	for _, pair := range [][2]string{{"IMG.jpg", "img.jpg"}, {"σ.jpg", "ς.jpg"}, {"ß.jpg", "ss.jpg"}, {"s.jpg", "ſ.jpg"}, {"é.jpg", "e\u0301.jpg"}} {
		dir := t.TempDir()
		source := filepath.Join(dir, "source")
		if err := os.WriteFile(source, []byte("synthetic"), 0600); err != nil {
			t.Fatal(err)
		}
		first, second := filepath.Join(dir, pair[0]), filepath.Join(dir, pair[1])
		if err := os.WriteFile(first, nil, 0600); err != nil {
			t.Fatal(err)
		}
		_, lookup := os.Stat(second)
		if err := os.Remove(first); err != nil {
			t.Fatal(err)
		}
		p := plan.Plan{Items: []plan.Item{{Source: source, Ops: []plan.Op{
			{Kind: plan.Copy, Dest: first}, {Kind: plan.Copy, Dest: second, OnConflict: "rename"},
		}}}}
		v, err := Validate(p, Options{})
		if err != nil {
			t.Fatal(err)
		}
		if renamed := v.Plan.Items[0].Ops[1].Dest != second; renamed != (lookup == nil) {
			t.Fatalf("%v renamed=%v lookup=%v", pair, renamed, lookup)
		}
		if _, err := v.Run(t.Context(), Options{}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSourceAliases(t *testing.T) {
	dir := t.TempDir()
	real, alias, other := filepath.Join(dir, "real"), filepath.Join(dir, "alias"), filepath.Join(dir, "other")
	for _, parent := range []string{real, other} {
		if err := os.Mkdir(parent, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(real, alias); err != nil {
		t.Fatal(err)
	}
	source, existing := filepath.Join(real, "file"), filepath.Join(dir, "existing")
	for _, path := range []string{source, existing, filepath.Join(other, "file")} {
		if err := os.WriteFile(path, []byte(filepath.Base(path)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(real, "link")
	if err := os.Link(source, link); err != nil {
		t.Fatal(err)
	}
	check := func(second string, reject bool) {
		t.Helper()
		input := plan.Plan{Items: []plan.Item{
			{Source: source, Ops: []plan.Op{{Kind: plan.Copy, Dest: existing, OnConflict: "skip"}}},
			{Source: second, Ops: []plan.Op{{Kind: plan.Trash}}},
		}}
		for _, force := range []bool{false, true} {
			_, err := Validate(input, Options{Force: force, TrashDir: filepath.Join(dir, "trash")})
			if reject {
				if err == nil || !strings.Contains(err.Error(), source) || !strings.Contains(err.Error(), second) {
					t.Fatalf("expected alias error for %q, got %v", second, err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
		}
	}
	check(filepath.Join(alias, "file"), true)
	check(real+"/./file", true)
	upper := filepath.Join(real, "FILE")
	if _, err := os.Stat(upper); err == nil {
		check(upper, true)
	}
	check(source, false)
	check(link, false)
	check(filepath.Join(other, "file"), false)
	assertContents(t, source, "file")
	assertContents(t, existing, "existing")
}

func TestMissingSourceParentsAreNotAliases(t *testing.T) {
	dir := t.TempDir()
	input := plan.Plan{Items: []plan.Item{
		{Source: filepath.Join(dir, "missing-one", "file")},
		{Source: filepath.Join(dir, "missing-two", "file")},
	}}
	if _, err := Validate(input, Options{}); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected missing source, got %v", err)
	}
}
