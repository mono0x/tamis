package meta

import (
	"context"
	"errors"
	"io"
)

// contextReader keeps decoder reads and seeks within the file's deadline,
// without starting a decoder goroutine that could outlive the worker.
type contextReader struct {
	ctx    context.Context
	reader io.ReadSeeker
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := r.reader.Read(p)
	if err == nil {
		err = r.ctx.Err()
	}
	return n, err
}

func (r contextReader) Seek(offset int64, whence int) (int64, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	position, err := r.reader.Seek(offset, whence)
	if err == nil {
		err = r.ctx.Err()
	}
	return position, err
}

// bufferedReaderSize bounds read-ahead, so a header read next to a large
// payload such as mdat pulls in at most this many bytes of it.
const bufferedReaderSize = 4096

// bufferedReader serves a parser's small reads and seeks from one window of
// the source. go-mp4 decodes box fields a byte at a time, so without it every
// byte of a header costs a system call. Seeks only move the logical position;
// the underlying reader seeks when the next read misses the window, and reads
// of at least bufferedReaderSize bypass it.
type bufferedReader struct {
	reader   io.ReadSeeker
	buffer   []byte
	window   []byte // valid bytes of buffer, starting at file offset start
	start    int64
	position int64 // offset the caller sees
	offset   int64 // offset of the underlying reader
}

// newBufferedReader wraps a reader positioned at the start of the source, as
// the chain hands it to every provider.
func newBufferedReader(reader io.ReadSeeker) *bufferedReader {
	return &bufferedReader{reader: reader}
}

func (r *bufferedReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if i := r.position - r.start; i < 0 || i >= int64(len(r.window)) {
		if err := r.sync(); err != nil {
			return 0, err
		}
		if len(p) >= bufferedReaderSize {
			n, err := r.reader.Read(p)
			r.offset += int64(n)
			r.position = r.offset
			return n, err
		}
		if r.buffer == nil {
			r.buffer = make([]byte, bufferedReaderSize)
		}
		n, err := r.reader.Read(r.buffer)
		r.offset += int64(n)
		r.start, r.window = r.position, r.buffer[:n]
		if n == 0 {
			return 0, err
		}
	}
	n := copy(p, r.window[r.position-r.start:])
	r.position += int64(n)
	return n, nil
}

// sync moves the underlying reader to the logical position before it is read.
func (r *bufferedReader) sync() error {
	if r.offset == r.position {
		return nil
	}
	offset, err := r.reader.Seek(r.position, io.SeekStart)
	if err != nil {
		return err
	}
	r.offset = offset
	return nil
}

func (r *bufferedReader) Seek(offset int64, whence int) (int64, error) {
	switch whence {
	case io.SeekStart:
	case io.SeekCurrent:
		offset += r.position
	default:
		position, err := r.reader.Seek(offset, whence)
		if err != nil {
			return 0, err
		}
		r.offset, r.position = position, position
		return position, nil
	}
	if offset < 0 {
		return 0, errors.New("seek to a negative position")
	}
	r.position = offset
	return offset, nil
}
