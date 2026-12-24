//go:build darwin

package apply

import (
	"strings"
	"unicode/utf8"

	"golang.org/x/sys/unix"
	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

// renameExclusive publishes the destination without replacing an existing entry.
func renameExclusive(source, dest string) error {
	return unix.RenamexNp(source, dest, unix.RENAME_EXCL)
}

func caseInsensitive(path string) bool {
	const pcCaseSensitive = 11 // _PC_CASE_SENSITIVE in sys/unistd.h
	sensitive, err := unix.Pathconf(path, pcCaseSensitive)
	return err == nil && sensitive == 0
}

func (d destDir) key(path string) string {
	if d.foldCase {
		if len(path) == utf8.RuneCountInString(path) {
			return strings.ToLower(path)
		}
		path = cases.Fold().String(path)
	}
	return norm.NFC.String(path)
}
