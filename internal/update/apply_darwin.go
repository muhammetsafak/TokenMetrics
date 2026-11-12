//go:build darwin

package update

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const (
	codesignTimeout = 2 * time.Minute
	xattrTimeout    = 30 * time.Second
)

// configurePlatform wires the real codesign and xattr calls.
func (in *installer) configurePlatform() {
	in.verifySignature = runCodesign
	in.clearQuarantine = runClearQuarantine
}

// install replaces the .app bundle target with the bundle found in srcDir.
// The new bundle is copied next to the target (same volume, so the final
// rename is atomic), checked with codesign and stripped of the quarantine
// attribute before anything is touched.
func (in installer) install(srcDir, target string) error {
	if err := requireKind(target, true); err != nil {
		return err
	}
	bundle, err := findBundle(srcDir, filepath.Base(target))
	if err != nil {
		return err
	}
	parent, base := filepath.Dir(target), filepath.Base(target)
	scratch, err := os.MkdirTemp(parent, stagePrefix+base+stageInfix+"*")
	if err != nil {
		return fmt.Errorf("update: create the staging directory: %w", err)
	}
	defer os.RemoveAll(scratch)

	staged := filepath.Join(scratch, base)
	if err := copyTree(bundle, staged); err != nil {
		return fmt.Errorf("update: stage the new bundle: %w", err)
	}
	if err := in.verifySignature(staged); err != nil {
		return err
	}
	// Still before the swap: a failure here leaves the installation alone.
	if err := in.clearQuarantine(staged); err != nil {
		return err
	}
	return swapReplace(in.rename, staged, target)
}

// findBundle picks the .app directory in the extracted release: the one that
// has the same name as the installed bundle, otherwise the only one.
func findBundle(srcDir, wantName string) (string, error) {
	entries, err := os.ReadDir(srcDir)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrNoPayload, err)
	}
	var found []string
	for _, e := range entries {
		if e.IsDir() && strings.HasSuffix(e.Name(), ".app") {
			found = append(found, e.Name())
		}
	}
	for _, name := range found {
		if name == wantName {
			return filepath.Join(srcDir, name), nil
		}
	}
	if len(found) == 1 {
		return filepath.Join(srcDir, found[0]), nil
	}
	return "", fmt.Errorf("%w: found %d .app bundles", ErrNoPayload, len(found))
}

// runCodesign verifies the bundle signature. The release bundles carry an
// ad-hoc signature (no identity), which codesign still verifies; a bundle
// that was altered or half copied does not.
func runCodesign(bundle string) error {
	ctx, cancel := context.WithTimeout(context.Background(), codesignTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "codesign", "--verify", "--deep", "--strict", bundle).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w: %v: %s", ErrSignature, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// runClearQuarantine removes com.apple.quarantine from the whole bundle so
// Gatekeeper does not block the first launch of the new version. Files
// written by this process normally carry no such attribute and xattr then
// exits non-zero, so a failure is deliberately not an error: the attribute is
// absent or the update is no worse than a manual download.
func runClearQuarantine(bundle string) error {
	ctx, cancel := context.WithTimeout(context.Background(), xattrTimeout)
	defer cancel()
	_ = exec.CommandContext(ctx, "xattr", "-dr", "com.apple.quarantine", bundle).Run()
	return nil
}
