//go:build darwin

package apply

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// syncOrdered writes f out and orders it before anything written to the same
// device afterwards, without waiting for the drive's cache to drain as
// F_FULLFSYNC (File.Sync) does. A filesystem without barriers gets the full
// flush instead.
func syncOrdered(f *os.File) error {
	_, err := unix.FcntlInt(f.Fd(), unix.F_BARRIERFSYNC, 0)
	if errors.Is(err, unix.ENOTSUP) || errors.Is(err, unix.EINVAL) || errors.Is(err, unix.ENOTTY) {
		return f.Sync()
	}
	return err
}
