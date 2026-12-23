package handlers

import (
	"os/exec"
	"syscall"
)

func prepareDownloaderProcess(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	sessionCommand(cmd)
	tikTokStreamCommand(cmd)
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		return
	}
	cmd.SysProcAttr.Setpgid = true
}

func killDownloaderProcess(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil {
		_ = cmd.Process.Kill()
	}
}
