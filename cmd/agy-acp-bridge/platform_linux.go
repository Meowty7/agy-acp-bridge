//go:build linux

package main

import (
	"os"
	"os/exec"
	"syscall"
)

func setChildProcAttr(cmd *exec.Cmd) {
	// own process group, so stopping it takes its MCP servers along; Pdeathsig covers the
	// proxy being killed outright
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
}

func startChild(cmd *exec.Cmd) (func(), error) {
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	pid := cmd.Process.Pid
	return func() { killChildGroup(pid) }, nil
}

func termChildGroup(pid int) {
	syscall.Kill(-pid, syscall.SIGTERM)
}

func killChildGroup(pid int) {
	syscall.Kill(-pid, syscall.SIGKILL)
}

func openReadOnlyNoFollow(p string) (*os.File, error) {
	return os.OpenFile(p, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
}

func isPrivatePath(_ string, mode os.FileMode) bool {
	return mode.Perm()&0o077 == 0
}
