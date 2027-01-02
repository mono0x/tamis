package rule

import (
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/mono0x/tamis/internal/plan"
	"golang.org/x/text/unicode/norm"
)

func FuzzNormalizeFilename(f *testing.F) {
	f.Add("CON.jpg", false)
	for _, name := range []string{
		"CON." + strings.Repeat("x", 256),
		"CONxyz." + strings.Repeat("x", 251),
		"a/b\\c\x00\xff", "e\u0301.jpg", strings.Repeat("写", 86), "." + strings.Repeat("x", 255),
	} {
		f.Add(name, true)
		f.Add(name, false)
	}
	f.Fuzz(func(t *testing.T, name string, windows bool) {
		if name == "" || name == "." || name == ".." {
			return
		}
		got := normalizeFilename(name, windows)
		if got == "" || got == "." || got == ".." || len(got) > plan.MaxNameBytes || strings.ContainsAny(got, "/\\\x00") || !utf8.ValidString(got) || !norm.NFC.IsNormalString(got) {
			t.Fatalf("unsafe filename %q", got)
		}
		if !windows && len(name) <= plan.MaxNameBytes && utf8.ValidString(name) && norm.NFC.IsNormalString(name) && !strings.ContainsAny(name, "/\\\x00") && got != name {
			t.Fatalf("changed safe filename %q to %q", name, got)
		}
		if again := normalizeFilename(got, windows); again != got {
			t.Fatalf("normalization changed %q to %q", got, again)
		}
		if windows && reservedWindowsNames.MatchString(strings.TrimSuffix(got, filepath.Ext(got))) {
			t.Fatalf("reserved filename %q", got)
		}
	})
}

func FuzzRenderPath(f *testing.F) {
	for _, pair := range [][2]string{{"", ""}, {"a", "b"}, {"..", "a"}, {"a/b", ""}, {"", "\x00"}, {"\\", "."}} {
		f.Add(pair[0], pair[1])
	}
	template := compileTemplate("/archive/../lit/.{{make}}.{{model}}/file", nil)
	f.Fuzz(func(t *testing.T, makeValue, model string) {
		got, err := template.RenderPath(Env{Make: makeValue, Model: model})
		unsafe := makeValue == "" && model == ""
		for _, value := range []string{makeValue, model} {
			unsafe = unsafe || strings.ContainsAny(value, "/\\\x00") || value == "." || value == ".."
		}
		if unsafe {
			if err == nil {
				t.Fatalf("accepted unsafe path %q", got)
			}
		} else if want := "/archive/../lit/." + makeValue + "." + model + "/file"; err != nil || got != want {
			t.Fatalf("got %q, %v, want %q", got, err, want)
		}
	})
}
