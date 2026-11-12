//go:build !darwin

package update

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// TestInstallPlatform runs the Windows or Linux install against the layout of
// the release archive: the executable directly in the extraction directory.
func TestInstallPlatform(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	target := filepath.Join(dir, "bin", "tokenmetrics")
	writeFile(t, filepath.Join(src, payloadName), "new", 0o755)
	writeFile(t, target, "old", 0o755)

	in := defaultInstaller()
	if err := in.apply(src, target); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, target); got != "new" {
		t.Errorf("target = %q, want new", got)
	}
	// Windows keeps a ".old" (a running exe cannot be overwritten); Linux
	// renames over the target and has nothing to clean up.
	if got := exists(target + oldSuffix); got != (runtime.GOOS == "windows") {
		t.Errorf(".old exists = %v on %s", got, runtime.GOOS)
	}
	if err := CleanupOld(target); err != nil {
		t.Fatal(err)
	}
	if exists(target + oldSuffix) {
		t.Error(".old survived CleanupOld")
	}
	if entries, _ := os.ReadDir(filepath.Dir(target)); len(entries) != 1 {
		t.Errorf("entries = %v, want only the target", entries)
	}
}
