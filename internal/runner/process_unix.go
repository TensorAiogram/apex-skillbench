//go:build unix

package runner

import (
	"errors"
	"os/exec"
	"syscall"
)

// configureCommandProcessGroup places the child in a new process group so the
// whole group can be terminated on timeout or cancellation.
func configureCommandProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// terminateCommandProcessTree kills the child and all processes in its process
// group. Descendants that deliberately create a new process group or session
// are outside this guarantee.
func terminateCommandProcessTree(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return nil
	}
	pid := cmd.Process.Pid
	err := syscall.Kill(-pid, syscall.SIGKILL)
	if err == nil || errors.Is(err, syscall.ESRCH) {
		if err == nil {
			return nil
		}
		return cmd.Process.Kill()
	}
	return err
}
