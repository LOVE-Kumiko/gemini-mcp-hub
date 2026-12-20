//go:build !windows

package media

import (
	"errors"
	"os"
	"os/exec"
)

func hideCmdWindow(_ *exec.Cmd) {}

func OpenLocalFile(_ string, _ bool) error {
	return errors.New("local desktop open is only supported on Windows")
}

func TrashLocalFile(path string) error {
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}
