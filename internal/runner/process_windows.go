//go:build windows

package runner

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
)

const createNewProcessGroup = 0x00000200

// configureCommandProcessGroup starts the child in a new process group.
func configureCommandProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNewProcessGroup}
}

// terminateCommandProcessTree asks taskkill to terminate the process tree.
// If taskkill is unavailable or fails, it falls back to killing the direct
// child process.
func terminateCommandProcessTree(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return nil
	}
	taskkill := "taskkill.exe"
	if root := os.Getenv("SystemRoot"); root != "" {
		candidate := filepath.Join(root, "System32", "taskkill.exe")
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			taskkill = candidate
		}
	}
	kill := exec.Command(taskkill, "/T", "/F", "/PID", strconv.Itoa(cmd.Process.Pid))
	if err := kill.Run(); err != nil {
		return cmd.Process.Kill()
	}
	return nil
}
