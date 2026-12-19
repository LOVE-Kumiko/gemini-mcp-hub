package media

import (
	"context"
	"fmt"
	"image"
	"math"
	"os"
	"path/filepath"
	"strings"
)

type OCRBox struct {
	Text string  `json:"text"`
	X    float64 `json:"x"` // normalized 0..1
	Y    float64 `json:"y"`
	W    float64 `json:"w"`
	H    float64 `json:"h"`
}

type FrameAudit struct {
	Label           string   `json:"label"`
	TimeSec         float64  `json:"time_sec,omitempty"`
	Width           int      `json:"width"`
	Height          int      `json:"height"`
	AvgLuminance    int      `json:"avg_luminance"`     // 0..255
	DarkPixelRatio  float64  `json:"dark_pixel_ratio"`  // 0..1
	LightPixelRatio float64  `json:"light_pixel_ratio"` // 0..1
	OCRTotalLines   int      `json:"ocr_total_lines,omitempty"`
	OCRTextSample   []string `json:"ocr_text_lines,omitempty"`
	Warnings        []string `json:"warnings,omitempty"`
}

type VisualAudit struct {
	Mode            string       `json:"mode"` // "image" | "video_frames"
	OCREnabled      bool         `json:"ocr_enabled"`
	Frames          []FrameAudit `json:"frames"`
	PrivacyWarnings []string     `json:"privacy_warnings,omitempty"`
	LayoutWarnings  []string     `json:"layout_warnings,omitempty"`
	Summary         string       `json:"summary"`
}

// AnalyzePixels computes luminance & solid-dark/light ratios quickly by strided sampling.
func AnalyzePixels(img image.Image) (avgLum int, darkRatio, lightRatio float64) {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return 0, 0, 0
	}
	stepX := maxInt(1, w/160)
	stepY := maxInt(1, h/90)
	var sumLum float64
	var total, dark, light int
	for y := b.Min.Y; y < b.Max.Y; y += stepY {
		for x := b.Min.X; x < b.Max.X; x += stepX {
			r, g, bl, _ := img.At(x, y).RGBA()
			lum := (0.299*float64(r>>8) + 0.587*float64(g>>8) + 0.114*float64(bl>>8))
			sumLum += lum
			total++
			if lum < 36 {
				dark++
			} else if lum > 220 {
				light++
			}
		}
	}
	if total == 0 {
		return 0, 0, 0
	}
	return int(math.Round(sumLum / float64(total))),
		math.Round(float64(dark)/float64(total)*100) / 100,
		math.Round(float64(light)/float64(total)*100) / 100
}

// RunImageAudit performs pixel forensics + offline WinRT OCR on a single local image.
func RunImageAudit(ctx context.Context, imgPath string, img image.Image) *VisualAudit {
	return RunImageAuditWithLimit(ctx, imgPath, img, 40)
}

func RunImageAuditWithLimit(ctx context.Context, imgPath string, img image.Image, maxOCRLines int) *VisualAudit {
	avg, dark, light := AnalyzePixels(img)
	b := img.Bounds()
	fa := FrameAudit{
		Label:           filepath.Base(imgPath),
		Width:           b.Dx(),
		Height:          b.Dy(),
		AvgLuminance:    avg,
		DarkPixelRatio:  dark,
		LightPixelRatio: light,
	}
	ocrMap, ocrOK := batchOCRFiles(ctx, []string{imgPath})
	boxes := ocrMap[imgPath]
	priv, lay := evaluateFrameBoxes(&fa, boxes, maxOCRLines)
	audit := &VisualAudit{
		Mode:            "image",
		OCREnabled:      ocrOK,
		Frames:          []FrameAudit{fa},
		PrivacyWarnings: dedupStrings(priv),
		LayoutWarnings:  dedupStrings(lay),
	}
	audit.Summary = buildAuditSummary(audit)
	return audit
}

// RunVideoFramesAudit performs pixel forensics + a single batched WinRT OCR pass across all extracted video frames.
func RunVideoFramesAudit(ctx context.Context, framePaths []string, frameTimes []float64, frameImgs []image.Image) *VisualAudit {
	return RunVideoFramesAuditWithLimit(ctx, framePaths, frameTimes, frameImgs, 40)
}

func RunVideoFramesAuditWithLimit(ctx context.Context, framePaths []string, frameTimes []float64, frameImgs []image.Image, maxOCRLines int) *VisualAudit {
	ocrMap, ocrOK := batchOCRFiles(ctx, framePaths)
	var allPriv, allLay []string
	frames := make([]FrameAudit, 0, len(framePaths))
	darkSlides := 0

	for i, fp := range framePaths {
		im := frameImgs[i]
		avg, dark, light := AnalyzePixels(im)
		b := im.Bounds()
		label := formatTimeShort(frameTimes[i])
		fa := FrameAudit{
			Label:           label,
			TimeSec:         math.Round(frameTimes[i]*10) / 10,
			Width:           b.Dx(),
			Height:          b.Dy(),
			AvgLuminance:    avg,
			DarkPixelRatio:  dark,
			LightPixelRatio: light,
		}
		if dark >= 0.82 {
			darkSlides++
			fa.Warnings = append(fa.Warnings, fmt.Sprintf("dark_ppt_slide(%.0f%% dark pixels)", dark*100))
		}
		pWarn, lWarn := evaluateFrameBoxes(&fa, ocrMap[fp], maxOCRLines)
		for _, w := range pWarn {
			allPriv = append(allPriv, fmt.Sprintf("[%s] %s", label, w))
		}
		for _, w := range lWarn {
			allLay = append(allLay, fmt.Sprintf("[%s] %s", label, w))
		}
		frames = append(frames, fa)
	}

	if len(frames) >= 3 && darkSlides >= len(frames)/2 {
		allLay = append(allLay, fmt.Sprintf("high_dark_slide_ratio: %d/%d sampled frames are >82%% solid dark background (feels like plain black-bg slides)", darkSlides, len(frames)))
	}

	audit := &VisualAudit{
		Mode:            "video_frames",
		OCREnabled:      ocrOK,
		Frames:          frames,
		PrivacyWarnings: dedupStrings(allPriv),
		LayoutWarnings:  dedupStrings(allLay),
	}
	audit.Summary = buildAuditSummary(audit)
	return audit
}

func evaluateFrameBoxes(fa *FrameAudit, boxes []OCRBox, maxOCRLines int) (privWarnings, layoutWarnings []string) {
	if len(boxes) == 0 {
		return nil, nil
	}
	if maxOCRLines <= 0 {
		maxOCRLines = 40
	}
	if maxOCRLines > 120 {
		maxOCRLines = 120
	}

	userName := strings.ToLower(strings.TrimSpace(os.Getenv("USERNAME")))
	lines := make([]string, 0, minInt(maxOCRLines, len(boxes)))
	totalLines := 0
	for _, bx := range boxes {
		txt := strings.TrimSpace(bx.Text)
		if txt == "" {
			continue
		}
		totalLines++
		if len(lines) < maxOCRLines {
			lines = append(lines, txt)
		}
		low := strings.ToLower(txt)
		compact := strings.NewReplacer(" ", "", "：", ":", "／", "/", "＼", `\`).Replace(low)

		// 1. Privacy / local path leak check (normalized for OCR spacing/full-width punctuation)
		if userName != "" && len(userName) >= 3 && strings.Contains(compact, userName) {
			privWarnings = append(privWarnings, "visible_username_in_frame: "+truncateAudit(txt, 80))
		}
		if (strings.Contains(compact, `c:\users\`) || strings.Contains(compact, `d:\`)) && !strings.Contains(compact, `\demo`) && !strings.Contains(compact, `\projects`) {
			privWarnings = append(privWarnings, "visible_local_path: "+truncateAudit(txt, 80))
		}
		if strings.Contains(compact, "config.json") || strings.Contains(compact, ".ps1") || strings.Contains(compact, "build_") {
			privWarnings = append(privWarnings, "visible_internal_script_or_config: "+truncateAudit(txt, 80))
		}

		// 2. Edge clipping check (text pushed right against top/bottom edge)
		if bx.Y+bx.H > 0.965 && len([]rune(txt)) >= 4 {
			layoutWarnings = append(layoutWarnings, "bottom_edge_clipping_or_subtitle_overlap: "+truncateAudit(txt, 60))
		}
	}
	fa.OCRTotalLines = totalLines
	fa.OCRTextSample = lines

	// 3. Double-exposure / ghosting / overlapping text check:
	// Detect near-identical text boxes whose vertical/horizontal bounding boxes actually collide
	// or sit within 1.35x line height of each other (distinguishing true blend-ghosting from clean table rows).
	overlapCount := 0
	for i := 0; i < len(boxes); i++ {
		ti := normalizeOCRToken(boxes[i].Text)
		if len(ti) < 4 {
			continue
		}
		for j := i + 1; j < len(boxes); j++ {
			tj := normalizeOCRToken(boxes[j].Text)
			if len(tj) < 4 {
				continue
			}
			dx := math.Abs(boxes[i].X - boxes[j].X)
			dy := math.Abs(boxes[i].Y - boxes[j].Y)
			maxH := math.Max(boxes[i].H, boxes[j].H)
			if maxH <= 0 {
				maxH = 0.015
			}
			// True vertical overlap or tight ghost-echo (excluding clean multi-row tables)
			if dx < 0.05 && dy > 0.001 && dy < maxH*1.45 && (ti == tj || (len(ti) >= 6 && (strings.Contains(ti, tj) || strings.Contains(tj, ti)))) {
				overlapCount++
			}
		}
	}
	if overlapCount >= 2 {
		w := fmt.Sprintf("ghosting_or_overlapping_text_detected (%d colliding duplicate/blended text regions — check for alpha-blend scroll ghosting or overlapping UI)", overlapCount)
		fa.Warnings = append(fa.Warnings, w)
		layoutWarnings = append(layoutWarnings, w)
	}

	if len(privWarnings) > 0 {
		fa.Warnings = append(fa.Warnings, fmt.Sprintf("privacy_leaks(%d)", len(privWarnings)))
	}
	return privWarnings, layoutWarnings
}

func normalizeOCRToken(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.ReplaceAll(s, " ", "")
	return s
}

func truncateAudit(s string, maxRunes int) string {
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes]) + "..."
}

func dedupStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

func buildAuditSummary(a *VisualAudit) string {
	if len(a.PrivacyWarnings) == 0 && len(a.LayoutWarnings) == 0 {
		return fmt.Sprintf("Checked %d frame(s) via pixel+OCR audit: no obvious ghosting, edge clipping, or local path leaks detected.", len(a.Frames))
	}
	return fmt.Sprintf("Checked %d frame(s): found %d privacy warning(s) and %d layout/visual warning(s) — review warnings carefully before delivering to user.",
		len(a.Frames), len(a.PrivacyWarnings), len(a.LayoutWarnings))
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
