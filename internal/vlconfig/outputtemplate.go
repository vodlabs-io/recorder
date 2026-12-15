package vlconfig

import (
	"fmt"
	"path/filepath"
	"strings"
)

// ValidateOutputTemplate checks that tmpl is a folder layout relative to the
// download folder. Empty is valid (it means DefaultOutputTemplate). A full path
// is refused in Unix and Windows form alike, whichever system the daemon runs
// on: a leading slash or backslash, or a drive letter.
func ValidateOutputTemplate(tmpl string) error {
	t := strings.TrimSpace(tmpl)
	if t == "" {
		return nil
	}
	if t[0] == '/' || t[0] == '\\' || hasDriveLetter(t) || filepath.IsAbs(t) {
		return fmt.Errorf("output template %q is a full path: it must be a folder layout inside the download folder, such as %q",
			tmpl, DefaultOutputTemplate)
	}
	return nil
}

// hasDriveLetter reports whether s starts with a Windows drive, such as "D:".
func hasDriveLetter(s string) bool {
	if len(s) < 2 || s[1] != ':' {
		return false
	}
	c := s[0] | 0x20 // lower case
	return c >= 'a' && c <= 'z'
}
