package apply

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"syscall"
	"testing"

	"github.com/mono0x/tamis/internal/plan"
)

func TestCopyReportsDirectorySyncFailureAndKeepsSource(t *testing.T) {
	for _, mode := range []string{"native", "fallback"} {
		t.Run(mode, func(t *testing.T) {
			clone := cloneFile
			if mode == "fallback" {
				clone = func(*os.File, string) error { return syscall.ENOTSUP }
			}
			dir := t.TempDir()
			source, dest := filepath.Join(dir, "source"), filepath.Join(dir, "dest")
			if err := os.WriteFile(source, []byte("synthetic"), 0o600); err != nil {
				t.Fatal(err)
			}
			err := copyFileWith(t.Context(), source, dest, clone, func(parent string) error {
				if parent != dir {
					t.Fatalf("wrong sync target: %s", parent)
				}
				assertContents(t, dest, "synthetic")
				return syscall.EIO
			})
			if !errors.Is(err, syscall.EIO) {
				t.Fatalf("sync failure was hidden from cross-volume move: %v", err)
			}
			assertContents(t, source, "synthetic")
			assertContents(t, dest, "synthetic")
			entries, err := os.ReadDir(dir)
			if err != nil || len(entries) != 2 {
				t.Fatalf("temporary file leaked: %v %v", entries, err)
			}
		})
	}
}

func TestRunCopiesEverythingBeforeMovingAnySource(t *testing.T) {
	dir := t.TempDir()
	first, second := filepath.Join(dir, "first"), filepath.Join(dir, "second")
	for _, path := range []string{first, second} {
		if err := os.WriteFile(path, []byte("synthetic"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	archive := filepath.Join(dir, "archive")
	p := plan.Plan{Items: []plan.Item{
		{Source: first, Ops: []plan.Op{{Kind: plan.Copy, Dest: filepath.Join(archive, "first"), OnConflict: "fail"}, {Kind: plan.Trash, OnConflict: "fail"}}},
		{Source: second, Ops: []plan.Op{{Kind: plan.Copy, Dest: filepath.Join(archive, "second"), OnConflict: "fail"}, {Kind: plan.Trash, OnConflict: "fail"}}},
	}}
	v, err := Validate(p, Options{})
	if err != nil {
		t.Fatal(err)
	}
	var trashed []string
	result, err := v.run(context.Background(), Options{}, func(path string) error {
		// The second copy must exist before the first source leaves.
		assertContents(t, filepath.Join(archive, "first"), "synthetic")
		assertContents(t, filepath.Join(archive, "second"), "synthetic")
		trashed = append(trashed, path)
		return os.Remove(path)
	})
	if err != nil || result.Completed != 4 || !reflect.DeepEqual(trashed, []string{first, second}) {
		t.Fatalf("result=%+v err=%v trashed=%v", result, err, trashed)
	}
}

func TestMovedSourceRemovedOnlyWhenUnchanged(t *testing.T) {
	for _, changed := range []bool{false, true} {
		t.Run(fmt.Sprint("changed=", changed), func(t *testing.T) {
			dir := t.TempDir()
			source := filepath.Join(dir, "source")
			if err := os.WriteFile(source, []byte("synthetic"), 0o600); err != nil {
				t.Fatal(err)
			}
			info, err := os.Lstat(source)
			if err != nil {
				t.Fatal(err)
			}
			if changed {
				if err := os.WriteFile(source, []byte("changed synthetic"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			r := &runner{durability: durability{}, moved: []movedSource{{source, info}}}
			err = r.removeMovedSources()
			if _, statErr := os.Lstat(source); changed != (err != nil) || changed != (statErr == nil) {
				t.Fatalf("changed=%v removal err=%v source stat=%v", changed, err, statErr)
			}
		})
	}
}

func TestDurabilityFlushesEachDeviceOnce(t *testing.T) {
	dir := t.TempDir()
	d := durability{}
	for _, name := range []string{"a", "b"} {
		path := filepath.Join(dir, name)
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := d.syncDir(path); err != nil {
			t.Fatal(err)
		}
	}
	if len(d) != 1 {
		t.Fatalf("directories on one device recorded as %d devices", len(d))
	}
	if err := d.flush(); err != nil || len(d) != 0 {
		t.Fatalf("flush left %v: %v", d, err)
	}
}
