//go:build !unix && !windows

package agent

import "os/exec"

func configureProcessGroup(_ *exec.Cmd) {}

func terminateProcessTree(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return nil
	}
	return cmd.Process.Kill()
}
