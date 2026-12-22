package recording

import (
	"path/filepath"
	"testing"
)

func TestRelDirOnDisk(t *testing.T) {
	for rel, want := range map[string]string{
		"tiktok/luna/2026-12-21_20-00-00+0100":  "tiktok/luna/2026-12-21_20-00-00+0100",
		"tiktok/luna./2026-12-21_20-00-00+0100": "tiktok/luna/2026-12-21_20-00-00+0100",
		"tiktok/luna... /S1":                    "tiktok/luna/S1",
		"tiktok/luna /S1":                       "tiktok/luna/S1",
		"2026-12-21/luna.":                      "2026-12-21/luna",
		"tiktok/luna._2026-12-21":               "tiktok/luna._2026-12-21",
		"tiktok/.luna.b/S1":                     "tiktok/.luna.b/S1",
		"tiktok/.../S1":                         "tiktok/S1",
		"../other/luna./S1":                     "../other/luna/S1",
		"tiktok/.. /S1":                         "tiktok/S1", // never a step up
		"...":                                   ".",
		".":                                     ".",
		"":                                      "",
	} {
		rel, want := filepath.FromSlash(rel), filepath.FromSlash(want)
		if got := RelDirOnDisk("windows", rel); got != want {
			t.Errorf("RelDirOnDisk(windows, %q) = %q, want %q", rel, got, want)
		}
		if got := RelDirOnDisk("windows", want); got != want {
			t.Errorf("RelDirOnDisk(windows, %q) = %q, want it unchanged", want, got)
		}
		for _, goos := range []string{"linux", "darwin"} {
			if got := RelDirOnDisk(goos, rel); got != rel {
				t.Errorf("RelDirOnDisk(%s, %q) = %q, want it unchanged", goos, rel, got)
			}
		}
	}
}

func TestDirOnDiskKeepsTheRootAsSpelled(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Rec.")
	dir := filepath.Join(root, "tiktok", "luna.", "S1")
	if got, want := DirOnDisk("windows", root, dir), filepath.Join(root, "tiktok", "luna", "S1"); got != want {
		t.Errorf("DirOnDisk(windows) = %q, want %q", got, want)
	}
	if got := DirOnDisk("linux", root, dir); got != dir {
		t.Errorf("DirOnDisk(linux) = %q, want %q", got, dir)
	}
	if got := DirOnDisk("windows", `\\?\D:\Rec`, `\\?\D:\Rec\luna.\S1`); got != `\\?\D:\Rec\luna.\S1` {
		t.Errorf("DirOnDisk(windows) under a \\\\?\\ root = %q, want it unchanged", got)
	}
	if got := DirOnDisk("windows", root, root); got != root {
		t.Errorf("DirOnDisk(windows) of the root = %q, want %q", got, root)
	}
}
