// Package apply validates and executes planned filesystem operations.
package apply

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/mono0x/tamis/internal/plan"
	"github.com/mono0x/trash"
)

type Options struct {
	Force    bool
	TrashDir string
}
type Result struct {
	Completed int         `json:"completed"`
	Skipped   []SkippedOp `json:"skipped,omitempty"`
}
type SkippedOp struct {
	Source string      `json:"source"`
	Kind   plan.OpKind `json:"kind"`
	Dest   string      `json:"dest"`
	Reason string      `json:"reason"`
}

func Run(ctx context.Context, input plan.Plan, opts Options) (Result, error) {
	validated, err := Validate(input, opts)
	if err != nil {
		return Result{}, err
	}
	return validated.Run(ctx, opts)
}

// Run rechecks the complete plan without changing the displayed destinations. New rename conflicts must stop execution.
func (v Validation) Run(ctx context.Context, opts Options) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	return v.run(ctx, opts, trash.Move)
}

func (v Validation) run(ctx context.Context, opts Options, trash func(string) error) (Result, error) {
	validated, err := validate(ctx, v.Plan, opts, verify)
	if err != nil {
		return Result{}, err
	}
	r := &runner{ctx: ctx, conflicts: validated.conflicts, trash: trash, durability: durability{}, copySkipped: map[string]bool{}, updated: map[string]os.FileInfo{}}
	// Every copy runs and is flushed before any source is moved or trashed:
	// one flush per device rather than one per file, and a failure part way
	// stops before the first source leaves its place.
	err = r.phase(validated.Plan.Items, false)
	if err == nil {
		err = r.durability.flush()
	}
	if err == nil {
		err = r.phase(validated.Plan.Items, true)
	}
	// A cross-volume move has already copied its source; remove the source
	// even after a later failure, so the move is not left half done.
	err = errors.Join(err, r.removeMovedSources())
	if err == nil {
		err = r.durability.flush()
	}
	return r.result, err
}

type runner struct {
	conflicts   map[*plan.Op]bool
	ctx         context.Context
	trash       func(string) error
	durability  durability
	result      Result
	copySkipped map[string]bool
	updated     map[string]os.FileInfo
	// moved lists the sources of cross-volume moves whose copies await a flush.
	moved []movedSource
}

type movedSource struct {
	path string
	info os.FileInfo
}

// phase runs either the shell and copy operations or the move and trash
// operations of every item, in plan order.
func (r *runner) phase(items []plan.Item, terminal bool) error {
	for _, item := range items {
		for i := range item.Ops {
			op := item.Ops[i]
			if (op.Kind == plan.Move || op.Kind == plan.Trash) != terminal {
				continue
			}
			if err := r.ctx.Err(); err != nil {
				return err
			}
			expected := item.SourceInfo
			if info := r.updated[item.Source]; info != nil {
				expected = info
			}
			sourceInfo, err := checkSource(item.Source, expected)
			if err != nil {
				return err
			}
			if op.Kind == plan.Shell {
				if err := runShell(r.ctx, item.Source, *op.Command); err != nil {
					return fmt.Errorf("apply stopped after %d operations: %w", r.result.Completed, err)
				}
				info, err := checkSource(item.Source, nil)
				if err != nil {
					return err
				}
				r.updated[item.Source] = info
				r.result.Completed++
				continue
			}
			if op.Kind != plan.Copy && r.copySkipped[item.Source] {
				r.result.Skipped = append(r.result.Skipped, SkippedOp{item.Source, op.Kind, op.Dest, "earlier copy was skipped; source retained"})
				continue
			}
			if op.OnConflict == "skip" && op.Dest != "" {
				if _, err := os.Lstat(op.Dest); err == nil || r.conflicts[&item.Ops[i]] {
					if op.Kind == plan.Copy {
						r.copySkipped[item.Source] = true
					}
					r.result.Skipped = append(r.result.Skipped, SkippedOp{item.Source, op.Kind, op.Dest, "destination exists or is reserved"})
					continue
				} else if !os.IsNotExist(err) {
					return err
				}
			}
			if op.Kind == plan.Trash && op.Dest == "" {
				err = r.trash(item.Source)
			} else {
				var copied bool
				copied, err = execute(r.ctx, r.durability, item.Source, op)
				if copied {
					r.moved = append(r.moved, movedSource{item.Source, sourceInfo})
				}
			}
			if err != nil {
				return fmt.Errorf("apply stopped after %d operations: %w", r.result.Completed, err)
			}
			r.result.Completed++
		}
	}
	return nil
}

// removeMovedSources removes the sources of cross-volume moves once their
// copies are durable, and none of them if the flush fails. A source changed
// since it was copied stays, since its copy no longer matches it.
func (r *runner) removeMovedSources() error {
	if len(r.moved) == 0 {
		return nil
	}
	if err := r.durability.flush(); err != nil {
		return err
	}
	for len(r.moved) > 0 {
		source := r.moved[0]
		if _, err := checkSource(source.path, source.info); err != nil {
			return err
		}
		if err := os.Remove(source.path); err != nil {
			return err
		}
		if err := r.durability.syncDir(filepath.Dir(source.path)); err != nil {
			return err
		}
		r.moved = r.moved[1:]
	}
	return nil
}

// execute performs a copy, move, or trash into a directory. A move across
// volumes copies the source and reports copied; the caller removes the source
// once the copy is durable.
func execute(ctx context.Context, d durability, source string, op plan.Op) (copied bool, err error) {
	// The trash directory is private to the user; ordinary destinations are not.
	mode := os.FileMode(0o755)
	if op.Kind == plan.Trash {
		mode = 0o700
	}
	if err := d.makeDirs(filepath.Dir(op.Dest), mode); err != nil {
		return false, err
	}
	switch op.Kind {
	case plan.Copy:
		return false, copyFileWith(ctx, source, op.Dest, cloneFile, d.syncDir)
	case plan.Move, plan.Trash:
		return moveFile(ctx, d, source, op.Dest)
	default:
		return false, fmt.Errorf("unsupported operation %q", op.Kind)
	}
}
func moveFile(ctx context.Context, d durability, source, dest string) (copied bool, err error) {
	if err := renameExclusive(source, dest); err == nil {
		if err := d.syncDir(filepath.Dir(dest)); err != nil {
			return false, err
		}
		if filepath.Dir(source) != filepath.Dir(dest) {
			return false, d.syncDir(filepath.Dir(source))
		}
		return false, nil
	} else if !errors.Is(err, syscall.EXDEV) {
		return false, err
	}
	if err := copyFileWith(ctx, source, dest, cloneFile, d.syncDir); err != nil {
		return false, err
	}
	return true, nil
}

func copyFileWith(ctx context.Context, source, dest string, clone func(*os.File, string) error, syncParent func(string) error) error {
	src, err := os.Open(source)
	if err != nil {
		return err
	}
	defer func() { _ = src.Close() }()
	info, err := src.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("source is not a regular file: %s", source)
	}
	// clonefile requires a nonexistent destination. Keep it private until synced.
	tmpDir, err := os.MkdirTemp(filepath.Dir(dest), ".tamis-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()
	tmpName := filepath.Join(tmpDir, "file")
	var tmp *os.File
	cloneErr := clone(src, tmpName)
	if cloneErr == nil {
		tmp, err = os.Open(tmpName)
	} else {
		if !errors.Is(cloneErr, syscall.ENOTSUP) && !errors.Is(cloneErr, syscall.EXDEV) {
			return cloneErr
		}
		tmp, err = os.OpenFile(tmpName, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	}
	if err != nil {
		return err
	}
	defer func() { _ = tmp.Close() }()
	if cloneErr != nil {
		for {
			if err := ctx.Err(); err != nil {
				return err
			}
			const chunk = 8 << 20
			n, err := io.Copy(tmp, io.LimitReader(src, chunk))
			if err != nil {
				return err
			}
			if n < chunk {
				break
			}
		}
	}
	// A clone may inherit a read-only mode; preserve attributes before restoring it.
	if err := tmp.Chmod(0o600); err != nil {
		return err
	}
	if err := copyXattrs(source, tmpName); err != nil {
		return fmt.Errorf("preserve extended attributes: %w", err)
	}
	if err := os.Chtimes(tmpName, info.ModTime(), info.ModTime()); err != nil {
		return err
	}
	if err := tmp.Chmod(info.Mode()); err != nil {
		return err
	}
	if err := syncOrdered(tmp); err != nil {
		return err
	}
	copied, err := tmp.Stat()
	if err != nil {
		return err
	}
	if copied.Size() != info.Size() {
		return fmt.Errorf("incomplete copy of %s: got %d bytes, expected %d", source, copied.Size(), info.Size())
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := checkSource(source, info); err != nil {
		return err
	}
	if err := renameExclusive(tmpName, dest); err != nil {
		return err
	}
	return syncParent(filepath.Dir(dest))
}
func trashPath(root, source string) (string, error) {
	if root == "" {
		return "", nil
	}
	root, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	return filepath.Join(root, fmt.Sprintf("tamis-%d-%s", time.Now().UnixNano(), filepath.Base(source))), nil
}
