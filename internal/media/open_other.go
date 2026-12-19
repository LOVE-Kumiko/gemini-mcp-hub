//go:build !windows

package media

import (
	"errors"
	"os/exec"
)

func hideCmdWindow(_ *exec.Cmd) {}

func OpenLocalFile(_ string, _ bool) error {
	return errors.New("local desktop open is only supported on Windows")
}
