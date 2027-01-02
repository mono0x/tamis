package apply

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/mono0x/tamis/internal/plan"
	"golang.org/x/sys/unix"
)

func TestRAMDisk(t *testing.T) {
	format := os.Getenv("TAMIS_TEST_FS")
	if format == "" {
		t.Skip("run mise run test-filesystems on macOS")
	}
	mount := os.Getenv("TAMIS_TEST_MOUNT")
	dir := t.TempDir()
	var fs unix.Statfs_t
	if err := unix.Statfs(dir, &fs); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"APFS": "apfs", "APFSX": "apfs", "ExFAT": "exfat"}[format]
	if want == "" || unix.ByteSliceToString(fs.Fstypename[:]) != want || unix.ByteSliceToString(fs.Mntonname[:]) != mount {
		t.Fatalf("expected %s on %q, got %s on %q", format, mount, unix.ByteSliceToString(fs.Fstypename[:]), unix.ByteSliceToString(fs.Mntonname[:]))
	}
	t.Run("case", func(t *testing.T) {
		source := filepath.Join(dir, "source")
		if err := os.WriteFile(source, []byte("synthetic"), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := os.Stat(filepath.Join(dir, "SOURCE"))
		fold := format != "APFSX"
		if (err == nil) != fold || err != nil && !os.IsNotExist(err) || caseInsensitive(dir) != fold {
			t.Fatalf("case lookup on %s: %v, caseInsensitive=%t", format, err, caseInsensitive(dir))
		}
		p := plan.Plan{Items: []plan.Item{{Source: source, Ops: []plan.Op{
			{Kind: plan.Copy, Dest: filepath.Join(dir, "IMG.jpg")},
			{Kind: plan.Copy, Dest: filepath.Join(dir, "img.jpg"), OnConflict: "rename"},
		}}}}
		name := "img.jpg"
		if fold {
			name = "img-2.jpg"
		}
		checkReservation := func() {
			t.Helper()
			v, err := Validate(p, Options{})
			if err != nil {
				t.Fatal(err)
			}
			ops := v.Plan.Items[0].Ops
			if got := ops[len(ops)-1].Dest; got != filepath.Join(dir, name) {
				t.Fatalf("reserved %s, want %s", got, name)
			}
		}
		checkReservation()
		if err := os.WriteFile(p.Items[0].Ops[0].Dest, []byte("existing"), 0o600); err != nil {
			t.Fatal(err)
		}
		p.Items[0].Ops = p.Items[0].Ops[1:]
		checkReservation()
	})
	t.Run("crossVolume", func(t *testing.T) {
		t.Setenv("GOTMPDIR", os.Getenv("TAMIS_TEST_HOST"))
		host := t.TempDir()
		var ramStat, hostStat syscall.Stat_t
		if err := syscall.Stat(dir, &ramStat); err != nil {
			t.Fatal(err)
		}
		if err := syscall.Stat(host, &hostStat); err != nil {
			t.Fatal(err)
		}
		if ramStat.Dev == hostStat.Dev {
			t.Fatal("host and RAM disk share a device")
		}
		for _, kind := range []plan.OpKind{plan.Copy, plan.Move} {
			t.Run(string(kind), func(t *testing.T) {
				source := filepath.Join(dir, string(kind))
				dest := filepath.Join(host, string(kind))
				if err := os.WriteFile(source, []byte("synthetic"), 0o600); err != nil {
					t.Fatal(err)
				}
				p := plan.Plan{Items: []plan.Item{{Source: source, Ops: []plan.Op{{Kind: kind, Dest: dest}}}}}
				result, err := Run(t.Context(), p, Options{})
				if err != nil || result.Completed != 1 {
					t.Fatalf("result=%+v err=%v", result, err)
				}
				assertContents(t, dest, "synthetic")
				if kind == plan.Copy {
					assertContents(t, source, "synthetic")
				} else if _, err := os.Lstat(source); !os.IsNotExist(err) {
					t.Fatalf("source after move: %v", err)
				}
			})
		}
		if format == "ExFAT" {
			testExFATPublication(t, dir, host)
		}
	})
	t.Run("conflicts", TestValidateConflictProperties)
	if format != "ExFAT" {
		t.Run("names", TestVolumeNameComparison)
		t.Run("terminal", TestRunTerminalProperties)
		t.Run("aliases", TestSourceAliases)
	}
}

func testExFATPublication(t *testing.T, dir, host string) {
	// macOS exFAT cannot atomically rename without replacing a destination.
	// A failed publication must leave even a move's original in place.
	for _, from := range []string{dir, host} {
		for _, kind := range []plan.OpKind{plan.Copy, plan.Move} {
			name := "publish-" + string(kind)
			if from == host {
				name += "-host"
			}
			t.Run(name, func(t *testing.T) {
				source := filepath.Join(from, name)
				dest := filepath.Join(dir, name+"-dest")
				if err := os.WriteFile(source, []byte("original"), 0o600); err != nil {
					t.Fatal(err)
				}
				if from == dir {
					if err := renameExclusive(source, dest); !errors.Is(err, unix.ENOTSUP) {
						t.Fatalf("exclusive rename: %v", err)
					}
				}
				op := plan.Op{Kind: kind, Dest: dest}
				p := plan.Plan{Items: []plan.Item{{Source: source, Ops: []plan.Op{op}}}}
				checkRefusal := func(err, want error) {
					t.Helper()
					var pathErr *os.PathError
					if !errors.Is(err, want) || errors.As(err, &pathErr) || strings.Contains(err.Error(), "preserve extended attributes") {
						t.Fatalf("exclusive rename: got %v, want %v", err, want)
					}
					assertContents(t, source, "original")
					if matches, err := filepath.Glob(filepath.Join(dir, ".tamis-*")); err != nil || len(matches) != 0 {
						t.Fatalf("temporary files: %v, %v", matches, err)
					}
				}
				result, err := Run(t.Context(), p, Options{})
				checkRefusal(err, unix.ENOTSUP)
				if result.Completed != 0 {
					t.Fatalf("result=%+v", result)
				}
				if _, err := os.Lstat(dest); !os.IsNotExist(err) {
					t.Fatalf("published destination: %v", err)
				}
				// Simulate a destination appearing after validation.
				if err := os.WriteFile(dest, []byte("existing"), 0o600); err != nil {
					t.Fatal(err)
				}
				_, err = execute(t.Context(), durability{}, source, op)
				checkRefusal(err, unix.EEXIST)
				assertContents(t, dest, "existing")
			})
		}
	}
}
