package update

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func writeFile(t *testing.T, path, content string, perm os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), perm); err != nil {
		t.Fatal(err)
	}
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// names lists the entries of dir, to prove nothing stray is left behind.
func names(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

// failingRename fails the n-th call (1-based) and delegates the others.
func failingRename(n int, calls *[]string) renameFunc {
	count := 0
	return func(oldpath, newpath string) error {
		count++
		*calls = append(*calls, filepath.Base(oldpath)+"->"+filepath.Base(newpath))
		if count == n {
			return errors.New("injected rename failure")
		}
		return os.Rename(oldpath, newpath)
	}
}

func TestSwapReplaceSuccess(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "app")
	staged := filepath.Join(dir, "staged")
	writeFile(t, target, "old", 0o755)
	writeFile(t, staged, "new", 0o755)

	if err := swapReplace(os.Rename, staged, target); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, target); got != "new" {
		t.Errorf("target = %q, want new", got)
	}
	if got := readFile(t, target+oldSuffix); got != "old" {
		t.Errorf("backup = %q, want old", got)
	}
	if exists(staged) {
		t.Error("staged file still exists")
	}
}

func TestSwapReplaceSetsStaleBackupAside(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "app")
	writeFile(t, target, "old", 0o755)
	writeFile(t, filepath.Join(dir, "staged"), "new", 0o755)
	// A directory as stale backup also has to be handled (macOS bundles). It
	// may be the running image, so it must survive, under another name.
	writeFile(t, target+oldSuffix+"/inner/file", "ancient", 0o644)

	if err := swapReplace(os.Rename, filepath.Join(dir, "staged"), target); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, target+oldSuffix); got != "old" {
		t.Errorf("backup = %q, want old", got)
	}
	var aside []string
	for _, n := range names(t, dir) {
		if strings.HasPrefix(n, "app.old-") {
			aside = append(aside, n)
		}
	}
	if len(aside) != 1 {
		t.Fatalf("entries = %v, want exactly one app.old-<n>", names(t, dir))
	}
	if got := readFile(t, filepath.Join(dir, aside[0], "inner", "file")); got != "ancient" {
		t.Errorf("the previous backup was altered: %q", got)
	}
	if !isLeftover(aside[0], "app") {
		t.Errorf("CleanupOld would not remove %s", aside[0])
	}
}

func TestSwapReplaceTwiceInOneSession(t *testing.T) {
	// Two updates without a restart in between: the second must succeed and
	// keep every earlier image until CleanupOld runs.
	dir := t.TempDir()
	target := filepath.Join(dir, "app")
	writeFile(t, target, "v1", 0o755)
	for _, v := range []string{"v2", "v3"} {
		staged := filepath.Join(dir, "staged-"+v)
		writeFile(t, staged, v, 0o755)
		if err := swapReplace(os.Rename, staged, target); err != nil {
			t.Fatalf("%s: %v", v, err)
		}
	}
	if got := readFile(t, target); got != "v3" {
		t.Errorf("target = %q, want v3", got)
	}
	if got := readFile(t, target+oldSuffix); got != "v2" {
		t.Errorf("backup = %q, want v2", got)
	}
	if err := CleanupOld(target); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(names(t, dir), ","); got != "app" {
		t.Errorf("entries after cleanup = %s, want only app", got)
	}
}

func TestSwapReplaceRollsBackWhenSecondRenameFails(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "app")
	staged := filepath.Join(dir, "staged")
	writeFile(t, target, "old", 0o755)
	writeFile(t, staged, "new", 0o755)

	var calls []string
	err := swapReplace(failingRename(2, &calls), staged, target)
	if err == nil || !strings.Contains(err.Error(), "injected rename failure") {
		t.Fatalf("err = %v, want the injected failure", err)
	}
	if got := readFile(t, target); got != "old" {
		t.Errorf("target = %q, want the original after rollback", got)
	}
	if exists(target + oldSuffix) {
		t.Error("backup left behind after rollback")
	}
	want := []string{"app->app.old", "staged->app", "app.old->app"}
	if strings.Join(calls, ",") != strings.Join(want, ",") {
		t.Errorf("rename calls = %v, want %v", calls, want)
	}
}

func TestSwapReplaceReportsFailedRollback(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "app")
	staged := filepath.Join(dir, "staged")
	writeFile(t, target, "old", 0o755)
	writeFile(t, staged, "new", 0o755)

	n := 0
	rename := func(oldpath, newpath string) error {
		n++
		if n == 1 {
			return os.Rename(oldpath, newpath)
		}
		return errors.New("disk gone")
	}
	err := swapReplace(rename, staged, target)
	if err == nil {
		t.Fatal("want an error")
	}
	if !strings.Contains(err.Error(), "restore") || !strings.Contains(err.Error(), target+oldSuffix) {
		t.Errorf("error %q does not say where the old copy is", err)
	}
}

func TestSwapReplaceFirstRenameFailureChangesNothing(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "app")
	writeFile(t, target, "old", 0o755)
	writeFile(t, filepath.Join(dir, "staged"), "new", 0o755)

	var calls []string
	if err := swapReplace(failingRename(1, &calls), filepath.Join(dir, "staged"), target); err == nil {
		t.Fatal("want an error")
	}
	if got := readFile(t, target); got != "old" {
		t.Errorf("target = %q, want old", got)
	}
	if len(calls) != 1 {
		t.Errorf("rename calls = %v, want only the first", calls)
	}
}

func TestStageFile(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "payload")
	target := filepath.Join(dir, "app")
	writeFile(t, src, "binary", 0o600)

	staged, err := stageFile(src, target)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(staged) != dir || !strings.HasPrefix(filepath.Base(staged), ".app.new-") {
		t.Errorf("staged = %s, want a .app.new-* file next to the target", staged)
	}
	if got := readFile(t, staged); got != "binary" {
		t.Errorf("content = %q", got)
	}
	if runtime.GOOS != "windows" {
		info, _ := os.Stat(staged)
		if info.Mode().Perm() != 0o755 {
			t.Errorf("mode = %v, want 0755", info.Mode().Perm())
		}
	}
}

func TestStageFileMissingSourceLeavesNothing(t *testing.T) {
	dir := t.TempDir()
	if _, err := stageFile(filepath.Join(dir, "nope"), filepath.Join(dir, "app")); err == nil {
		t.Fatal("want an error")
	}
	if got := names(t, dir); len(got) != 0 {
		t.Errorf("leftovers: %v", got)
	}
}

func TestInstallFile(t *testing.T) {
	for _, swap := range []bool{false, true} {
		dir := t.TempDir()
		payload := filepath.Join(dir, "src", "payload")
		target := filepath.Join(dir, "app")
		writeFile(t, payload, "new", 0o755)
		writeFile(t, target, "old", 0o755)

		in := installer{rename: os.Rename}
		if err := in.installFile(payload, target, swap); err != nil {
			t.Fatalf("swap=%v: %v", swap, err)
		}
		if got := readFile(t, target); got != "new" {
			t.Errorf("swap=%v: target = %q, want new", swap, got)
		}
		if swap {
			if got := readFile(t, target+oldSuffix); got != "old" {
				t.Errorf("backup = %q, want old", got)
			}
		} else if exists(target + oldSuffix) {
			t.Error("rename-over must not leave a backup")
		}
		wantEntries := "app,src"
		if swap {
			wantEntries = "app,app.old,src"
		}
		if got := strings.Join(names(t, dir), ","); got != wantEntries {
			t.Errorf("swap=%v: entries = %s, want %s", swap, got, wantEntries)
		}
	}
}

func TestInstallFileFailureKeepsOriginalAndRemovesStage(t *testing.T) {
	dir := t.TempDir()
	payload := filepath.Join(dir, "src", "payload")
	target := filepath.Join(dir, "app")
	writeFile(t, payload, "new", 0o755)
	writeFile(t, target, "old", 0o755)

	var calls []string
	in := installer{rename: failingRename(2, &calls)}
	if err := in.installFile(payload, target, true); err == nil {
		t.Fatal("want an error")
	}
	if got := readFile(t, target); got != "old" {
		t.Errorf("target = %q, want the original", got)
	}
	if got := names(t, dir); strings.Join(got, ",") != "app,src" {
		t.Errorf("entries = %v, want only app and src", got)
	}

	// Same for the rename-over variant.
	calls = nil
	in = installer{rename: failingRename(1, &calls)}
	if err := in.installFile(payload, target, false); err == nil {
		t.Fatal("want an error")
	}
	if got := names(t, dir); strings.Join(got, ",") != "app,src" {
		t.Errorf("entries = %v, want only app and src", got)
	}
}

func TestInstallFileRejectsBadInput(t *testing.T) {
	dir := t.TempDir()
	in := installer{rename: os.Rename}
	target := filepath.Join(dir, "app")
	writeFile(t, target, "old", 0o755)

	if err := in.installFile(filepath.Join(dir, "missing"), target, false); !errors.Is(err, ErrNoPayload) {
		t.Errorf("missing payload: err = %v, want ErrNoPayload", err)
	}
	if err := in.installFile(dir, target, false); !errors.Is(err, ErrNoPayload) {
		t.Errorf("directory payload: err = %v, want ErrNoPayload", err)
	}
	payload := filepath.Join(dir, "payload")
	writeFile(t, payload, "new", 0o755)
	if err := in.installFile(payload, filepath.Join(dir, "absent"), false); !errors.Is(err, ErrNotInstallable) {
		t.Errorf("missing target: err = %v, want ErrNotInstallable", err)
	}
	if err := in.installFile(payload, dir, false); !errors.Is(err, ErrNotInstallable) {
		t.Errorf("directory target: err = %v, want ErrNotInstallable", err)
	}
	if got := readFile(t, target); got != "old" {
		t.Errorf("target changed: %q", got)
	}
}

func TestCopyTree(t *testing.T) {
	src := filepath.Join(t.TempDir(), "src")
	dst := filepath.Join(t.TempDir(), "dst")
	writeFile(t, filepath.Join(src, "Contents", "Info.plist"), "plist", 0o644)
	writeFile(t, filepath.Join(src, "Contents", "MacOS", "tool"), "exec", 0o755)
	if runtime.GOOS != "windows" {
		if err := os.Symlink("MacOS/tool", filepath.Join(src, "Contents", "link")); err != nil {
			t.Fatal(err)
		}
	}

	if err := copyTree(src, dst); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(dst, "Contents", "Info.plist")); got != "plist" {
		t.Errorf("plist = %q", got)
	}
	if runtime.GOOS == "windows" {
		return
	}
	info, err := os.Stat(filepath.Join(dst, "Contents", "MacOS", "tool"))
	if err != nil || info.Mode().Perm() != 0o755 {
		t.Errorf("tool mode = %v (%v), want 0755", info, err)
	}
	link, err := os.Readlink(filepath.Join(dst, "Contents", "link"))
	if err != nil || link != "MacOS/tool" {
		t.Errorf("symlink = %q (%v), want it preserved", link, err)
	}
}

func TestCleanupOld(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "app")
	writeFile(t, target, "current", 0o755)
	writeFile(t, target+".old/inner/file", "old bundle", 0o644)
	writeFile(t, filepath.Join(dir, ".app.new-123456"), "half", 0o755)
	writeFile(t, filepath.Join(dir, ".app.new-abc/app/x"), "half bundle", 0o644)
	// Neighbours that look similar but are not ours.
	writeFile(t, filepath.Join(dir, "app.older"), "keep", 0o644)
	writeFile(t, filepath.Join(dir, "other.old"), "keep", 0o644)
	writeFile(t, filepath.Join(dir, ".other.new-1"), "keep", 0o644)
	// Set-aside backups of earlier updates go; look-alikes stay.
	writeFile(t, target+".old-1700000000000000000/inner", "older", 0o644)
	writeFile(t, target+".old-notes", "keep", 0o644)
	writeFile(t, target+".old-", "keep", 0o644)

	if err := CleanupOld(target); err != nil {
		t.Fatal(err)
	}
	want := ".other.new-1,app,app.old-,app.old-notes,app.older,other.old"
	if got := strings.Join(names(t, dir), ","); got != want {
		t.Errorf("entries = %s, want %s", got, want)
	}
	if err := CleanupOld(target); err != nil {
		t.Errorf("second run: %v", err)
	}
}

func TestCleanupOldMissingDirectory(t *testing.T) {
	if err := CleanupOld(filepath.Join(t.TempDir(), "gone", "app")); err != nil {
		t.Errorf("err = %v, want nil", err)
	}
}

func TestApplyRefusesManagedInstall(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("managed installs exist on Linux only")
	}
	t.Setenv("APPIMAGE", "/home/u/TokenMetrics.AppImage")
	dir := t.TempDir()
	target := filepath.Join(dir, "app")
	writeFile(t, target, "old", 0o755)
	writeFile(t, filepath.Join(dir, "src", "tokenmetrics"), "new", 0o755)

	err := Apply(filepath.Join(dir, "src"), target)
	if !errors.Is(err, ErrManagedInstall) {
		t.Fatalf("err = %v, want ErrManagedInstall", err)
	}
	if got := readFile(t, target); got != "old" {
		t.Errorf("target changed: %q", got)
	}
}

func TestApplyRefusesUnwritableDirectory(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "app")
	writeFile(t, target, "old", 0o755)
	if !makeReadOnly(t, dir) {
		return
	}
	err := Apply(filepath.Join(dir, "src"), target)
	if !errors.Is(err, ErrNotWritable) {
		t.Fatalf("err = %v, want ErrNotWritable", err)
	}
}

// makeReadOnly turns dir read-only and reports false (after skipping the
// test) where that cannot be enforced: Windows and root.
func makeReadOnly(t *testing.T, dir string) bool {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("directory permission bits are not enforced on Windows")
		return false
	}
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permission bits")
		return false
	}
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	return true
}

func TestCleanupOldWaitsForApply(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "app")
	writeFile(t, target, "x", 0o755)
	writeFile(t, target+oldSuffix, "backup", 0o755)

	applyMu.Lock() // an Apply is "running"
	done := make(chan error, 1)
	go func() { done <- CleanupOld(target) }()
	select {
	case <-done:
		applyMu.Unlock()
		t.Fatal("CleanupOld ran while an Apply held the lock")
	case <-time.After(100 * time.Millisecond):
	}
	if !exists(target + oldSuffix) {
		t.Error("the backup was removed while an Apply was running")
	}
	applyMu.Unlock()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if exists(target + oldSuffix) {
		t.Error("the backup survived CleanupOld")
	}
}

func TestApplyRejectsRelativePaths(t *testing.T) {
	dir := t.TempDir()
	if err := Apply(dir, "tokenmetrics"); !errors.Is(err, ErrNotInstallable) {
		t.Errorf("relative target: err = %v, want ErrNotInstallable", err)
	}
	if err := Apply("src", filepath.Join(dir, "tokenmetrics")); !errors.Is(err, ErrNotInstallable) {
		t.Errorf("relative source: err = %v, want ErrNotInstallable", err)
	}
}

func TestCopyFileSurvivesSync(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "a"), "data", 0o755)
	if err := copyFile(filepath.Join(dir, "a"), filepath.Join(dir, "b"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(dir, "b")); got != "data" {
		t.Errorf("content = %q", got)
	}
	syncDir(dir)                          // must not panic
	syncDir(filepath.Join(dir, "absent")) // best effort: no error, no panic
}
