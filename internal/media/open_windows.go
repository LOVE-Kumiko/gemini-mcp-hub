//go:build windows

package media

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

var (
	modUser32                       = syscall.NewLazyDLL("user32.dll")
	modShell32                      = syscall.NewLazyDLL("shell32.dll")
	modOle32                        = syscall.NewLazyDLL("ole32.dll")
	modKernel32                     = syscall.NewLazyDLL("kernel32.dll")
	procAllowSetForegroundWindow    = modUser32.NewProc("AllowSetForegroundWindow")
	procGetForegroundWindow         = modUser32.NewProc("GetForegroundWindow")
	procGetWindowThreadProcessId    = modUser32.NewProc("GetWindowThreadProcessId")
	procAttachThreadInput           = modUser32.NewProc("AttachThreadInput")
	procSetForegroundWindow         = modUser32.NewProc("SetForegroundWindow")
	procBringWindowToTop            = modUser32.NewProc("BringWindowToTop")
	procShowWindow                  = modUser32.NewProc("ShowWindow")
	procIsIconic                    = modUser32.NewProc("IsIconic")
	procEnumWindows                 = modUser32.NewProc("EnumWindows")
	procGetClassNameW               = modUser32.NewProc("GetClassNameW")
	procGetWindowTextW              = modUser32.NewProc("GetWindowTextW")
	procIsWindowVisible             = modUser32.NewProc("IsWindowVisible")
	procGetCurrentThreadId          = modKernel32.NewProc("GetCurrentThreadId")
	procCoInitializeEx              = modOle32.NewProc("CoInitializeEx")
	procCoUninitialize              = modOle32.NewProc("CoUninitialize")
	procILCreateFromPathW           = modShell32.NewProc("ILCreateFromPathW")
	procILFree                      = modShell32.NewProc("ILFree")
	procSHOpenFolderAndSelectItems  = modShell32.NewProc("SHOpenFolderAndSelectItems")
	procShellExecuteW               = modShell32.NewProc("ShellExecuteW")
	procSHFileOperationW            = modShell32.NewProc("SHFileOperationW")
)

const (
	asfwAny                = ^uintptr(0)
	coinitApartmentThread  = 0x2
	swShowNormal           = 1
	swRestore              = 9
	foDelete               = 0x0003
	fofSilent              = 0x0004
	fofNoConfirmation      = 0x0010
	fofAllowUndo           = 0x0040
	fofNoErrorUI           = 0x0400
)

type shFileOpStructW struct {
	hwnd                  uintptr
	wFunc                 uint32
	pFrom                 *uint16
	pTo                   *uint16
	fFlags                uint16
	fAnyOperationsAborted int32
	hNameMappings         uintptr
	lpszProgressTitle     *uint16
}

func hideCmdWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
}

func forceForegroundWindow(hwnd uintptr) {
	if hwnd == 0 {
		return
	}
	if iconic, _, _ := procIsIconic.Call(hwnd); iconic != 0 {
		procShowWindow.Call(hwnd, swRestore)
	}
	fg, _, _ := procGetForegroundWindow.Call()
	curTid, _, _ := procGetCurrentThreadId.Call()
	var fgTid uintptr
	if fg != 0 {
		fgTid, _, _ = procGetWindowThreadProcessId.Call(fg, 0)
	}
	targetTid, _, _ := procGetWindowThreadProcessId.Call(hwnd, 0)
	if fgTid != 0 && fgTid != curTid {
		procAttachThreadInput.Call(curTid, fgTid, 1)
		defer procAttachThreadInput.Call(curTid, fgTid, 0)
	}
	if targetTid != 0 && targetTid != curTid {
		procAttachThreadInput.Call(curTid, targetTid, 1)
		defer procAttachThreadInput.Call(curTid, targetTid, 0)
	}
	procAllowSetForegroundWindow.Call(asfwAny)
	procBringWindowToTop.Call(hwnd)
	procSetForegroundWindow.Call(hwnd)
}

func findExplorerWindow(folderName string) uintptr {
	want := strings.ToLower(strings.TrimSpace(folderName))
	var exact, fallback uintptr
	cb := syscall.NewCallback(func(hwnd uintptr, _ uintptr) uintptr {
		vis, _, _ := procIsWindowVisible.Call(hwnd)
		if vis == 0 {
			return 1
		}
		var clsBuf [128]uint16
		n, _, _ := procGetClassNameW.Call(hwnd, uintptr(unsafe.Pointer(&clsBuf[0])), uintptr(len(clsBuf)))
		if n == 0 || syscall.UTF16ToString(clsBuf[:n]) != "CabinetWClass" {
			return 1
		}
		if fallback == 0 {
			fallback = hwnd
		}
		var titleBuf [512]uint16
		tn, _, _ := procGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&titleBuf[0])), uintptr(len(titleBuf)))
		if tn > 0 && want != "" {
			title := strings.ToLower(syscall.UTF16ToString(titleBuf[:tn]))
			if strings.Contains(title, want) {
				exact = hwnd
				return 0
			}
		}
		return 1
	})
	procEnumWindows.Call(cb, 0)
	if exact != 0 {
		return exact
	}
	return fallback
}

func OpenLocalFile(path string, revealInFolder bool) error {
	cleanPath := filepath.Clean(path)
	procAllowSetForegroundWindow.Call(asfwAny)

	if revealInFolder {
		folderName := filepath.Base(filepath.Dir(cleanPath))
		if fi, err := os.Stat(cleanPath); err == nil && fi.IsDir() {
			folderName = filepath.Base(cleanPath)
		}

		// Use Windows Shell's official SHOpenFolderAndSelectItems so existing Explorer windows
		// are reused and brought forward cleanly with the exact file highlighted.
		go func(target, dirBase string) {
			runtime.LockOSThread()
			defer runtime.UnlockOSThread()

			hr, _, _ := procCoInitializeEx.Call(0, coinitApartmentThread)
			if hr == 0 || hr == 1 {
				defer procCoUninitialize.Call()
			}

			opened := false
			if p, err := syscall.UTF16PtrFromString(target); err == nil {
				pidl, _, _ := procILCreateFromPathW.Call(uintptr(unsafe.Pointer(p)))
				if pidl != 0 {
					defer procILFree.Call(pidl)
					r, _, _ := procSHOpenFolderAndSelectItems.Call(pidl, 0, 0, 0)
					if r == 0 {
						opened = true
					}
				}
			}
			if !opened {
				_ = exec.Command("explorer.exe", "/select,"+target).Start()
			}
			// Wait briefly for Explorer window creation/activation, then bring it to foreground.
			for i := 0; i < 8; i++ {
				time.Sleep(120 * time.Millisecond)
				if hwnd := findExplorerWindow(dirBase); hwnd != 0 {
					forceForegroundWindow(hwnd)
					break
				}
			}
		}(cleanPath, folderName)
		return nil
	}

	verb, err := syscall.UTF16PtrFromString("open")
	if err != nil {
		return err
	}
	filePtr, err := syscall.UTF16PtrFromString(cleanPath)
	if err != nil {
		return err
	}
	dirPtr, _ := syscall.UTF16PtrFromString(filepath.Dir(cleanPath))
	ret, _, _ := procShellExecuteW.Call(
		0,
		uintptr(unsafe.Pointer(verb)),
		uintptr(unsafe.Pointer(filePtr)),
		0,
		uintptr(unsafe.Pointer(dirPtr)),
		swShowNormal,
	)
	if ret <= 32 {
		cmd := exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", cleanPath)
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
		return cmd.Start()
	}
	return nil
}

// TrashLocalFile safely moves a local file into the Windows Recycle Bin.
func TrashLocalFile(path string) error {
	cleanPath := filepath.Clean(path)
	if _, err := os.Stat(cleanPath); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	u16, err := syscall.UTF16FromString(cleanPath)
	if err != nil {
		return err
	}
	// SHFileOperationW requires a double-null-terminated string list.
	u16 = append(u16, 0)

	op := shFileOpStructW{
		wFunc:  foDelete,
		pFrom:  &u16[0],
		fFlags: fofAllowUndo | fofNoConfirmation | fofSilent | fofNoErrorUI,
	}
	ret, _, _ := procSHFileOperationW.Call(uintptr(unsafe.Pointer(&op)))
	if ret != 0 || op.fAnyOperationsAborted != 0 {
		return fmt.Errorf("recycle bin delete failed (code=%d)", ret)
	}
	return nil
}
