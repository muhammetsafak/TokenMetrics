//go:build !windows

package update

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// TestCopyTreeIgnoresUmask: a restrictive umask must not narrow the
// permissions of the installed tree, or other users could no longer open an
// application that was readable before the update. The umask is process wide,
// so this test must not run in parallel (none do).
func TestCopyTreeIgnoresUmask(t *testing.T) {
	src := filepath.Join(t.TempDir(), "src")
	dst := filepath.Join(t.TempDir(), "dst")
	writeFile(t, filepath.Join(src, "Contents", "MacOS", "tool"), "exec", 0o755)
	writeFile(t, filepath.Join(src, "Contents", "Info.plist"), "plist", 0o644)
	for _, d := range []string{src, filepath.Join(src, "Contents"), filepath.Join(src, "Contents", "MacOS")} {
		if err := os.Chmod(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	old := syscall.Umask(0o077)
	defer syscall.Umask(old)
	if err := copyTree(src, dst); err != nil {
		t.Fatal(err)
	}
	syscall.Umask(old)

	for p, want := range map[string]os.FileMode{
		dst:                                     0o755,
		filepath.Join(dst, "Contents"):          0o755,
		filepath.Join(dst, "Contents", "MacOS"): 0o755,
		filepath.Join(dst, "Contents", "MacOS", "tool"): 0o755,
		filepath.Join(dst, "Contents", "Info.plist"):    0o644,
	} {
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != want {
			t.Errorf("%s: mode = %v, want %v", p, info.Mode().Perm(), want)
		}
	}
}
