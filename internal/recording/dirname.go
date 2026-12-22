package recording

import (
	"path/filepath"
	"strings"
)

// DirOnDisk returns the path that dir, a folder at or under root, has on disk
// under goos (a runtime.GOOS value). Comparing it with a path read from a
// directory listing works where comparing dir itself may not: Windows opens a
// folder by either spelling, but only lists one (see RelDirOnDisk). root is
// kept as it is spelled, since listings are joined to that spelling. Under a
// \\?\ root, Windows keeps every name as given.
func DirOnDisk(goos, root, dir string) string {
	if goos != "windows" || strings.HasPrefix(root, `\\?\`) {
		return dir
	}
	rel, err := filepath.Rel(root, dir)
	if err != nil {
		return dir // on another drive
	}
	return filepath.Join(root, RelDirOnDisk(goos, rel))
}

// RelDirOnDisk is DirOnDisk for a path relative to its root.
//
// Windows drops the dots and spaces a folder's name ends with: all of them
// where the name ends the path, which is how a folder is created, but only a
// single dot in the middle of one. RelDirOnDisk drops them all from every name,
// so the folder is found wherever in a path it stands. A name of nothing else
// is left out, as Windows creates no folder for it.
func RelDirOnDisk(goos, rel string) string {
	if goos != "windows" || rel == "" {
		return rel
	}
	const sep = string(filepath.Separator)
	var names []string
	for name := range strings.SplitSeq(rel, sep) {
		if name != ".." {
			name = strings.TrimRight(name, ". ")
		}
		if name != "" {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return "."
	}
	return strings.Join(names, sep)
}
