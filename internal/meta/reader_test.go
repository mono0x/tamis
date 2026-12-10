package meta

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"
)

type cancellingReader struct {
	*bytes.Reader
	cancel context.CancelFunc
}

func (r cancellingReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	r.cancel()
	return n, err
}

func TestDecoderReaderStopsOnCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	underlying := bytes.NewReader([]byte("synthetic metadata"))
	reader := contextReader{ctx, cancellingReader{underlying, cancel}}
	var buffer [4]byte
	if n, err := reader.Read(buffer[:]); n != 4 || !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation during read lost: n=%d err=%v", n, err)
	}
	remaining := underlying.Len()
	if n, err := reader.Read(buffer[:]); n != 0 || !errors.Is(err, context.Canceled) || underlying.Len() != remaining {
		t.Fatalf("decoder kept reading: n=%d err=%v", n, err)
	}
	if _, err := reader.Seek(0, io.SeekStart); !errors.Is(err, context.Canceled) || underlying.Len() != remaining {
		t.Fatalf("decoder kept seeking: %v", err)
	}
}

// countingReader records how far into the source the wrapped reader read.
type countingReader struct {
	*bytes.Reader
	reads    int
	furthest int64
}

func (r *countingReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	r.reads++
	if end := r.Size() - int64(r.Len()); end > r.furthest {
		r.furthest = end
	}
	return n, err
}

func TestBufferedReaderMatchesSource(t *testing.T) {
	data := make([]byte, 3*bufferedReaderSize+17)
	for i := range data {
		data[i] = byte(i * 7)
	}
	want := bytes.NewReader(data)
	got := newBufferedReader(bytes.NewReader(data))
	type op struct {
		seek   int64
		whence int
		read   int
	}
	ops := []op{
		{0, io.SeekCurrent, 1}, {0, io.SeekCurrent, 3}, {5, io.SeekCurrent, 8},
		{-4, io.SeekCurrent, 2}, {bufferedReaderSize - 2, io.SeekStart, 5},
		{0, io.SeekCurrent, bufferedReaderSize}, {1, io.SeekCurrent, bufferedReaderSize + 9},
		{-10, io.SeekEnd, 4}, {0, io.SeekCurrent, 20}, {int64(len(data)) + 5, io.SeekStart, 1},
		{3, io.SeekStart, 0}, {0, io.SeekCurrent, 6},
	}
	for i, o := range ops {
		wantPosition, wantErr := want.Seek(o.seek, o.whence)
		gotPosition, gotErr := got.Seek(o.seek, o.whence)
		if wantPosition != gotPosition || (wantErr == nil) != (gotErr == nil) {
			t.Fatalf("op %d seek: want %d %v, got %d %v", i, wantPosition, wantErr, gotPosition, gotErr)
		}
		wantBytes, gotBytes := make([]byte, o.read), make([]byte, o.read)
		wantN, wantErr := io.ReadFull(want, wantBytes)
		gotN, gotErr := io.ReadFull(got, gotBytes)
		if wantN != gotN || !bytes.Equal(wantBytes, gotBytes) || !errors.Is(gotErr, wantErr) {
			t.Fatalf("op %d read: want %d %v, got %d %v", i, wantN, wantErr, gotN, gotErr)
		}
	}
	if _, err := got.Seek(-1, io.SeekStart); err == nil {
		t.Fatal("negative seek accepted")
	}
}

func TestBufferedReaderBoundsReadAhead(t *testing.T) {
	source := &countingReader{Reader: bytes.NewReader(make([]byte, 1<<20))}
	reader := newBufferedReader(source)
	header := make([]byte, 8)
	for range 64 {
		if _, err := io.ReadFull(reader, header[:1]); err != nil {
			t.Fatal(err)
		}
	}
	if source.reads != 1 {
		t.Fatalf("small reads within one window cost %d underlying reads", source.reads)
	}
	// Skipping a large payload must not read it.
	if _, err := reader.Seek(1<<19, io.SeekCurrent); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(reader, header); err != nil {
		t.Fatal(err)
	}
	if limit := int64(1<<19 + 64 + bufferedReaderSize); source.furthest > limit {
		t.Fatalf("read ahead to %d, beyond %d", source.furthest, limit)
	}
}
