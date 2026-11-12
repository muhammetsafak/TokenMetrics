//go:build darwin

package update

import (
	"fmt"
	"path/filepath"
	"strings"
)

// targetFromExecutable maps .../X.app/Contents/MacOS/<exe> to the bundle root
// .../X.app. An executable outside an .app bundle cannot be updated.
func targetFromExecutable(exe string) (string, error) {
	macOS := filepath.Dir(exe)
	contents := filepath.Dir(macOS)
	bundle := filepath.Dir(contents)
	if filepath.Base(macOS) != "MacOS" || filepath.Base(contents) != "Contents" ||
		!strings.HasSuffix(filepath.Base(bundle), ".app") || filepath.Base(bundle) == ".app" {
		return "", fmt.Errorf("%w: %s is not inside an .app bundle", ErrNotInstallable, exe)
	}
	return bundle, nil
}
