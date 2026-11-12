package update

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

// startFunc starts a detached process and returns without waiting for it.
type startFunc func(name string, args ...string) error

// Restart starts the (updated) application at target (an absolute path, as
// ResolveTarget returns it) as a new, detached
// process: "open -n" on macOS, the executable itself elsewhere. It does not
// wait for it and does not stop the current process; the caller shuts down
// normally afterwards.
//
// The application holds a single-instance lock, so the new process only
// survives once the current one has released it. Call Restart as late as the
// shutdown allows, or accept that a too early start hands over to the
// running instance and exits.
func Restart(target string) error {
	return restartWith(target, startDetached)
}

// startDetached launches the process in its own session / process group and
// releases it, so it outlives this process.
func startDetached(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = nil, nil, nil
	detach(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

func restartWith(target string, start startFunc) error {
	// An absolute path is what was checked with Stat and what gets executed:
	// a bare name would be looked up in PATH (and the working directory on
	// Windows), and "-x" would be read as an option by "open".
	if !filepath.IsAbs(target) {
		return fmt.Errorf("update: restart: target must be an absolute path, got %q", target)
	}
	if _, err := os.Stat(target); err != nil {
		return fmt.Errorf("update: restart: %w", err)
	}
	name, args := restartCommand(target)
	if err := start(name, args...); err != nil {
		return fmt.Errorf("update: restart %s: %w", target, err)
	}
	return nil
}
