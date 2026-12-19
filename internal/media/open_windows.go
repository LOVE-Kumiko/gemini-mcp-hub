//go:build windows

package media

import (
	"os/exec"
	"syscall"
)

func hideCmdWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
}

func OpenLocalFile(path string, revealInFolder bool) error {
	var cmd *exec.Cmd
	if revealInFolder {
		cmd = exec.Command("explorer.exe", "/select,"+path)
	} else {
		cmd = exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", path)
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	}
	return cmd.Start()
}
