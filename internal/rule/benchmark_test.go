package rule

import (
	"fmt"
	"testing"
	"time"

	"github.com/mono0x/tamis/internal/meta"
)

func BenchmarkEvaluate10000(b *testing.B) {
	for _, tc := range []struct {
		name  string
		rules []Rule
	}{
		{"single", []Rule{{Name: "images", Location: "/input", Recursive: true, When: `kind == "image" && captured != nil`, Stop: true, Actions: []Action{
			{Copy: `/tmp/benchmark/{{ captured | date "2006/01" }}/`},
		}}}},
		// The shape of config.example.yaml, plus a capture rule that exercises
		// the filters and stops before the archive rules for its files.
		{"example", []Rule{
			{Name: "screenshots", Location: "/input", Recursive: true, Capture: `^shot-(?P<number>\d+)`, When: `kind == "image" && width > 0`, Actions: []Action{
				{Move: `/tmp/benchmark/Screenshots/{{ dir | slug }}/`, Rename: `{{ capture.number | pad 8 }}-{{ basename | lower | trunc 12 }}{{ ext }}`},
			}},
			{Name: "archive-images", Location: "/input", Recursive: true, When: `kind == "image" && captured != nil`, Actions: []Action{
				{Copy: `{{archive}}/Images/{{captured | date "2006/01"}}/`, Rename: `{{captured | date "20060102_150405"}}_{{basename}}{{ext}}`},
			}},
			{Name: "archive-videos", Location: "/input", Recursive: true, When: `kind == "video" && captured != nil`, Actions: []Action{
				{Copy: `{{archive}}/Videos/{{captured | date "2006/01"}}/`, Rename: `{{captured | date "20060102_150405"}}_{{basename}}{{ext}}`},
			}},
		}},
	} {
		b.Run(tc.name, func(b *testing.B) {
			compiled, err := New(&Config{Version: 1, Settings: Settings{AssumeTimezone: "utc"}, Vars: map[string]string{"archive": "/tmp/benchmark/Archive"}, Rules: tc.rules})
			if err != nil {
				b.Fatal(err)
			}
			records := benchmarkRecords(10_000)
			now := time.Date(2001, 2, 3, 4, 5, 6, 0, time.UTC)
			b.ReportAllocs()
			for b.Loop() {
				if _, err := compiled.Evaluate(records, now); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// benchmarkRecords spreads meaningless images, screenshots, and videos over
// nested directories.
func benchmarkRecords(n int) []meta.Record {
	captured := meta.Timestamp{Time: time.Date(2001, 2, 3, 4, 5, 6, 0, time.UTC), HasOffset: true, Source: "synthetic"}
	records := make([]meta.Record, n)
	for i := range records {
		name, kind, format := fmt.Sprintf("meaningless-%05d.jpg", i), meta.KindImage, meta.FormatJPEG
		switch i % 4 {
		case 1:
			name = fmt.Sprintf("shot-%05d.png", i)
			format = meta.FormatPNG
		case 2:
			name, kind, format = fmt.Sprintf("meaningless-%05d.mp4", i), meta.KindVideo, meta.FormatMP4
		}
		records[i] = meta.Record{Path: fmt.Sprintf("/input/Synthetic %02d/%s", i%20, name), Kind: kind, Format: format, Width: 16, Height: 16, Captured: &captured}
	}
	return records
}
