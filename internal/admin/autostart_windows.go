//go:build windows

package admin

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

const autostartTaskName = "GeminiMCPHub"

func hiddenPS(script string) (string, error) {
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Command", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func IsAutostartEnabled() bool {
	out, err := hiddenPS(fmt.Sprintf(`$t = Get-ScheduledTask -TaskName '%s' -ErrorAction SilentlyContinue; if ($t) { 'ON' } else { 'OFF' }`, autostartTaskName))
	return err == nil && strings.Contains(out, "ON")
}

func SetAutostart(enable bool) error {
	if !enable {
		_, err := hiddenPS(fmt.Sprintf(`Unregister-ScheduledTask -TaskName '%s' -Confirm:$false -ErrorAction SilentlyContinue`, autostartTaskName))
		return err
	}
	exePath, err := os.Executable()
	if err != nil {
		return err
	}
	exePath, _ = filepath.Abs(exePath)
	workDir := filepath.Dir(exePath)

	// Escape single quotes for PowerShell single-quoted literals
	escExe := strings.ReplaceAll(exePath, "'", "''")
	escDir := strings.ReplaceAll(workDir, "'", "''")

	// Use wscript + silent VBS wrapper when console exe, or launch exe directly when GUI exe.
	// Generating start-silent.vbs guarantees zero terminal flash in all build modes.
	vbsPath := filepath.Join(workDir, "start-silent.vbs")
	vbsBody := fmt.Sprintf("Set fso = CreateObject(\"Scripting.FileSystemObject\")\r\nSet ws = CreateObject(\"WScript.Shell\")\r\nws.CurrentDirectory = \"%s\"\r\nws.Run \"\"\"%s\"\"\", 0, False\r\n", workDir, exePath)
	if err := os.WriteFile(vbsPath, []byte(vbsBody), 0o644); err != nil {
		return fmt.Errorf("write start-silent.vbs: %w", err)
	}
	escVbs := strings.ReplaceAll(vbsPath, "'", "''")

	ps := fmt.Sprintf(`
$ErrorActionPreference = 'Stop'
$exe = '%s'
$dir = '%s'
$vbs = '%s'
$action = New-ScheduledTaskAction -Execute 'wscript.exe' -Argument ('"' + $vbs + '"') -WorkingDirectory $dir
$trigger = New-ScheduledTaskTrigger -AtLogOn -User $env:USERNAME
$principal = New-ScheduledTaskPrincipal -UserId $env:USERNAME -LogonType Interactive -RunLevel Limited
$settings = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -StartWhenAvailable -ExecutionTimeLimit (New-TimeSpan -Hours 0) -RestartCount 999 -RestartInterval (New-TimeSpan -Minutes 1) -MultipleInstances IgnoreNew
Register-ScheduledTask -TaskName '%s' -Action $action -Trigger $trigger -Principal $principal -Settings $settings -Force | Out-Null
`, escExe, escDir, escVbs, autostartTaskName)

	if out, err := hiddenPS(ps); err != nil {
		return fmt.Errorf("register scheduled task: %v (%s)", err, out)
	}
	return nil
}

func OpenBrowser(url string) {
	cmd := exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", url)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	_ = cmd.Start()
}
