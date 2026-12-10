package apply

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// durability remembers, per device, a directory written with ordered syncs
// since the device was last flushed. Ordered syncs keep each file ahead of its
// directory entry, but only flush makes them survive a power loss, and it
// drains a whole device's cache, so Run flushes once per device at the points
// where a source is about to be moved or removed, and at the end.
type durability map[uint64]string

func (d durability) syncDir(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	if err := syncOrdered(dir); err != nil {
		return fmt.Errorf("sync directory %s: %w", path, err)
	}
	info, err := dir.Stat()
	if err != nil {
		return err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return dir.Sync()
	}
	d[uint64(stat.Dev)] = path
	return nil
}

func (d durability) flush() error {
	for device, path := range d {
		dir, err := os.Open(path)
		if err != nil {
			return err
		}
		err = dir.Sync()
		_ = dir.Close()
		if err != nil {
			return fmt.Errorf("flush %s: %w", path, err)
		}
		delete(d, device)
	}
	return nil
}

func (d durability) makeDirs(path string, mode os.FileMode) error {
	parent, _, err := existingParent(path)
	if err != nil {
		return err
	}
	if parent == path {
		// Already a directory, so there is nothing to create or persist.
		return nil
	}
	if err := os.MkdirAll(path, mode); err != nil {
		return err
	}
	// Persist newly created ancestors before a cross-volume move can remove
	// its source; syncing only the final directory would leave these unprotected.
	for path != parent {
		path = filepath.Dir(path)
		if err := d.syncDir(path); err != nil {
			return err
		}
	}
	return nil
}
