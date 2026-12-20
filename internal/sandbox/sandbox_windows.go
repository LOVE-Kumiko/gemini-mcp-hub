//go:build windows

package sandbox

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"gemini-mcp-hub/internal/logger"
)

const DesktopName = "GeminiSandbox"
const FullDesktopName = `WinSta0\` + DesktopName

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	gdi32    = syscall.NewLazyDLL("gdi32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")

	procCreateDesktopW           = user32.NewProc("CreateDesktopW")
	procCloseDesktop             = user32.NewProc("CloseDesktop")
	procSetThreadDesktop         = user32.NewProc("SetThreadDesktop")
	procGetThreadDesktop         = user32.NewProc("GetThreadDesktop")
	procEnumDesktopWindows       = user32.NewProc("EnumDesktopWindows")
	procEnumChildWindows         = user32.NewProc("EnumChildWindows")
	procIsWindowVisible          = user32.NewProc("IsWindowVisible")
	procIsWindowEnabled          = user32.NewProc("IsWindowEnabled")
	procGetWindowTextW           = user32.NewProc("GetWindowTextW")
	procGetWindowTextLengthW     = user32.NewProc("GetWindowTextLengthW")
	procGetClassNameW            = user32.NewProc("GetClassNameW")
	procGetWindowRect            = user32.NewProc("GetWindowRect")
	procGetWindowThreadProcessId = user32.NewProc("GetWindowThreadProcessId")
	procScreenToClient           = user32.NewProc("ScreenToClient")
	procPrintWindow              = user32.NewProc("PrintWindow")
	procGetDC                    = user32.NewProc("GetDC")
	procReleaseDC                = user32.NewProc("ReleaseDC")
	procPostMessageW             = user32.NewProc("PostMessageW")
	procSendMessageW             = user32.NewProc("SendMessageW")
	procSendMessageTimeoutW      = user32.NewProc("SendMessageTimeoutW")
	procSetWindowPos             = user32.NewProc("SetWindowPos")

	procCreateCompatibleDC     = gdi32.NewProc("CreateCompatibleDC")
	procCreateCompatibleBitmap = gdi32.NewProc("CreateCompatibleBitmap")
	procSelectObject           = gdi32.NewProc("SelectObject")
	procGetDIBits              = gdi32.NewProc("GetDIBits")
	procDeleteObject           = gdi32.NewProc("DeleteObject")
	procDeleteDC               = gdi32.NewProc("DeleteDC")

	procGetCurrentThreadId     = kernel32.NewProc("GetCurrentThreadId")
	procCreateProcessW         = kernel32.NewProc("CreateProcessW")
	procOpenProcess            = kernel32.NewProc("OpenProcess")
	procQueryFullProcessImageW = kernel32.NewProc("QueryFullProcessImageNameW")
	procWaitForSingleObject    = kernel32.NewProc("WaitForSingleObject")
	procCloseHandle            = kernel32.NewProc("CloseHandle")
)

type rect struct {
	Left, Top, Right, Bottom int32
}

type point struct {
	X, Y int32
}

type bitmapInfoHeader struct {
	BiSize          uint32
	BiWidth         int32
	BiHeight        int32
	BiPlanes        uint16
	BiBitCount      uint16
	BiCompression   uint32
	BiSizeImage     uint32
	BiXPelsPerMeter int32
	BiYPelsPerMeter int32
	BiClrUsed       uint32
	BiClrImportant  uint32
}

type startupInfoW struct {
	Cb            uint32
	Reserved      *uint16
	Desktop       *uint16
	Title         *uint16
	X, Y          uint32
	XSize, YSize  uint32
	XCountChars   uint32
	YCountChars   uint32
	FillAttribute uint32
	Flags         uint32
	ShowWindow    uint16
	CbReserved2   uint16
	LpReserved2   *byte
	StdInput      syscall.Handle
	StdOutput     syscall.Handle
	StdError      syscall.Handle
}

type processInfo struct {
	Process   syscall.Handle
	Thread    syscall.Handle
	ProcessId uint32
	ThreadId  uint32
}

type WindowInfo struct {
	HWND    uintptr `json:"hwnd"`
	Title   string  `json:"title"`
	Process string  `json:"process"`
	PID     uint32  `json:"pid"`
	X       int32   `json:"x"`
	Y       int32   `json:"y"`
	Width   int32   `json:"width"`
	Height  int32   `json:"height"`
	ZOrder  int     `json:"z_order"`
}

type ControlInfo struct {
	ChildHWND uintptr `json:"child_hwnd"`
	Class     string  `json:"class"`
	Role      string  `json:"role"`
	Text      string  `json:"text"`
	X         int32   `json:"x"`
	Y         int32   `json:"y"`
	Width     int32   `json:"width"`
	Height    int32   `json:"height"`
	CX        int32   `json:"cx"`
	CY        int32   `json:"cy"`
	Enabled   bool    `json:"enabled"`
}

type trackedProc struct {
	PID     uint32 `json:"pid"`
	Command string `json:"command"`
	Started string `json:"started"`
}

type workItem struct {
	fn   func() error
	done chan error
}

// Manager owns an OS-kernel-isolated hidden Windows Desktop (WinSta0\GeminiSandbox).
// Processes launched here never appear on the user's Default monitor/taskbar and can never
// steal foreground focus, move the physical cursor, or overwrite the user's keyboard input.
type Manager struct {
	log *logger.Logger

	mu      sync.Mutex
	active  bool
	hDesk   uintptr
	workCh  chan workItem
	stopCh  chan struct{}
	stopped chan struct{}
	procs   map[uint32]trackedProc
}

func New(log *logger.Logger) *Manager {
	return &Manager{
		log:   log,
		procs: make(map[uint32]trackedProc),
	}
}

func (m *Manager) EnsureStarted() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.active {
		return nil
	}
	namePtr, err := syscall.UTF16PtrFromString(DesktopName)
	if err != nil {
		return err
	}
	const genericAll = 0x10000000
	hDesk, _, callErr := procCreateDesktopW.Call(uintptr(unsafe.Pointer(namePtr)), 0, 0, 0, genericAll, 0)
	if hDesk == 0 {
		return fmt.Errorf("CreateDesktopW(%s) failed: %v", DesktopName, callErr)
	}

	workCh := make(chan workItem, 32)
	stopCh := make(chan struct{})
	stopped := make(chan struct{})
	readyCh := make(chan error, 1)

	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		defer close(stopped)

		tid, _, _ := procGetCurrentThreadId.Call()
		origDesk, _, _ := procGetThreadDesktop.Call(tid)
		r, _, setErr := procSetThreadDesktop.Call(hDesk)
		if r == 0 {
			readyCh <- fmt.Errorf("SetThreadDesktop failed: %v", setErr)
			return
		}
		readyCh <- nil
		defer func() {
			if origDesk != 0 {
				_, _, _ = procSetThreadDesktop.Call(origDesk)
			}
			_, _, _ = procCloseDesktop.Call(hDesk)
		}()

		for {
			select {
			case <-stopCh:
				return
			case item := <-workCh:
				item.done <- item.fn()
			}
		}
	}()

	if err := <-readyCh; err != nil {
		_, _, _ = procCloseDesktop.Call(hDesk)
		return err
	}

	m.active = true
	m.hDesk = hDesk
	m.workCh = workCh
	m.stopCh = stopCh
	m.stopped = stopped
	if m.log != nil {
		m.log.Info("sandbox", "Created OS-kernel isolated virtual desktop", map[string]any{"desktop": FullDesktopName})
	}
	return nil
}

func (m *Manager) doOnDesktop(fn func() error) error {
	if err := m.EnsureStarted(); err != nil {
		return err
	}
	m.mu.Lock()
	ch := m.workCh
	stop := m.stopCh
	m.mu.Unlock()
	if ch == nil {
		return errors.New("sandbox desktop is not active")
	}
	done := make(chan error, 1)
	select {
	case ch <- workItem{fn: fn, done: done}:
	case <-stop:
		return errors.New("sandbox desktop closed")
	}
	return <-done
}

func (m *Manager) Close() {
	m.CloseAll()
	m.mu.Lock()
	if !m.active {
		m.mu.Unlock()
		return
	}
	stopCh := m.stopCh
	stopped := m.stopped
	m.active = false
	m.workCh = nil
	m.hDesk = 0
	m.mu.Unlock()

	close(stopCh)
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
	}
}

func (m *Manager) Status() map[string]any {
	m.mu.Lock()
	active := m.active
	procs := make([]trackedProc, 0, len(m.procs))
	for _, p := range m.procs {
		procs = append(procs, p)
	}
	m.mu.Unlock()

	var wins []WindowInfo
	if active {
		wins, _ = m.ListWindows("")
	} else {
		wins = []WindowInfo{}
	}
	return map[string]any{
		"supported":    true,
		"active":       active,
		"desktopName":  FullDesktopName,
		"processCount": len(procs),
		"windowCount":  len(wins),
		"processes":    procs,
		"windows":      wins,
	}
}

func escapeWinArg(arg string) string {
	return syscall.EscapeArg(arg)
}

func (m *Manager) Launch(bin string, args []string, cwd string, waitMs int) (uint32, []WindowInfo, error) {
	if err := m.EnsureStarted(); err != nil {
		return 0, nil, err
	}
	resolvedBin := bin
	if !filepath.IsAbs(resolvedBin) {
		if found, err := exec.LookPath(resolvedBin); err == nil {
			resolvedBin = found
		}
	}
	parts := make([]string, 0, len(args)+1)
	parts = append(parts, escapeWinArg(resolvedBin))
	for _, a := range args {
		parts = append(parts, escapeWinArg(a))
	}
	cmdLine := strings.Join(parts, " ")
	cmdPtr, err := syscall.UTF16PtrFromString(cmdLine)
	if err != nil {
		return 0, nil, err
	}
	deskPtr, err := syscall.UTF16PtrFromString(FullDesktopName)
	if err != nil {
		return 0, nil, err
	}
	var cwdPtr *uint16
	if strings.TrimSpace(cwd) != "" {
		cwdPtr, _ = syscall.UTF16PtrFromString(cwd)
	}

	const startfUseShowWindow = 0x00000001
	const swShowNormal = 1
	si := startupInfoW{
		Cb:         uint32(unsafe.Sizeof(startupInfoW{})),
		Desktop:    deskPtr,
		Flags:      startfUseShowWindow,
		ShowWindow: swShowNormal,
	}
	var pi processInfo
	// Hide console wrapper if launching powershell/python script, while allowing GUI children to show on GeminiSandbox
	var creationFlags uint32
	baseLow := strings.ToLower(filepath.Base(resolvedBin))
	if baseLow == "powershell.exe" || baseLow == "cmd.exe" || baseLow == "python.exe" {
		creationFlags = 0x08000000 // CREATE_NO_WINDOW
	}

	r, _, callErr := procCreateProcessW.Call(
		0,
		uintptr(unsafe.Pointer(cmdPtr)),
		0, 0, 0,
		uintptr(creationFlags),
		0,
		uintptr(unsafe.Pointer(cwdPtr)),
		uintptr(unsafe.Pointer(&si)),
		uintptr(unsafe.Pointer(&pi)),
	)
	if r == 0 {
		return 0, nil, fmt.Errorf("CreateProcessW in sandbox failed: %v", callErr)
	}
	_, _, _ = procCloseHandle.Call(uintptr(pi.Thread))
	pid := pi.ProcessId

	m.mu.Lock()
	m.procs[pid] = trackedProc{
		PID:     pid,
		Command: filepath.Base(resolvedBin),
		Started: time.Now().Format("15:04:05"),
	}
	m.mu.Unlock()

	go func(h syscall.Handle, p uint32) {
		const infinite = 0xFFFFFFFF
		_, _, _ = procWaitForSingleObject.Call(uintptr(h), infinite)
		_, _, _ = procCloseHandle.Call(uintptr(h))
		m.mu.Lock()
		delete(m.procs, p)
		m.mu.Unlock()
	}(pi.Process, pid)

	if m.log != nil {
		m.log.Info("sandbox", "Launched process inside isolated sandbox desktop", map[string]any{
			"pid":     pid,
			"command": filepath.Base(resolvedBin),
		})
	}

	if waitMs <= 0 {
		waitMs = 1500
	}
	if waitMs > 8000 {
		waitMs = 8000
	}
	deadline := time.Now().Add(time.Duration(waitMs) * time.Millisecond)
	var wins []WindowInfo
	for {
		wins, _ = m.ListWindows("")
		found := false
		for _, w := range wins {
			if w.PID == pid {
				found = true
				break
			}
		}
		if found || time.Now().After(deadline) {
			break
		}
		time.Sleep(180 * time.Millisecond)
	}
	return pid, wins, nil
}

func (m *Manager) LaunchChrome(chromeBin, profileDir string, debugPort int, startURL string) (uint32, error) {
	if strings.TrimSpace(startURL) == "" {
		startURL = "about:blank"
	}
	_ = os.MkdirAll(profileDir, 0o755)
	args := []string{
		fmt.Sprintf("--remote-debugging-port=%d", debugPort),
		"--user-data-dir=" + profileDir,
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-backgrounding-occluded-windows",
		"--disable-renderer-backgrounding",
		"--disable-background-timer-throttling",
		"--disable-features=CalculateNativeWinOcclusion",
		"--window-size=1280,820",
		"--window-position=40,40",
		startURL,
	}
	pid, _, err := m.Launch(chromeBin, args, filepath.Dir(profileDir), 600)
	return pid, err
}

func getProcName(pid uint32) string {
	const processQueryLimitedInfo = 0x1000
	h, _, _ := procOpenProcess.Call(processQueryLimitedInfo, 0, uintptr(pid))
	if h == 0 {
		return ""
	}
	defer procCloseHandle.Call(h)
	buf := make([]uint16, 512)
	size := uint32(len(buf))
	r, _, _ := procQueryFullProcessImageW.Call(h, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)))
	if r == 0 {
		return ""
	}
	return filepath.Base(syscall.UTF16ToString(buf[:size]))
}

func getWindowText(hwnd uintptr) string {
	// First try fast non-blocking SendMessageTimeoutW(WM_GETTEXT) so cross-process Edit controls are read accurately too.
	const (
		wmGetText       = 0x000D
		wmGetTextLength = 0x000E
		smtoAbortIfHung = 0x0002
	)
	var textLen uintptr
	r, _, _ := procSendMessageTimeoutW.Call(hwnd, wmGetTextLength, 0, 0, smtoAbortIfHung, 350, uintptr(unsafe.Pointer(&textLen)))
	if r != 0 && textLen > 0 {
		if textLen > 2048 {
			textLen = 2048
		}
		buf := make([]uint16, textLen+1)
		var copied uintptr
		r2, _, _ := procSendMessageTimeoutW.Call(hwnd, wmGetText, textLen+1, uintptr(unsafe.Pointer(&buf[0])), smtoAbortIfHung, 350, uintptr(unsafe.Pointer(&copied)))
		if r2 != 0 {
			return syscall.UTF16ToString(buf)
		}
	}
	l, _, _ := procGetWindowTextLengthW.Call(hwnd)
	if l == 0 {
		return ""
	}
	if l > 2048 {
		l = 2048
	}
	buf := make([]uint16, l+1)
	_, _, _ = procGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), l+1)
	return syscall.UTF16ToString(buf)
}

func getClassName(hwnd uintptr) string {
	buf := make([]uint16, 128)
	n, _, _ := procGetClassNameW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), 128)
	if n == 0 {
		return ""
	}
	return syscall.UTF16ToString(buf[:n])
}

func inferRoleFromClass(cls string) string {
	low := strings.ToLower(cls)
	switch {
	case strings.Contains(low, "button"):
		return "button"
	case strings.Contains(low, "edit") || strings.Contains(low, "richedit"):
		return "edit"
	case strings.Contains(low, "combobox"):
		return "combobox"
	case strings.Contains(low, "listbox"):
		return "listbox"
	case strings.Contains(low, "static"):
		return "label"
	case strings.Contains(low, "systabcontrol"):
		return "tab"
	case strings.Contains(low, "chrome_renderwidget"):
		return "webview"
	default:
		return "control"
	}
}

func (m *Manager) ListWindows(filter string) ([]WindowInfo, error) {
	needle := strings.ToLower(strings.TrimSpace(filter))
	wins := make([]WindowInfo, 0)
	err := m.doOnDesktop(func() error {
		zOrder := 0
		cb := syscall.NewCallback(func(hwnd uintptr, _ uintptr) uintptr {
			vis, _, _ := procIsWindowVisible.Call(hwnd)
			if vis == 0 {
				return 1
			}
			title := getWindowText(hwnd)
			if strings.TrimSpace(title) == "" {
				return 1
			}
			var rc rect
			_, _, _ = procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&rc)))
			w := rc.Right - rc.Left
			h := rc.Bottom - rc.Top
			if w <= 1 || h <= 1 {
				return 1
			}
			curZ := zOrder
			zOrder++
			var pid uint32
			_, _, _ = procGetWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
			procName := getProcName(pid)
			if needle != "" && !strings.Contains(strings.ToLower(title), needle) && !strings.Contains(strings.ToLower(procName), needle) {
				return 1
			}
			wins = append(wins, WindowInfo{
				HWND:    hwnd,
				Title:   title,
				Process: procName,
				PID:     pid,
				X:       rc.Left,
				Y:       rc.Top,
				Width:   w,
				Height:  h,
				ZOrder:  curZ,
			})
			return 1
		})
		_, _, _ = procEnumDesktopWindows.Call(m.hDesk, cb, 0)
		return nil
	})
	return wins, err
}

func (m *Manager) InspectControls(hwnd uintptr) ([]ControlInfo, error) {
	if hwnd == 0 {
		return nil, errors.New("hwnd is required")
	}
	controls := make([]ControlInfo, 0)
	err := m.doOnDesktop(func() error {
		cb := syscall.NewCallback(func(ch uintptr, _ uintptr) uintptr {
			vis, _, _ := procIsWindowVisible.Call(ch)
			if vis == 0 {
				return 1
			}
			var rc rect
			_, _, _ = procGetWindowRect.Call(ch, uintptr(unsafe.Pointer(&rc)))
			w := rc.Right - rc.Left
			h := rc.Bottom - rc.Top
			if w <= 1 || h <= 1 {
				return 1
			}
			cls := getClassName(ch)
			txt := getWindowText(ch)
			en, _, _ := procIsWindowEnabled.Call(ch)
			controls = append(controls, ControlInfo{
				ChildHWND: ch,
				Class:     cls,
				Role:      inferRoleFromClass(cls),
				Text:      txt,
				X:         rc.Left,
				Y:         rc.Top,
				Width:     w,
				Height:    h,
				CX:        rc.Left + w/2,
				CY:        rc.Top + h/2,
				Enabled:   en != 0,
			})
			if len(controls) >= 120 {
				return 0
			}
			return 1
		})
		_, _, _ = procEnumChildWindows.Call(hwnd, cb, 0)
		return nil
	})
	return controls, err
}

// CaptureWindowRGBA captures a single window's own rendered pixels via PrintWindow(PW_RENDERFULLCONTENT).
// Safe to call on EITHER Default desktop or Sandbox desktop without touching foreground focus!
func CaptureWindowRGBA(hwnd uintptr) (*image.RGBA, rect, error) {
	var rc rect
	_, _, _ = procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&rc)))
	w := int(rc.Right - rc.Left)
	h := int(rc.Bottom - rc.Top)
	if w <= 0 || h <= 0 || w > 4096 || h > 4096 {
		return nil, rc, fmt.Errorf("invalid window dimensions %dx%d for hwnd=%d", w, h, hwnd)
	}
	hdcScreen, _, _ := procGetDC.Call(0)
	if hdcScreen == 0 {
		return nil, rc, errors.New("GetDC failed")
	}
	defer procReleaseDC.Call(0, hdcScreen)

	hdcMem, _, _ := procCreateCompatibleDC.Call(hdcScreen)
	if hdcMem == 0 {
		return nil, rc, errors.New("CreateCompatibleDC failed")
	}
	defer procDeleteDC.Call(hdcMem)

	hbm, _, _ := procCreateCompatibleBitmap.Call(hdcScreen, uintptr(w), uintptr(h))
	if hbm == 0 {
		return nil, rc, errors.New("CreateCompatibleBitmap failed")
	}
	defer procDeleteObject.Call(hbm)

	old, _, _ := procSelectObject.Call(hdcMem, hbm)
	defer procSelectObject.Call(hdcMem, old)

	// PW_RENDERFULLCONTENT = 2 captures DWM / DirectComposition / Chromium / WPF / WinForms cleanly
	r, _, err := procPrintWindow.Call(hwnd, hdcMem, 2)
	if r == 0 {
		r, _, err = procPrintWindow.Call(hwnd, hdcMem, 0)
		if r == 0 {
			return nil, rc, fmt.Errorf("PrintWindow failed for hwnd=%d: %v", hwnd, err)
		}
	}

	bi := bitmapInfoHeader{
		BiSize:        uint32(unsafe.Sizeof(bitmapInfoHeader{})),
		BiWidth:       int32(w),
		BiHeight:      -int32(h),
		BiPlanes:      1,
		BiBitCount:    32,
		BiCompression: 0,
	}
	pix := make([]byte, w*h*4)
	lines, _, _ := procGetDIBits.Call(hdcMem, hbm, 0, uintptr(h), uintptr(unsafe.Pointer(&pix[0])), uintptr(unsafe.Pointer(&bi)), 0)
	if lines == 0 {
		return nil, rc, errors.New("GetDIBits failed")
	}

	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < len(pix); i += 4 {
		img.Pix[i] = pix[i+2]
		img.Pix[i+1] = pix[i+1]
		img.Pix[i+2] = pix[i]
		img.Pix[i+3] = 255
	}
	return img, rc, nil
}

func DownscaleRGBA(src *image.RGBA, maxW int) *image.RGBA {
	return downscaleRGBA(src, maxW)
}

func downscaleRGBA(src *image.RGBA, maxW int) *image.RGBA {
	sb := src.Bounds()
	sw, sh := sb.Dx(), sb.Dy()
	if maxW <= 0 || sw <= maxW || sw <= 1 || sh <= 1 {
		return src
	}
	dw := maxW
	dh := (sh * dw) / sw
	if dh < 1 {
		dh = 1
	}
	// Area-averaged box/bilinear filter preserves crisp thin strokes on Chinese & UI fonts.
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	scaleX := float64(sw) / float64(dw)
	scaleY := float64(sh) / float64(dh)
	for y := 0; y < dh; y++ {
		sy0 := int(float64(y) * scaleY)
		sy1 := int(float64(y+1) * scaleY)
		if sy1 <= sy0 {
			sy1 = sy0 + 1
		}
		if sy1 > sh {
			sy1 = sh
		}
		dstRow := y * dst.Stride
		for x := 0; x < dw; x++ {
			sx0 := int(float64(x) * scaleX)
			sx1 := int(float64(x+1) * scaleX)
			if sx1 <= sx0 {
				sx1 = sx0 + 1
			}
			if sx1 > sw {
				sx1 = sw
			}
			var rSum, gSum, bSum, cnt uint32
			for sy := sy0; sy < sy1; sy++ {
				rowOff := sy * src.Stride
				for sx := sx0; sx < sx1; sx++ {
					si := rowOff + sx*4
					rSum += uint32(src.Pix[si])
					gSum += uint32(src.Pix[si+1])
					bSum += uint32(src.Pix[si+2])
					cnt++
				}
			}
			di := dstRow + x*4
			if cnt > 0 {
				dst.Pix[di] = uint8(rSum / cnt)
				dst.Pix[di+1] = uint8(gSum / cnt)
				dst.Pix[di+2] = uint8(bSum / cnt)
			}
			dst.Pix[di+3] = 255
		}
	}
	return dst
}

func fastFrameHash(img *image.RGBA) uint64 {
	if img == nil {
		return 0
	}
	b := img.Bounds()
	var h uint64 = 14695981039346656037
	mix := func(v uint64) {
		h ^= v
		h *= 1099511628211
	}
	mix(uint64(b.Dx()))
	mix(uint64(b.Dy()))
	pix := img.Pix
	// Stride ~61 pixels (~244 bytes) gives <0.15ms hash over 1080p while catching small cursor/text edits.
	const step = 244
	for i := 0; i+3 < len(pix); i += step {
		mix(uint64(pix[i]) | (uint64(pix[i+1]) << 8) | (uint64(pix[i+2]) << 16))
	}
	return h
}

func drawSubtleWallpaper(canvas *image.RGBA) {
	b := canvas.Bounds()
	w, h := b.Dx(), b.Dy()
	for y := 0; y < h; y++ {
		t := float64(y) / float64(h)
		r := uint8(13 + t*10)
		g := uint8(19 + t*14)
		bl := uint8(38 + t*20)
		row := y * canvas.Stride
		for x := 0; x < w; x++ {
			i := row + x*4
			if x%40 == 0 && y%40 == 0 {
				canvas.Pix[i] = 56
				canvas.Pix[i+1] = 84
				canvas.Pix[i+2] = 132
				canvas.Pix[i+3] = 255
			} else {
				canvas.Pix[i] = r
				canvas.Pix[i+1] = g
				canvas.Pix[i+2] = bl
				canvas.Pix[i+3] = 255
			}
		}
	}
}

// CaptureCanvasRGBA captures either a single sandbox window (at native pixel resolution)
// or the composited virtual desktop canvas directly as *image.RGBA plus a fast pixel hash.
func (m *Manager) CaptureCanvasRGBA(targetHWND uintptr) (*image.RGBA, int, int, uint64, error) {
	var outImg *image.RGBA
	var origW, origH int

	err := m.doOnDesktop(func() error {
		if targetHWND != 0 {
			im, _, err := CaptureWindowRGBA(targetHWND)
			if err != nil {
				return err
			}
			outImg = im
			origW, origH = im.Bounds().Dx(), im.Bounds().Dy()
			return nil
		}

		// Composite all visible sandbox windows back-to-front onto a virtual desktop canvas
		var wins []WindowInfo
		cb := syscall.NewCallback(func(hwnd uintptr, _ uintptr) uintptr {
			vis, _, _ := procIsWindowVisible.Call(hwnd)
			if vis == 0 {
				return 1
			}
			title := getWindowText(hwnd)
			if strings.TrimSpace(title) == "" {
				return 1
			}
			var rc rect
			_, _, _ = procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&rc)))
			w, h := rc.Right-rc.Left, rc.Bottom-rc.Top
			if w <= 1 || h <= 1 {
				return 1
			}
			wins = append(wins, WindowInfo{HWND: hwnd, Title: title, X: rc.Left, Y: rc.Top, Width: w, Height: h})
			return 1
		})
		_, _, _ = procEnumDesktopWindows.Call(m.hDesk, cb, 0)

		cw, ch := 1440, 900
		for _, w := range wins {
			if right := int(w.X + w.Width + 40); right > cw {
				cw = right
			}
			if bottom := int(w.Y + w.Height + 40); bottom > ch {
				ch = bottom
			}
		}
		if cw > 2560 {
			cw = 2560
		}
		if ch > 1440 {
			ch = 1440
		}

		canvas := image.NewRGBA(image.Rect(0, 0, cw, ch))
		drawSubtleWallpaper(canvas)

		// Draw reverse Z-order (bottom windows first, topmost window last)
		for i := len(wins) - 1; i >= 0; i-- {
			w := wins[i]
			wImg, _, capErr := CaptureWindowRGBA(w.HWND)
			if capErr != nil || wImg == nil {
				continue
			}
			dstRect := image.Rect(int(w.X), int(w.Y), int(w.X)+wImg.Bounds().Dx(), int(w.Y)+wImg.Bounds().Dy())
			draw.Draw(canvas, dstRect, wImg, image.Point{}, draw.Src)
		}
		outImg = canvas
		origW, origH = cw, ch
		return nil
	})
	if err != nil {
		return nil, 0, 0, 0, err
	}
	return outImg, origW, origH, fastFrameHash(outImg), nil
}

func (m *Manager) CaptureCanvas(targetHWND uintptr, withGrid bool, maxWidth int) ([]byte, int, int, error) {
	outImg, origW, origH, _, err := m.CaptureCanvasRGBA(targetHWND)
	if err != nil {
		return nil, 0, 0, err
	}

	scaled := downscaleRGBA(outImg, maxWidth)
	if withGrid {
		drawSimpleGrid(scaled, origW, origH)
	}
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := enc.Encode(&buf, scaled); err != nil {
		return nil, 0, 0, err
	}
	return buf.Bytes(), origW, origH, nil
}

func drawSimpleGrid(img *image.RGBA, origW, origH int) {
	b := img.Bounds()
	dw, dh := b.Dx(), b.Dy()
	if origW <= 0 || origH <= 0 {
		return
	}
	step := 200
	if origW <= 900 {
		step = 100
	}
	c := color.RGBA{R: 56, G: 189, B: 248, A: 255}
	for sx := step; sx < origW; sx += step {
		dx := (sx * dw) / origW
		for y := 0; y < dh; y += 3 {
			if dx >= 0 && dx < dw {
				i := y*img.Stride + dx*4
				img.Pix[i] = uint8(float64(img.Pix[i])*0.6 + float64(c.R)*0.4)
				img.Pix[i+1] = uint8(float64(img.Pix[i+1])*0.6 + float64(c.G)*0.4)
				img.Pix[i+2] = uint8(float64(img.Pix[i+2])*0.6 + float64(c.B)*0.4)
			}
		}
	}
	for sy := step; sy < origH; sy += step {
		dy := (sy * dh) / origH
		for x := 0; x < dw; x += 3 {
			if dy >= 0 && dy < dh {
				i := dy*img.Stride + x*4
				img.Pix[i] = uint8(float64(img.Pix[i])*0.6 + float64(c.R)*0.4)
				img.Pix[i+1] = uint8(float64(img.Pix[i+1])*0.6 + float64(c.G)*0.4)
				img.Pix[i+2] = uint8(float64(img.Pix[i+2])*0.6 + float64(c.B)*0.4)
			}
		}
	}
}

func makeLParam(x, y int32) uintptr {
	return uintptr(uint32(uint16(x)) | (uint32(uint16(y)) << 16))
}

func findChildAtPoint(root uintptr, sx, sy int32) (uintptr, int32, int32) {
	best := root
	var bestArea int64 = 1 << 60
	cb := syscall.NewCallback(func(ch uintptr, _ uintptr) uintptr {
		if v, _, _ := procIsWindowVisible.Call(ch); v == 0 {
			return 1
		}
		var r rect
		_, _, _ = procGetWindowRect.Call(ch, uintptr(unsafe.Pointer(&r)))
		if sx >= r.Left && sx < r.Right && sy >= r.Top && sy < r.Bottom {
			area := int64(r.Right-r.Left) * int64(r.Bottom-r.Top)
			if area > 0 && area <= bestArea {
				best = ch
				bestArea = area
			}
		}
		return 1
	})
	_, _, _ = procEnumChildWindows.Call(root, cb, 0)
	pt := point{X: sx, Y: sy}
	_, _, _ = procScreenToClient.Call(best, uintptr(unsafe.Pointer(&pt)))
	return best, pt.X, pt.Y
}

func findChildByFilter(root uintptr, wantRole, wantText string) uintptr {
	roleLow := strings.ToLower(strings.TrimSpace(wantRole))
	textLow := strings.ToLower(strings.TrimSpace(wantText))
	var found uintptr
	cb := syscall.NewCallback(func(ch uintptr, _ uintptr) uintptr {
		if v, _, _ := procIsWindowVisible.Call(ch); v == 0 {
			return 1
		}
		cls := getClassName(ch)
		role := inferRoleFromClass(cls)
		txt := strings.ToLower(strings.TrimSpace(getWindowText(ch)))
		if roleLow != "" && role != roleLow && !strings.Contains(strings.ToLower(cls), roleLow) {
			return 1
		}
		if textLow != "" && !strings.Contains(txt, textLow) {
			return 1
		}
		found = ch
		return 0
	})
	_, _, _ = procEnumChildWindows.Call(root, cb, 0)
	return found
}

func lookupSandboxVK(name string) (uint16, bool) {
	n := strings.ToLower(strings.TrimSpace(name))
	if len(n) == 1 {
		c := n[0]
		if c >= 'a' && c <= 'z' {
			return uint16(c - 'a' + 'A'), true
		}
		if c >= '0' && c <= '9' {
			return uint16(c), true
		}
	}
	table := map[string]uint16{
		"enter": 0x0D, "return": 0x0D, "tab": 0x09, "esc": 0x1B, "escape": 0x1B,
		"space": 0x20, "backspace": 0x08, "delete": 0x2E, "del": 0x2E,
		"up": 0x26, "down": 0x28, "left": 0x25, "right": 0x27,
		"home": 0x24, "end": 0x23, "pageup": 0x21, "pagedown": 0x22,
		"f1": 0x70, "f2": 0x71, "f3": 0x72, "f4": 0x73, "f5": 0x74,
	}
	vk, ok := table[n]
	return vk, ok
}

func toInt(m map[string]any, key string, def int) int {
	v, ok := m[key]
	if !ok || v == nil {
		return def
	}
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case int64:
		return int(n)
	case string:
		if i, err := strconv.Atoi(strings.TrimSpace(n)); err == nil {
			return i
		}
	}
	return def
}

func toStr(m map[string]any, key string) string {
	v, ok := m[key]
	if !ok || v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprint(v)
}

// Interact performs background, zero-foreground-stealing GUI interaction inside WinSta0\GeminiSandbox.
func (m *Manager) Interact(hwnd uintptr, action string, params map[string]any) (map[string]any, error) {
	act := strings.ToLower(strings.TrimSpace(action))
	if act == "sleep" {
		ms := toInt(params, "ms", 300)
		if ms < 0 {
			ms = 0
		}
		if ms > 10000 {
			ms = 10000
		}
		time.Sleep(time.Duration(ms) * time.Millisecond)
		return map[string]any{"ok": true, "action": "sleep", "ms": ms}, nil
	}

	var result map[string]any
	err := m.doOnDesktop(func() error {
		x := int32(toInt(params, "x", -1))
		y := int32(toInt(params, "y", -1))
		relative, _ := params["relative"].(bool)

		// Auto-resolve sandbox window: if clicking canvas coordinates with hwnd==0, pick topmost window under (x,y)
		root := hwnd
		if root == 0 {
			var fallback uintptr
			cb := syscall.NewCallback(func(h uintptr, _ uintptr) uintptr {
				if v, _, _ := procIsWindowVisible.Call(h); v != 0 && strings.TrimSpace(getWindowText(h)) != "" {
					if fallback == 0 {
						fallback = h
					}
					if x >= 0 && y >= 0 {
						var rc rect
						_, _, _ = procGetWindowRect.Call(h, uintptr(unsafe.Pointer(&rc)))
						if x >= rc.Left && x < rc.Right && y >= rc.Top && y < rc.Bottom {
							root = h
							return 0
						}
					} else {
						root = h
						return 0
					}
				}
				return 1
			})
			_, _, _ = procEnumDesktopWindows.Call(m.hDesk, cb, 0)
			if root == 0 {
				root = fallback
			}
		}
		if root == 0 {
			return errors.New("no visible window found inside sandbox desktop")
		}

		// When viewing a single window 1:1 (hwnd != 0 && relative == true), translate window-local coords to desktop coords
		if hwnd != 0 && relative && x >= 0 && y >= 0 {
			var wrc rect
			_, _, _ = procGetWindowRect.Call(root, uintptr(unsafe.Pointer(&wrc)))
			x += wrc.Left
			y += wrc.Top
		}

		child := uintptr(toInt(params, "child_hwnd", 0))
		ctrlText := toStr(params, "control_text")
		ctrlRole := toStr(params, "control_role")

		resolveTarget := func(defaultRole string) (uintptr, int32, int32) {
			if child != 0 {
				var r rect
				_, _, _ = procGetWindowRect.Call(child, uintptr(unsafe.Pointer(&r)))
				return child, (r.Right - r.Left) / 2, (r.Bottom - r.Top) / 2
			}
			if ctrlText != "" || ctrlRole != "" {
				if c := findChildByFilter(root, ctrlRole, ctrlText); c != 0 {
					var r rect
					_, _, _ = procGetWindowRect.Call(c, uintptr(unsafe.Pointer(&r)))
					return c, (r.Right - r.Left) / 2, (r.Bottom - r.Top) / 2
				}
			}
			if x >= 0 && y >= 0 {
				return findChildAtPoint(root, x, y)
			}
			if defaultRole != "" {
				if c := findChildByFilter(root, defaultRole, ""); c != 0 {
					var r rect
					_, _, _ = procGetWindowRect.Call(c, uintptr(unsafe.Pointer(&r)))
					return c, (r.Right - r.Left) / 2, (r.Bottom - r.Top) / 2
				}
			}
			return root, 20, 20
		}

		switch act {
		case "set_text":
			text := toStr(params, "text")
			target, _, _ := resolveTarget("edit")
			ptr, err := syscall.UTF16PtrFromString(text)
			if err != nil {
				return err
			}
			const wmSetText = 0x000C
			_, _, _ = procSendMessageW.Call(target, wmSetText, 0, uintptr(unsafe.Pointer(ptr)))
			result = map[string]any{"ok": true, "action": "set_text", "hwnd": root, "child_hwnd": target, "chars": len([]rune(text))}

		case "click", "click_control":
			target, cx, cy := resolveTarget("button")
			cls := strings.ToLower(getClassName(target))
			method := "post_message"
			if strings.Contains(cls, "button") {
				const bmClick = 0x00F5
				_, _, _ = procSendMessageW.Call(target, bmClick, 0, 0)
				method = "bm_click"
			} else {
				lp := makeLParam(cx, cy)
				_, _, _ = procPostMessageW.Call(target, 0x0200, 0, lp)      // WM_MOUSEMOVE
				_, _, _ = procPostMessageW.Call(target, 0x0201, 0x0001, lp) // WM_LBUTTONDOWN
				time.Sleep(20 * time.Millisecond)
				_, _, _ = procPostMessageW.Call(target, 0x0202, 0, lp) // WM_LBUTTONUP
			}
			result = map[string]any{"ok": true, "action": act, "hwnd": root, "child_hwnd": target, "method": method, "client_x": cx, "client_y": cy}

		case "mouse_move":
			target, cx, cy := resolveTarget("")
			lp := makeLParam(cx, cy)
			var wparam uintptr
			if toStr(params, "button") == "left" {
				wparam = 0x0001
			}
			_, _, _ = procPostMessageW.Call(target, 0x0200, wparam, lp)
			result = map[string]any{"ok": true, "action": "mouse_move", "hwnd": root, "child_hwnd": target}

		case "mouse_down":
			target, cx, cy := resolveTarget("")
			lp := makeLParam(cx, cy)
			btn := strings.ToLower(toStr(params, "button"))
			switch btn {
			case "right":
				_, _, _ = procPostMessageW.Call(target, 0x0204, 0x0002, lp) // WM_RBUTTONDOWN
			case "middle":
				_, _, _ = procPostMessageW.Call(target, 0x0207, 0x0010, lp) // WM_MBUTTONDOWN
			default:
				_, _, _ = procPostMessageW.Call(target, 0x0201, 0x0001, lp) // WM_LBUTTONDOWN
			}
			result = map[string]any{"ok": true, "action": "mouse_down", "hwnd": root, "child_hwnd": target}

		case "mouse_up":
			target, cx, cy := resolveTarget("")
			lp := makeLParam(cx, cy)
			btn := strings.ToLower(toStr(params, "button"))
			switch btn {
			case "right":
				_, _, _ = procPostMessageW.Call(target, 0x0205, 0, lp) // WM_RBUTTONUP
			case "middle":
				_, _, _ = procPostMessageW.Call(target, 0x0208, 0, lp) // WM_MBUTTONUP
			default:
				_, _, _ = procPostMessageW.Call(target, 0x0202, 0, lp) // WM_LBUTTONUP
			}
			result = map[string]any{"ok": true, "action": "mouse_up", "hwnd": root, "child_hwnd": target}

		case "double_click":
			target, cx, cy := resolveTarget("")
			lp := makeLParam(cx, cy)
			_, _, _ = procPostMessageW.Call(target, 0x0203, 0x0001, lp) // WM_LBUTTONDBLCLK
			_, _, _ = procPostMessageW.Call(target, 0x0202, 0, lp)
			result = map[string]any{"ok": true, "action": "double_click", "hwnd": root, "child_hwnd": target}

		case "right_click":
			target, cx, cy := resolveTarget("")
			lp := makeLParam(cx, cy)
			_, _, _ = procPostMessageW.Call(target, 0x0204, 0x0002, lp)
			time.Sleep(15 * time.Millisecond)
			_, _, _ = procPostMessageW.Call(target, 0x0205, 0, lp)
			result = map[string]any{"ok": true, "action": "right_click", "hwnd": root, "child_hwnd": target}

		case "wheel":
			target, _, _ := resolveTarget("")
			dy := toInt(params, "delta_y", 120)
			// Win32 WM_MOUSEWHEEL: positive wheel delta scrolls UP, browser deltaY positive scrolls DOWN
			wheelDelta := int16(-dy)
			if wheelDelta == 0 {
				wheelDelta = -120
			}
			wparam := uintptr(uint32(uint16(wheelDelta)) << 16)
			lp := makeLParam(x, y)
			_, _, _ = procPostMessageW.Call(target, 0x020A, wparam, lp) // WM_MOUSEWHEEL
			result = map[string]any{"ok": true, "action": "wheel", "hwnd": root, "child_hwnd": target, "delta_y": dy}

		case "key_combo":
			combo := strings.ToLower(strings.TrimSpace(toStr(params, "combo")))
			target, _, _ := resolveTarget("edit")
			switch combo {
			case "ctrl+a":
				_, _, _ = procSendMessageW.Call(target, 0x00B1, 0, ^uintptr(0)) // EM_SETSEL(0, -1)
			case "ctrl+c":
				_, _, _ = procSendMessageW.Call(target, 0x0301, 0, 0) // WM_COPY
			case "ctrl+x":
				_, _, _ = procSendMessageW.Call(target, 0x0300, 0, 0) // WM_CUT
			case "ctrl+v":
				_, _, _ = procSendMessageW.Call(target, 0x0302, 0, 0) // WM_PASTE
			case "ctrl+z":
				_, _, _ = procSendMessageW.Call(target, 0x0304, 0, 0) // WM_UNDO
			case "alt+f4":
				_, _, _ = procPostMessageW.Call(root, 0x0010, 0, 0) // WM_CLOSE
			default:
				parts := strings.Split(combo, "+")
				last := parts[len(parts)-1]
				if vk, ok := lookupSandboxVK(last); ok {
					_, _, _ = procPostMessageW.Call(target, 0x0100, uintptr(vk), 1)
					time.Sleep(15 * time.Millisecond)
					_, _, _ = procPostMessageW.Call(target, 0x0101, uintptr(vk), 1)
				}
			}
			result = map[string]any{"ok": true, "action": "key_combo", "hwnd": root, "child_hwnd": target, "combo": combo}

		case "type_text":
			text := toStr(params, "text")
			target, _, _ := resolveTarget("edit")
			const wmSetFocus = 0x0007
			const wmChar = 0x0102
			const wmKeyDown = 0x0100
			const wmKeyUp = 0x0101
			_, _, _ = procSendMessageW.Call(target, wmSetFocus, 0, 0)
			for _, r := range text {
				if r == '\n' {
					_, _, _ = procPostMessageW.Call(target, wmKeyDown, 0x0D, 1)
					_, _, _ = procPostMessageW.Call(target, wmKeyUp, 0x0D, 1)
				} else {
					_, _, _ = procPostMessageW.Call(target, wmChar, uintptr(r), 1)
				}
				time.Sleep(4 * time.Millisecond)
			}
			result = map[string]any{"ok": true, "action": "type_text", "hwnd": root, "child_hwnd": target, "chars": len([]rune(text))}

		case "key":
			kName := toStr(params, "key")
			vk, ok := lookupSandboxVK(kName)
			if !ok {
				return fmt.Errorf("unknown sandbox key: %q", kName)
			}
			target, _, _ := resolveTarget("")
			_, _, _ = procPostMessageW.Call(target, 0x0100, uintptr(vk), 1)
			time.Sleep(25 * time.Millisecond)
			_, _, _ = procPostMessageW.Call(target, 0x0101, uintptr(vk), 1)
			result = map[string]any{"ok": true, "action": "key", "hwnd": root, "child_hwnd": target, "key": kName}

		case "move_resize":
			nx := toInt(params, "x", 40)
			ny := toInt(params, "y", 40)
			nw := toInt(params, "width", 1024)
			nh := toInt(params, "height", 720)
			const swpNoZOrder = 0x0004
			const swpNoActivate = 0x0010
			_, _, _ = procSetWindowPos.Call(root, 0, uintptr(nx), uintptr(ny), uintptr(nw), uintptr(nh), swpNoZOrder|swpNoActivate)
			result = map[string]any{"ok": true, "action": "move_resize", "hwnd": root, "x": nx, "y": ny, "width": nw, "height": nh}

		case "close_window":
			const wmClose = 0x0010
			_, _, _ = procPostMessageW.Call(root, wmClose, 0, 0)
			result = map[string]any{"ok": true, "action": "close_window", "hwnd": root}

		default:
			return fmt.Errorf("unknown sandbox interact action: %s", act)
		}
		return nil
	})
	return result, err
}

func killTreeSilent(pid uint32) {
	if pid == 0 || int(pid) == os.Getpid() {
		return
	}
	cmd := exec.Command("taskkill.exe", "/PID", strconv.FormatUint(uint64(pid), 10), "/T", "/F")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	_ = cmd.Run()
}

func (m *Manager) KillPID(pid uint32) error {
	if pid == 0 {
		return errors.New("valid pid is required")
	}
	killTreeSilent(pid)
	m.mu.Lock()
	delete(m.procs, pid)
	m.mu.Unlock()
	return nil
}

func (m *Manager) CloseAll() int {
	pidSet := make(map[uint32]struct{})
	m.mu.Lock()
	for pid := range m.procs {
		if pid != 0 {
			pidSet[pid] = struct{}{}
		}
	}
	m.procs = make(map[uint32]trackedProc)
	m.mu.Unlock()

	// Also include PIDs of any brokered/child windows living strictly inside our isolated sandbox desktop
	// (e.g. Windows 11 Store Notepad.exe whose shim exits and hands off to a separate PID).
	if wins, err := m.ListWindows(""); err == nil {
		selfPID := uint32(os.Getpid())
		for _, w := range wins {
			if w.PID != 0 && w.PID != selfPID {
				pidSet[w.PID] = struct{}{}
			}
		}
	}

	for pid := range pidSet {
		killTreeSilent(pid)
	}
	return len(pidSet)
}
