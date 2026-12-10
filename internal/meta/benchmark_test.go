package meta

import (
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func BenchmarkChain(b *testing.B) {
	for _, format := range []string{"jpg", "png", "mp4"} {
		for _, tc := range []struct {
			name   string
			fields Fields
		}{
			{"all", nil},
			{"captured", Fields{FieldCaptured: true}},
			{"filesystem", Fields{FieldMTime: true}},
			{"date_added", Fields{FieldDateAdded: true}},
		} {
			b.Run(format+"/"+tc.name, func(b *testing.B) {
				benchmarkExtract(b, filepath.Join("..", "..", "testdata", "samples", "meaningless."+format), tc.fields)
			})
		}
	}
}

// BenchmarkChainCameraMovie lays a movie out the way cameras write one: the
// media data first, then a moov with several tracks to skip before the keyed date.
// The committed sample holds only an mvhd, so it cannot show how many reads
// and seeks walking the boxes costs.
func BenchmarkChainCameraMovie(b *testing.B) {
	sample, err := os.ReadFile(filepath.Join("..", "..", "testdata", "samples", "meaningless.mp4"))
	if err != nil {
		b.Fatal(err)
	}
	size := binary.BigEndian.Uint32(sample)
	ftyp, moov := sample[:size], sample[size:]
	children := moov[8:] // mvhd
	for range 8 {
		children = append(children, videoBox("trak", make([]byte, 16<<10))...)
	}
	key := []byte("com.apple.quicktime.creationdate")
	keys := make([]byte, 16+len(key))
	binary.BigEndian.PutUint32(keys[4:], 1)
	binary.BigEndian.PutUint32(keys[8:], uint32(8+len(key)))
	copy(keys[12:], "mdta")
	copy(keys[16:], key)
	date := append([]byte{0, 0, 0, 1, 0, 0, 0, 0}, "2001-02-03T04:05:06Z"...)
	metadata := append(make([]byte, 4), videoBox("keys", keys)...)
	metadata = append(metadata, videoBox("ilst", videoBox(string([]byte{0, 0, 0, 1}), videoBox("data", date)))...)
	children = append(children, videoBox("meta", metadata)...)
	// A sparse mdat: its size is declared, its payload is never written.
	const mdatSize = 64 << 20
	path := filepath.Join(b.TempDir(), "synthetic.mp4")
	file, err := os.Create(path)
	if err != nil {
		b.Fatal(err)
	}
	header := videoBox("mdat", nil)
	binary.BigEndian.PutUint32(header, mdatSize)
	_, err = file.Write(append(ftyp, header...))
	if err == nil {
		_, err = file.WriteAt(videoBox("moov", children), int64(len(ftyp))+mdatSize)
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		b.Fatal(err)
	}
	record := benchmarkExtract(b, path, Fields{FieldCaptured: true})
	if record.Captured == nil || record.Captured.Source != "qt:com.apple.quicktime.creationdate" {
		b.Fatalf("benchmark did not reach the movie date: %+v", record.Captured)
	}
}

func benchmarkExtract(b *testing.B, path string, fields Fields) *Record {
	chain := NewChain(time.UTC, time.UTC)
	chain.RequiredFields = func(string) Fields { return fields }
	b.ReportAllocs()
	var record *Record
	for b.Loop() {
		var err error
		record, err = chain.Extract(context.Background(), path)
		if err != nil || record.ExtractionFailed {
			b.Fatalf("synthetic extraction failed: %v %v", err, record.Warnings)
		}
	}
	return record
}
