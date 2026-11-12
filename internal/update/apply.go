package update

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	// oldSuffix marks the previous installation kept next to the target until
	// the next start removes it (CleanupOld).
	oldSuffix = ".old"
	// stagePrefix and stageInfix build the names of temporary files and
	// directories created next to the target: ".<base>.new-<random>".
	stagePrefix = "."
	stageInfix  = ".new-"
)

// applyMu serialises installs; two swaps of the same target would corrupt it.
var applyMu sync.Mutex

type renameFunc func(oldpath, newpath string) error

// installer carries the side effects of an install so tests can replace them.
type installer struct {
	rename renameFunc
	// verifySignature checks a staged macOS bundle (macOS only).
	verifySignature func(bundle string) error
	// clearQuarantine strips com.apple.quarantine from a staged bundle
	// (macOS only).
	clearQuarantine func(bundle string) error
}

func defaultInstaller() installer {
	in := installer{rename: os.Rename}
	in.configurePlatform()
	return in
}

// Apply installs the release unpacked in srcDir (the Extract destination) over
// target (see ResolveTarget). The running process keeps the old version; the
// new one takes over on the next start. The previous installation stays next
// to the target as "<target>.old" until CleanupOld removes it.
//
// Nothing is replaced when the target is managed by the system, not writable,
// or when the new application cannot be staged (and, on macOS, its code
// signature verified). If the final step fails the previous installation is
// restored.
func Apply(srcDir, target string) error {
	if !filepath.IsAbs(target) || !filepath.IsAbs(srcDir) {
		return fmt.Errorf("%w: paths must be absolute (target %q, source %q)", ErrNotInstallable, target, srcDir)
	}
	if err := CanInstall(target).Err(); err != nil {
		return fmt.Errorf("%w: %s", err, target)
	}
	return defaultInstaller().apply(srcDir, target)
}

func (in installer) apply(srcDir, target string) error {
	applyMu.Lock()
	defer applyMu.Unlock()
	return in.install(srcDir, target)
}

// CleanupOld removes what a previous Apply left next to target: the ".old"
// installation, the ".old-<n>" backups set aside by later updates and
// unfinished staging files. Call it once at startup. It removes as much as it
// can and returns the failures joined; a missing target directory is not an
// error. It waits for a running Apply, so it can never delete the backup an
// install is about to restore.
func CleanupOld(target string) error {
	applyMu.Lock()
	defer applyMu.Unlock()

	dir, base := filepath.Split(target)
	if dir == "" {
		dir = "."
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("update: clean up %s: %w", dir, err)
	}
	var errs []error
	for _, e := range entries {
		name := e.Name()
		if !isLeftover(name, base) {
			continue
		}
		if err := os.RemoveAll(filepath.Join(dir, name)); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// isLeftover reports whether name (next to an installation called base) is
// something Apply created: "<base>.old", "<base>.old-<digits>" or
// ".<base>.new-*". Look-alikes such as "<base>.old-notes" are not touched.
func isLeftover(name, base string) bool {
	if name == base+oldSuffix || strings.HasPrefix(name, stagePrefix+base+stageInfix) {
		return true
	}
	n, ok := strings.CutPrefix(name, base+oldSuffix+"-")
	if !ok || n == "" {
		return false
	}
	for _, r := range n {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// setAside moves path to a fresh "<path>-<n>" name and returns it.
func setAside(rename renameFunc, path string) (string, error) {
	for i := 0; i < 100; i++ {
		candidate := fmt.Sprintf("%s-%d", path, time.Now().UnixNano()+int64(i))
		if _, err := os.Lstat(candidate); err == nil {
			continue
		}
		return candidate, rename(path, candidate)
	}
	return "", errors.New("no free backup name")
}

// swapReplace moves target aside to "<target>.old" and puts staged in its
// place. When the second rename fails the first is undone, so target is never
// left missing; if even that fails the error says where the old copy is.
//
// A ".old" left by an earlier update is not deleted but set aside as
// "<target>.old-<n>": when the process was not restarted since that update, it
// is the image of the running application, which Windows cannot delete and
// which must not vanish from disk on macOS. CleanupOld removes it on a later
// start. The parent directory is flushed afterwards (best effort) so the
// rename survives a crash together with the file contents.
func swapReplace(rename renameFunc, staged, target string) error {
	old := target + oldSuffix
	if _, err := os.Lstat(old); err == nil {
		if _, err := setAside(rename, old); err != nil {
			return fmt.Errorf("update: set the previous backup aside: %w", err)
		}
	}
	if err := rename(target, old); err != nil {
		return fmt.Errorf("update: move the current installation aside: %w", err)
	}
	if err := rename(staged, target); err != nil {
		err = fmt.Errorf("update: put the new installation in place: %w", err)
		if rbErr := rename(old, target); rbErr != nil {
			return errors.Join(err, fmt.Errorf("update: restore %s from %s: %w", target, old, rbErr))
		}
		return err
	}
	syncDir(filepath.Dir(target))
	return nil
}

// syncDir flushes a directory so renames and new entries in it are durable.
// It is best effort: some platforms (Windows) cannot fsync a directory, and a
// failure here must not undo a finished install.
func syncDir(dir string) {
	d, err := os.Open(dir)
	if err != nil {
		return
	}
	_ = d.Sync()
	_ = d.Close()
}

// stageFile copies src into a fresh executable file next to target and
// returns its path. The file is removed again on error.
func stageFile(src, target string) (staged string, err error) {
	dir, base := filepath.Split(target)
	if dir == "" {
		dir = "."
	}
	out, err := os.CreateTemp(dir, stagePrefix+base+stageInfix+"*")
	if err != nil {
		return "", fmt.Errorf("update: stage the new executable: %w", err)
	}
	name := out.Name()
	defer func() {
		// Not "staged": a "return "", err" has already cleared it.
		if err != nil {
			_ = os.Remove(name)
		}
	}()
	in, err := os.Open(src)
	if err != nil {
		_ = out.Close()
		return "", fmt.Errorf("update: open the new executable: %w", err)
	}
	defer in.Close()
	if _, err = io.Copy(out, in); err != nil {
		_ = out.Close()
		return "", fmt.Errorf("update: copy the new executable: %w", err)
	}
	if err = out.Sync(); err != nil {
		_ = out.Close()
		return "", fmt.Errorf("update: flush the new executable: %w", err)
	}
	if err = out.Close(); err != nil {
		return "", fmt.Errorf("update: close the new executable: %w", err)
	}
	if err = os.Chmod(name, 0o755); err != nil {
		return "", fmt.Errorf("update: make the new executable runnable: %w", err)
	}
	return name, nil
}

// requireKind checks that path exists (without following a final symlink) and
// is a directory (wantDir) or a regular file.
func requireKind(path string, wantDir bool) error {
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrNotInstallable, err)
	}
	if wantDir && !info.IsDir() || !wantDir && !info.Mode().IsRegular() {
		return fmt.Errorf("%w: %s has an unexpected type", ErrNotInstallable, path)
	}
	return nil
}

// requireRegular checks that path inside the extracted release is a regular
// file.
func requireRegular(path string) error {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return fmt.Errorf("%w: %s", ErrNoPayload, filepath.Base(path))
	}
	return nil
}

// installFile replaces a single-file installation: target is the executable
// and payload the new one from the extracted release. swap selects between
// the two-rename dance with a ".old" backup (Windows, where a running exe can
// be renamed but not overwritten) and an atomic rename over the target
// (Linux, where the running process keeps the old inode).
func (in installer) installFile(payload, target string, swap bool) error {
	if err := requireRegular(payload); err != nil {
		return err
	}
	if err := requireKind(target, false); err != nil {
		return err
	}
	staged, err := stageFile(payload, target)
	if err != nil {
		return err
	}
	if swap {
		err = swapReplace(in.rename, staged, target)
	} else {
		err = in.rename(staged, target)
		if err != nil {
			err = fmt.Errorf("update: put the new executable in place: %w", err)
		} else {
			syncDir(filepath.Dir(target))
		}
	}
	if err != nil {
		_ = os.Remove(staged)
	}
	return err
}

// copyTree copies the directory tree src to dst (which must not exist).
// Regular files and directories keep their permission bits regardless of the
// umask, symlinks are recreated as they are (Extract already proved they stay
// inside the tree); anything else is refused. The new directories are flushed
// to disk at the end.
func copyTree(src, dst string) error {
	type dirMode struct {
		path string
		perm fs.FileMode
	}
	var dirs []dirMode
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		out := filepath.Join(dst, rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			perm := info.Mode().Perm() | 0o700
			dirs = append(dirs, dirMode{out, perm})
			return os.Mkdir(out, perm)
		case d.Type()&fs.ModeSymlink != 0:
			linkTarget, err := os.Readlink(p)
			if err != nil {
				return err
			}
			return os.Symlink(linkTarget, out)
		case d.Type().IsRegular():
			return copyFile(p, out, info.Mode().Perm())
		default:
			return fmt.Errorf("update: cannot copy %s: %w", rel, ErrUnsupportedEntry)
		}
	})
	if err != nil {
		return err
	}
	// Mkdir applied the umask; restore the archive's bits now that nothing
	// is left to create inside.
	for _, d := range dirs {
		if err := os.Chmod(d.path, d.perm); err != nil {
			return err
		}
	}
	for i := len(dirs) - 1; i >= 0; i-- {
		syncDir(dirs[i].path)
	}
	return nil
}

func copyFile(src, dst string, perm fs.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm|0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	// The umask may have stripped bits; restore exactly what the archive had.
	return os.Chmod(dst, perm|0o600)
}
