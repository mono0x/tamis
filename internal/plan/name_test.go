package plan

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func FuzzFitName(f *testing.F) {
	for _, n := range []int{0, 251, 254, 255, 256} {
		f.Add("a写真"+strings.Repeat("x", 255), strings.Repeat("s", n))
	}
	f.Add("a\xffb", strings.Repeat("s", 253))
	f.Fuzz(func(t *testing.T, base, suffix string) {
		end := 0
		for end < len(base) {
			_, size := utf8.DecodeRuneInString(base[end:])
			if end+size+len(suffix) > MaxNameBytes {
				break
			}
			end += size
		}
		if got := FitName(base, suffix); got != base[:end] {
			t.Fatalf("got %q, want %q", got, base[:end])
		}
	})
}
