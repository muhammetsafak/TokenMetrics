//go:build !windows

package update

import (
	"os/exec"
	"syscall"
)

// detach puts the child in its own session so it survives the parent and the
// terminal it was started from.
func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}
