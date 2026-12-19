//go:build !windows

package admin

import "errors"

func IsAutostartEnabled() bool { return false }

func SetAutostart(enable bool) error {
	return errors.New("autostart toggle is only supported on Windows")
}

func OpenBrowser(url string) {}
