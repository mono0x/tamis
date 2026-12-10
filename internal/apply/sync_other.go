//go:build !darwin

package apply

import "os"

// syncOrdered is fsync: Linux has no cheaper call that still orders the write.
func syncOrdered(f *os.File) error { return f.Sync() }
