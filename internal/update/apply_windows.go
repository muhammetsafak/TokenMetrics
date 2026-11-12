//go:build windows

package update

import "path/filepath"

// payloadName is the executable inside the Windows release archive.
const payloadName = "tokenmetrics.exe"

// configurePlatform has nothing to wire: only macOS verifies signatures.
func (in *installer) configurePlatform() {}

// install replaces the running executable. Windows lets a running exe be
// renamed but not overwritten, so the current file moves to "<target>.old"
// and the new one takes its name; CleanupOld removes the old one next start.
func (in installer) install(srcDir, target string) error {
	return in.installFile(filepath.Join(srcDir, payloadName), target, true)
}
