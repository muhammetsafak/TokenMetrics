package update

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Errors reported by the install step.
var (
	// ErrNotInstallable means the running application cannot be replaced in
	// place, for example a macOS binary that does not live in an .app bundle,
	// or a target that is missing or of the wrong kind.
	ErrNotInstallable = errors.New("update: this installation cannot be updated in place")
	// ErrNotWritable means the directory that holds the application is not
	// writable by the current user.
	ErrNotWritable = errors.New("update: the installation directory is not writable")
	// ErrManagedInstall means the application is managed by something else (an
	// AppImage, a package manager, a snap) and must not be overwritten.
	ErrManagedInstall = errors.New("update: the installation is managed by the system")
	// ErrSignature means the new macOS bundle failed code signature
	// verification and was not installed.
	ErrSignature = errors.New("update: the new bundle failed code signature verification")
	// ErrNoPayload means the extracted release does not contain the
	// application for this platform.
	ErrNoPayload = errors.New("update: the extracted release has no application for this platform")
)

// InstallStatus tells whether the application can be replaced in place.
type InstallStatus int

// Install statuses.
const (
	// InstallOK means the application can be replaced.
	InstallOK InstallStatus = iota
	// InstallNotWritable means the installation directory is not writable.
	InstallNotWritable
	// InstallManaged means a package manager or an AppImage owns the file.
	InstallManaged
)

// String returns the stable identifier of the status: "ok", "not_writable"
// or "managed".
func (s InstallStatus) String() string {
	switch s {
	case InstallOK:
		return "ok"
	case InstallNotWritable:
		return "not_writable"
	case InstallManaged:
		return "managed"
	default:
		return fmt.Sprintf("InstallStatus(%d)", int(s))
	}
}

// Err returns nil for InstallOK and the matching sentinel error otherwise.
func (s InstallStatus) Err() error {
	switch s {
	case InstallOK:
		return nil
	case InstallNotWritable:
		return ErrNotWritable
	case InstallManaged:
		return ErrManagedInstall
	default:
		return fmt.Errorf("update: unknown install status %d", int(s))
	}
}

// managedPrefixes are Linux locations owned by a package manager or snapd.
var managedPrefixes = []string{"/usr/", "/opt/", "/snap/"}

// ResolveTarget returns the path that an update replaces: the .app bundle on
// macOS, the executable itself on Windows and Linux. Symlinks are resolved,
// so a launcher link never ends up being overwritten.
func ResolveTarget() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("update: locate the running executable: %w", err)
	}
	return resolveTarget(exe)
}

// resolveTarget maps an executable path to the update target.
func resolveTarget(exe string) (string, error) {
	resolved, err := filepath.EvalSymlinks(exe)
	if err != nil {
		return "", fmt.Errorf("update: resolve %s: %w", exe, err)
	}
	return targetFromExecutable(resolved)
}

// CanInstall reports whether target can be replaced: not managed by the
// system and living in a directory the current user can write to.
func CanInstall(target string) InstallStatus {
	return canInstall(target, runtime.GOOS, os.Getenv)
}

func canInstall(target, goos string, getenv func(string) string) InstallStatus {
	if isManaged(target, goos, getenv) {
		return InstallManaged
	}
	if !dirWritable(filepath.Dir(target)) {
		return InstallNotWritable
	}
	return InstallOK
}

// isManaged recognises installations that must not be overwritten. Only Linux
// has them: an AppImage mounts read-only and sets APPIMAGE, and /usr, /opt
// and /snap belong to the package manager.
func isManaged(target, goos string, getenv func(string) string) bool {
	if goos != "linux" {
		return false
	}
	if getenv("APPIMAGE") != "" {
		return true
	}
	p := filepath.ToSlash(filepath.Clean(target))
	for _, prefix := range managedPrefixes {
		if strings.HasPrefix(p, prefix) {
			return true
		}
	}
	return false
}

// dirWritable proves writability the only reliable way: by creating (and
// removing) a file. Permission bits and read-only mounts cannot be trusted.
func dirWritable(dir string) bool {
	f, err := os.CreateTemp(dir, ".tokenmetrics-write-check-*")
	if err != nil {
		return false
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return true
}
