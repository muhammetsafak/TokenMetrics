//go:build linux

package update

import "path/filepath"

// payloadName is the executable inside the Linux release archive.
const payloadName = "tokenmetrics"

// configurePlatform has nothing to wire: only macOS verifies signatures.
func (in *installer) configurePlatform() {}

// install replaces the executable with a rename over it. The running process
// keeps the old inode open, so the swap is safe and atomic.
func (in installer) install(srcDir, target string) error {
	return in.installFile(filepath.Join(srcDir, payloadName), target, false)
}
