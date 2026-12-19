//go:build windows

package media

import (
	"context"
	"encoding/json"
	"os/exec"
	"strings"
	"time"
)

// batchOCRFiles runs Windows offline WinRT OCR across one or more image files in a single fast PowerShell invocation.
func batchOCRFiles(ctx context.Context, paths []string) (map[string][]OCRBox, bool) {
	if len(paths) == 0 {
		return nil, false
	}
	pathsJSON, err := json.Marshal(paths)
	if err != nil {
		return nil, false
	}

	ps := `
$ErrorActionPreference = 'Stop'
[Console]::OutputEncoding = [System.Text.Encoding]::UTF8
Add-Type -AssemblyName System.Runtime.WindowsRuntime
$null = [Windows.Storage.StorageFile, Windows.Storage, ContentType=WindowsRuntime]
$null = [Windows.Graphics.Imaging.BitmapDecoder, Windows.Graphics.Imaging, ContentType=WindowsRuntime]
$null = [Windows.Media.Ocr.OcrEngine, Windows.Foundation, ContentType=WindowsRuntime]

$asTaskGeneric = ([System.WindowsRuntimeSystemExtensions].GetMethods() | Where-Object {
  $_.Name -eq 'AsTask' -and $_.GetParameters().Count -eq 1 -and $_.GetParameters()[0].ParameterType.Name -eq 'IAsyncOperation` + "`1" + `'
})[0]
function Await($op, $t) {
  $m = $asTaskGeneric.MakeGenericMethod($t)
  $task = $m.Invoke($null, @($op))
  $task.Wait() | Out-Null
  return $task.Result
}

$engine = [Windows.Media.Ocr.OcrEngine]::TryCreateFromUserProfileLanguages()
if (-not $engine) { Write-Output '{}'; exit 0 }

$files = ConvertFrom-Json $env:GMH_OCR_PATHS
$out = @{}
foreach ($p in $files) {
  if (-not (Test-Path -LiteralPath $p)) { continue }
  try {
    $sf = Await ([Windows.Storage.StorageFile]::GetFileFromPathAsync($p)) ([Windows.Storage.StorageFile])
    $stream = Await ($sf.OpenAsync([Windows.Storage.FileAccessMode]::Read)) ([Windows.Storage.Streams.IRandomAccessStream])
    $dec = Await ([Windows.Graphics.Imaging.BitmapDecoder]::CreateAsync($stream)) ([Windows.Graphics.Imaging.BitmapDecoder])
    $bmp = Await ($dec.GetSoftwareBitmapAsync()) ([Windows.Graphics.Imaging.SoftwareBitmap])
    $w = [double][Math]::Max(1, $bmp.PixelWidth)
    $h = [double][Math]::Max(1, $bmp.PixelHeight)
    $res = Await ($engine.RecognizeAsync($bmp)) ([Windows.Media.Ocr.OcrResult])
    $boxes = New-Object System.Collections.ArrayList
    foreach ($line in $res.Lines) {
      $minX = 1e9; $minY = 1e9; $maxX = 0.0; $maxY = 0.0
      foreach ($word in $line.Words) {
        $r = $word.BoundingRect
        if ($r.X -lt $minX) { $minX = $r.X }
        if ($r.Y -lt $minY) { $minY = $r.Y }
        if (($r.X + $r.Width) -gt $maxX) { $maxX = $r.X + $r.Width }
        if (($r.Y + $r.Height) -gt $maxY) { $maxY = $r.Y + $r.Height }
      }
      if ($maxX -gt $minX) {
        $null = $boxes.Add([PSCustomObject]@{
          text = $line.Text
          x    = [Math]::Round($minX / $w, 4)
          y    = [Math]::Round($minY / $h, 4)
          w    = [Math]::Round(($maxX - $minX) / $w, 4)
          h    = [Math]::Round(($maxY - $minY) / $h, 4)
        })
      }
    }
    $out[$p] = $boxes
    $stream.Dispose()
  } catch {}
}
$out | ConvertTo-Json -Depth 5 -Compress
`
	cCtx, cancel := context.WithTimeout(ctx, 18*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cCtx, "powershell.exe", "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Command", ps)
	hideCmdWindow(cmd)
	cmd.Env = append(cmd.Environ(), "GMH_OCR_PATHS="+string(pathsJSON))
	raw, err := cmd.Output()
	if err != nil {
		return nil, false
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "{}" {
		return map[string][]OCRBox{}, true
	}
	rawMap := make(map[string]json.RawMessage)
	if err := json.Unmarshal([]byte(trimmed), &rawMap); err != nil {
		return nil, false
	}
	parsed := make(map[string][]OCRBox, len(rawMap))
	for k, v := range rawMap {
		var list []OCRBox
		if err := json.Unmarshal(v, &list); err == nil {
			parsed[k] = list
			continue
		}
		var single OCRBox
		if err := json.Unmarshal(v, &single); err == nil && single.Text != "" {
			parsed[k] = []OCRBox{single}
		}
	}
	return parsed, true
}
