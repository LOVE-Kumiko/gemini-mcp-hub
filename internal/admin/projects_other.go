//go:build !windows

package admin

import (
	"context"
	"errors"
	"os/exec"
)

func pickFolderNative(_ context.Context) (string, error) {
	return "", errors.New("folder picker is only supported on Windows")
}

func hideAdminCmd(_ *exec.Cmd) {}
