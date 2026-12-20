//go:build windows

package sandbox

import (
	"bytes"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func TestIsolatedSandboxDesktopZeroInterference(t *testing.T) {
	mgr := New(nil)
	defer mgr.Close()

	// Create a minimal WinForms GUI script to run strictly inside WinSta0\GeminiSandbox
	tmp := t.TempDir()
	psFile := filepath.Join(tmp, "sb_unit_gui.ps1")
	psCode := `Add-Type -AssemblyName System.Windows.Forms, System.Drawing
$f = New-Object System.Windows.Forms.Form
$f.Text = 'SandboxUnitTestForm'
$f.Size = New-Object System.Drawing.Size(520, 260)
$f.StartPosition = 'Manual'
$f.Location = New-Object System.Drawing.Point(40, 40)
$f.BackColor = [System.Drawing.Color]::FromArgb(20, 28, 56)
$lbl = New-Object System.Windows.Forms.Label
$lbl.Text = 'Init'
$lbl.ForeColor = [System.Drawing.Color]::White
$lbl.Location = New-Object System.Drawing.Point(20, 20)
$lbl.Size = New-Object System.Drawing.Size(460, 32)
$tb = New-Object System.Windows.Forms.TextBox
$tb.Location = New-Object System.Drawing.Point(20, 70)
$tb.Size = New-Object System.Drawing.Size(360, 30)
$btn = New-Object System.Windows.Forms.Button
$btn.Text = 'Apply'
$btn.Location = New-Object System.Drawing.Point(20, 120)
$btn.Size = New-Object System.Drawing.Size(120, 36)
$btn.Add_Click({ $lbl.Text = 'Applied: ' + $tb.Text })
$f.Controls.AddRange(@($lbl, $tb, $btn))
[void]$f.ShowDialog()`
	if err := os.WriteFile(psFile, []byte(psCode), 0o644); err != nil {
		t.Fatal(err)
	}

	pid, wins, err := mgr.Launch("powershell.exe", []string{"-NoProfile", "-ExecutionPolicy", "Bypass", "-File", psFile}, tmp, 18000)
	if err != nil {
		t.Fatalf("Launch in sandbox failed: %v", err)
	}
	if pid == 0 {
		t.Fatalf("expected non-zero PID")
	}

	var targetHWND uintptr
	for _, w := range wins {
		if w.Title == "SandboxUnitTestForm" {
			targetHWND = w.HWND
			break
		}
	}
	if targetHWND == 0 {
		t.Fatalf("expected SandboxUnitTestForm window inside WinSta0\\GeminiSandbox, got: %+v", wins)
	}

	ctrls, err := mgr.InspectControls(targetHWND)
	if err != nil || len(ctrls) < 2 {
		t.Fatalf("InspectControls failed: err=%v count=%d", err, len(ctrls))
	}

	if _, err := mgr.Interact(targetHWND, "set_text", map[string]any{"text": "零打扰单测通过"}); err != nil {
		t.Fatalf("set_text failed: %v", err)
	}
	if _, err := mgr.Interact(targetHWND, "click_control", map[string]any{"control_text": "Apply"}); err != nil {
		t.Fatalf("click_control failed: %v", err)
	}

	// Verify BOTH cross-process Edit text (WM_GETTEXT) AND updated Label text in background!
	ctrlsAfter, err := mgr.InspectControls(targetHWND)
	if err != nil {
		t.Fatalf("InspectControls after failed: %v", err)
	}
	foundEdit, foundUpdated := false, false
	for _, c := range ctrlsAfter {
		if c.Role == "edit" && c.Text == "零打扰单测通过" {
			foundEdit = true
		}
		if c.Text == "Applied: 零打扰单测通过" {
			foundUpdated = true
		}
	}
	if !foundEdit || !foundUpdated {
		t.Fatalf("expected cross-process Edit & Label text in sandbox controls (edit=%v label=%v), got: %+v", foundEdit, foundUpdated, ctrlsAfter)
	}

	// Capture sandbox canvas PNG and verify valid decoded image
	pngBytes, cw, ch, err := mgr.CaptureCanvas(0, false, 1200)
	if err != nil || cw <= 0 || ch <= 0 || len(pngBytes) < 1000 {
		t.Fatalf("CaptureCanvas failed: err=%v size=%dx%d bytes=%d", err, cw, ch, len(pngBytes))
	}
	if _, err := png.Decode(bytes.NewReader(pngBytes)); err != nil {
		t.Fatalf("CaptureCanvas output is not valid PNG: %v", err)
	}

	killed := mgr.CloseAll()
	if killed < 1 {
		t.Fatalf("expected CloseAll to kill >=1 tracked process, got %d", killed)
	}
}
