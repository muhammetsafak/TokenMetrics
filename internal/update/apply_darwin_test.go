//go:build darwin

package update

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// fakeBundle writes a minimal bundle layout (no real signature) at root.
func fakeBundle(t *testing.T, root, marker string) {
	t.Helper()
	writeFile(t, filepath.Join(root, "Contents", "Info.plist"), marker, 0o644)
	writeFile(t, filepath.Join(root, "Contents", "MacOS", "tokenmetrics"), marker, 0o755)
	if err := os.Symlink("MacOS", filepath.Join(root, "Contents", "Current")); err != nil {
		t.Fatal(err)
	}
}

// darwinFixture builds an installed bundle "<dir>/Apps/TokenMetrics.app" and
// an extracted release "<dir>/src/TokenMetrics.app".
func darwinFixture(t *testing.T) (apps, src, target string) {
	t.Helper()
	dir := t.TempDir()
	apps = filepath.Join(dir, "Apps")
	src = filepath.Join(dir, "src")
	target = filepath.Join(apps, "TokenMetrics.app")
	fakeBundle(t, target, "old")
	fakeBundle(t, filepath.Join(src, "TokenMetrics.app"), "new")
	return apps, src, target
}

type steps struct{ order []string }

func (s *steps) installer(rename renameFunc, verify func(string) error) installer {
	return installer{
		rename: rename,
		clearQuarantine: func(bundle string) error {
			s.order = append(s.order, "quarantine")
			return nil
		},
		verifySignature: func(bundle string) error {
			s.order = append(s.order, "codesign")
			if verify != nil {
				return verify(bundle)
			}
			return nil
		},
	}
}

func TestInstallBundle(t *testing.T) {
	apps, src, target := darwinFixture(t)
	s := &steps{}

	if err := s.installer(os.Rename, nil).install(src, target); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(target, "Contents", "MacOS", "tokenmetrics")); got != "new" {
		t.Errorf("installed bundle = %q, want new", got)
	}
	if got := readFile(t, filepath.Join(target+oldSuffix, "Contents", "Info.plist")); got != "old" {
		t.Errorf("backup = %q, want old", got)
	}
	if link, err := os.Readlink(filepath.Join(target, "Contents", "Current")); err != nil || link != "MacOS" {
		t.Errorf("symlink = %q (%v), want it preserved", link, err)
	}
	info, _ := os.Stat(filepath.Join(target, "Contents", "MacOS", "tokenmetrics"))
	if info.Mode().Perm() != 0o755 {
		t.Errorf("executable mode = %v", info.Mode().Perm())
	}
	if strings.Join(s.order, ",") != "codesign,quarantine" {
		t.Errorf("steps = %v, want codesign then quarantine", s.order)
	}
	if got := strings.Join(names(t, apps), ","); got != "TokenMetrics.app,TokenMetrics.app.old" {
		t.Errorf("entries = %s: staging directory left behind?", got)
	}

	if err := CleanupOld(target); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(names(t, apps), ","); got != "TokenMetrics.app" {
		t.Errorf("after cleanup: %s", got)
	}
}

func TestInstallBundleSignatureFailureChangesNothing(t *testing.T) {
	apps, src, target := darwinFixture(t)
	s := &steps{}
	in := s.installer(os.Rename, func(string) error { return ErrSignature })

	err := in.install(src, target)
	if !errors.Is(err, ErrSignature) {
		t.Fatalf("err = %v, want ErrSignature", err)
	}
	if got := readFile(t, filepath.Join(target, "Contents", "Info.plist")); got != "old" {
		t.Errorf("installed bundle = %q, want the original", got)
	}
	if got := strings.Join(names(t, apps), ","); got != "TokenMetrics.app" {
		t.Errorf("entries = %s, want only the original", got)
	}
}

func TestInstallBundleRollsBackWhenSecondRenameFails(t *testing.T) {
	apps, src, target := darwinFixture(t)
	var calls []string
	s := &steps{}

	err := s.installer(failingRename(2, &calls), nil).install(src, target)
	if err == nil {
		t.Fatal("want an error")
	}
	if got := readFile(t, filepath.Join(target, "Contents", "Info.plist")); got != "old" {
		t.Errorf("installed bundle = %q, want the original", got)
	}
	if got := strings.Join(names(t, apps), ","); got != "TokenMetrics.app" {
		t.Errorf("entries = %s, want only the original", got)
	}
}

func TestInstallBundleRejectsBadInput(t *testing.T) {
	_, src, target := darwinFixture(t)
	in := (&steps{}).installer(os.Rename, nil)

	empty := t.TempDir()
	if err := in.install(empty, target); !errors.Is(err, ErrNoPayload) {
		t.Errorf("no bundle: err = %v, want ErrNoPayload", err)
	}
	// A file named like a bundle is not one.
	writeFile(t, filepath.Join(empty, "TokenMetrics.app"), "file", 0o644)
	if err := in.install(empty, target); !errors.Is(err, ErrNoPayload) {
		t.Errorf("file as bundle: err = %v, want ErrNoPayload", err)
	}
	// Two unrelated bundles and none named like the target is ambiguous.
	amb := t.TempDir()
	fakeBundle(t, filepath.Join(amb, "A.app"), "a")
	fakeBundle(t, filepath.Join(amb, "B.app"), "b")
	if err := in.install(amb, target); !errors.Is(err, ErrNoPayload) {
		t.Errorf("ambiguous: err = %v, want ErrNoPayload", err)
	}
	if err := in.install(src, filepath.Join(t.TempDir(), "Gone.app")); !errors.Is(err, ErrNotInstallable) {
		t.Errorf("missing target: err = %v, want ErrNotInstallable", err)
	}
}

func TestInstallBundlePicksRenamedBundleWhenUnambiguous(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "Apps", "Renamed.app")
	fakeBundle(t, target, "old")
	src := filepath.Join(dir, "src")
	fakeBundle(t, filepath.Join(src, "TokenMetrics.app"), "new")

	if err := (&steps{}).installer(os.Rename, nil).install(src, target); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(target, "Contents", "Info.plist")); got != "new" {
		t.Errorf("installed bundle = %q, want new (the bundle keeps the user's name)", got)
	}
}

// TestRealCodesign signs a throw-away bundle built from a system binary with
// an ad-hoc identity, then proves runCodesign accepts it and rejects it once
// a file inside has been tampered with.
func TestRealCodesign(t *testing.T) {
	if testing.Short() {
		t.Skip("-short")
	}
	if _, err := exec.LookPath("codesign"); err != nil {
		t.Skip("codesign not in PATH")
	}
	bundle := filepath.Join(t.TempDir(), "Probe.app")
	macOS := filepath.Join(bundle, "Contents", "MacOS")
	if err := os.MkdirAll(macOS, 0o755); err != nil {
		t.Fatal(err)
	}
	truePath, err := os.ReadFile("/usr/bin/true")
	if err != nil {
		t.Skip("no /usr/bin/true to copy")
	}
	writeFile(t, filepath.Join(macOS, "probe"), string(truePath), 0o755)
	writeFile(t, filepath.Join(bundle, "Contents", "Info.plist"), `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>CFBundleExecutable</key><string>probe</string>
<key>CFBundleIdentifier</key><string>test.tokenmetrics.probe</string>
<key>CFBundlePackageType</key><string>APPL</string>
</dict></plist>
`, 0o644)
	writeFile(t, filepath.Join(bundle, "Contents", "Resources", "data.txt"), "payload", 0o644)
	if out, err := exec.Command("codesign", "--force", "--deep", "--sign", "-", bundle).CombinedOutput(); err != nil {
		t.Skipf("cannot create an ad-hoc signature here: %v: %s", err, out)
	}

	if err := runCodesign(bundle); err != nil {
		t.Fatalf("a freshly signed bundle must verify: %v", err)
	}

	// Copying through copyTree (what install does) must keep it valid.
	copied := filepath.Join(t.TempDir(), "Probe.app")
	if err := copyTree(bundle, copied); err != nil {
		t.Fatal(err)
	}
	if err := runCodesign(copied); err != nil {
		t.Fatalf("a copied bundle must verify: %v", err)
	}

	writeFile(t, filepath.Join(copied, "Contents", "Resources", "data.txt"), "tampered", 0o644)
	if err := runCodesign(copied); !errors.Is(err, ErrSignature) {
		t.Fatalf("a tampered bundle: err = %v, want ErrSignature", err)
	}
}
