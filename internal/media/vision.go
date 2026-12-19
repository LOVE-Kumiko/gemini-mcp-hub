package media

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// ReviewWithVisionAPI sends an inspection image (or video storyboard contact-sheet)
// to the Gemini Vision REST API when an optional visionApiKey (or GEMINI_API_KEY env var) is configured.
// This lets text-only MCP hosts receive true multimodal visual & aesthetic critiques.
func ReviewWithVisionAPI(ctx context.Context, apiKey, model, kind, b64Data, mimeType string) (string, error) {
	key := strings.TrimSpace(apiKey)
	if key == "" {
		key = strings.TrimSpace(os.Getenv("GEMINI_API_KEY"))
	}
	if key == "" {
		return "", nil
	}
	if strings.TrimSpace(model) == "" {
		model = "gemini-2.5-flash"
	}
	if b64Data == "" {
		return "", nil
	}

	prompt := "You are a strict visual QA inspector. Inspect this image carefully and return a concise structured report (in Chinese, max 220 words):\n" +
		"1. 画面内容与排版：客观描述看到了什么元素、整体配色与清晰度。\n" +
		"2. 视觉瑕疵排查：逐项检查是否有文字乱码/方块、叠化重影、字幕遮挡画面、边缘裁切、图标/头像比例异常，或意外暴露用户真实本机路径/私人文件。\n" +
		"3. 验收结论：通过 / 建议修复（若需修复请给出具体位置与修改建议）。"
	if kind == "video" {
		prompt = "You are a strict video QA inspector reviewing a multi-frame timestamped video storyboard contact sheet. Return a concise structured report (in Chinese, max 260 words):\n" +
			"1. 各时间戳画面内容与风格一致性（是否大面积单调纯黑底PPT？开/结尾风格是否统一？）。\n" +
			"2. 视觉瑕疵排查：逐帧检查是否有滚动叠化重影/双影文字、底部字幕遮挡正文、元素裁切、方块头像、或意外暴露本机私密路径/内部脚本名。\n" +
			"3. 验收结论：通过 / 建议修复（标明具体时间戳与修改动作）。"
	}

	reqBody := map[string]any{
		"contents": []map[string]any{
			{
				"parts": []map[string]any{
					{"text": prompt},
					{"inline_data": map[string]any{"mime_type": mimeType, "data": b64Data}},
				},
			},
		},
		"generationConfig": map[string]any{
			"temperature":     0.2,
			"maxOutputTokens": 600,
		},
	}
	rawBody, err := json.Marshal(reqBody)
	if err != nil {
		return "", err
	}

	endpoint := fmt.Sprintf("https://generativelanguage.googleapis.com/v1beta/models/%s:generateContent", strings.TrimPrefix(model, "models/"))
	tctx, cancel := context.WithTimeout(ctx, 18*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(tctx, http.MethodPost, endpoint, bytes.NewReader(rawBody))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-goog-api-key", key)

	client := &http.Client{Timeout: 20 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("vision API HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(respBytes)))
	}

	var parsed struct {
		Candidates []struct {
			Content struct {
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
	}
	if err := json.Unmarshal(respBytes, &parsed); err != nil {
		return "", err
	}
	var out strings.Builder
	for _, c := range parsed.Candidates {
		for _, p := range c.Content.Parts {
			if strings.TrimSpace(p.Text) != "" {
				if out.Len() > 0 {
					out.WriteString("\n")
				}
				out.WriteString(strings.TrimSpace(p.Text))
			}
		}
	}
	return out.String(), nil
}
