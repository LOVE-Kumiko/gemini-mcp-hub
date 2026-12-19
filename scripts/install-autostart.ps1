<#
.SYNOPSIS
  Install Gemini MCP Hub as a silent interactive Windows startup task (WinSta0\Default).
#>
param(
  [string]$ExePath = "",
  [string]$TaskName = "GeminiMCPHub"
)

$ErrorActionPreference = "Stop"
$RepoDir = Split-Path -Parent $PSScriptRoot
if (-not $ExePath) {
  $ExePath = Join-Path $RepoDir "gemini-mcp-hub.exe"
}
if (-not (Test-Path $ExePath)) {
  throw "Executable not found: $ExePath. Build it first or download from GitHub Releases."
}
$WorkDir = Split-Path -Parent $ExePath
$VbsPath = Join-Path $WorkDir "start-silent.vbs"

$vbsContent = @"
Set sh = CreateObject("WScript.Shell")
sh.CurrentDirectory = "$WorkDir"
sh.Run """$ExePath""", 0, False
"@
[System.IO.File]::WriteAllText($VbsPath, $vbsContent, [System.Text.Encoding]::Unicode)

$action = New-ScheduledTaskAction -Execute "wscript.exe" -Argument "`"$VbsPath`"" -WorkingDirectory $WorkDir
$trigger = New-ScheduledTaskTrigger -AtLogOn -User $env:USERNAME
$settings = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -ExecutionTimeLimit (New-TimeSpan -Days 0)
$principal = New-ScheduledTaskPrincipal -UserId $env:USERNAME -LogonType Interactive -RunLevel Limited

Register-ScheduledTask -TaskName $TaskName -Action $action -Trigger $trigger -Principal $principal -Settings $settings -Force | Out-Null
Start-ScheduledTask -TaskName $TaskName

Write-Host "[OK] Registered and started interactive startup task '$TaskName'." -ForegroundColor Green
Write-Host "     System tray icon will appear in your taskbar; dashboard at http://127.0.0.1:28791"
