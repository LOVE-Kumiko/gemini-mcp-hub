package admin

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gemini-mcp-hub/internal/config"
	"gemini-mcp-hub/internal/logger"
	"gemini-mcp-hub/internal/sandbox"
)

type mockTaskProvider struct {
	stoppedKind string
	stoppedID   string
}

func (m *mockTaskProvider) TaskSnapshot() map[string]any {
	return map[string]any{
		"shellJobs": []map[string]any{
			{"id": "job-1", "label": "go test ./...", "status": "running", "durationMs": int64(1200), "cwd": "C:\\demo", "stdout": "running\n", "stderr": ""},
			{"id": "job-2", "label": "echo done", "status": "done", "durationMs": int64(50), "cwd": "C:\\demo", "stdout": "done\n", "stderr": ""},
		},
		"terminals": []map[string]any{
			{"id": "term-1", "shell": "powershell", "cwd": "C:\\demo"},
		},
		"agents": []map[string]any{
			{"id": "agy-1", "prompt": "build feature", "status": "running", "cwd": "C:\\demo", "output": "working"},
		},
	}
}

func (m *mockTaskProvider) StopTask(kind, id string) error {
	m.stoppedKind = kind
	m.stoppedID = id
	return nil
}

func TestEncodeLiveFramePacketRoundtrip(t *testing.T) {
	payload := []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A, 1, 2, 3, 4}
	pkt := encodeLiveFramePacket(liveFramePayload{
		data:    payload,
		mime:    "image/png",
		w:       1440,
		h:       900,
		kind:    "browser",
		id:      "TAB-123",
		title:   "GitHub",
		url:     "https://github.com",
		quality: "lossless",
	})
	if len(pkt) <= 4+len(payload) {
		t.Fatalf("unexpected short packet: %d", len(pkt))
	}
	metaLen := binary.BigEndian.Uint32(pkt[:4])
	var meta map[string]any
	if err := json.Unmarshal(pkt[4:4+metaLen], &meta); err != nil {
		t.Fatalf("invalid meta JSON: %v", err)
	}
	if meta["mime"] != "image/png" || meta["id"] != "TAB-123" || meta["w"].(float64) != 1440 {
		t.Fatalf("unexpected meta: %+v", meta)
	}
	if !bytes.Equal(pkt[4+metaLen:], payload) {
		t.Fatalf("payload bytes mismatch")
	}
}

func TestEncodeRGBAForLiveAndAntiAliasedDownscale(t *testing.T) {
	// Create a 2000x1000 image with a crisp 1px horizontal white stroke at y=500
	img := image.NewRGBA(image.Rect(0, 0, 2000, 1000))
	for x := 0; x < 2000; x++ {
		img.SetRGBA(x, 500, color.RGBA{R: 255, G: 255, B: 255, A: 255})
	}

	// Area-averaged downscale to 1000px wide must preserve the thin white stroke (non-zero brightness)
	scaled := sandbox.DownscaleRGBA(img, 1000)
	if scaled.Bounds().Dx() != 1000 || scaled.Bounds().Dy() != 500 {
		t.Fatalf("unexpected scaled size: %v", scaled.Bounds())
	}
	c := scaled.RGBAAt(500, 250)
	if c.R < 100 {
		t.Fatalf("thin stroke lost during downscale: got R=%d", c.R)
	}

	// Test lossless PNG encoding
	pngData, mime, err := encodeRGBAForLive(scaled, "lossless")
	if err != nil || mime != "image/png" {
		t.Fatalf("lossless encode failed: mime=%q err=%v", mime, err)
	}
	if _, err := png.Decode(bytes.NewReader(pngData)); err != nil {
		t.Fatalf("invalid PNG output: %v", err)
	}

	// Test HD JPEG encoding
	jpgData, mime, err := encodeRGBAForLive(scaled, "hd")
	if err != nil || mime != "image/jpeg" {
		t.Fatalf("hd encode failed: mime=%q err=%v", mime, err)
	}
	if _, err := jpeg.Decode(bytes.NewReader(jpgData)); err != nil {
		t.Fatalf("invalid JPEG output: %v", err)
	}
}

func TestMultiTaskAPIs(t *testing.T) {
	dir := t.TempDir()
	cfgMgr, err := config.Load(dir + "/config.json")
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	// Point ChromeDebugURL to unused port so test never hits live host browser
	_ = cfgMgr.Update(func(c *config.Config) {
		c.ChromeDebugURL = "http://127.0.0.1:1"
	})
	log, err := logger.New(dir, "INFO", 5, 1, false)
	if err != nil {
		t.Fatalf("logger.New: %v", err)
	}
	defer log.Close()

	srv := New(cfgMgr, log, nil, nil, nil, nil, nil)
	tp := &mockTaskProvider{}
	srv.SetTaskProvider(tp)

	// 1. GET /api/live/tasks
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:28791/api/live/tasks", nil)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var snap struct {
		OK          bool             `json:"ok"`
		ActiveCount int              `json:"activeCount"`
		ShellJobs   []map[string]any `json:"shellJobs"`
		Terminals   []map[string]any `json:"terminals"`
		Agents      []map[string]any `json:"agents"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &snap); err != nil {
		t.Fatalf("unmarshal tasks: %v", err)
	}
	// 1 running shell job + 1 terminal + 1 running agent = 3 active
	if !snap.OK || snap.ActiveCount != 3 || len(snap.ShellJobs) != 2 || len(snap.Terminals) != 1 || len(snap.Agents) != 1 {
		t.Fatalf("unexpected task snapshot: %+v", snap)
	}

	// 2. POST /api/live/task/stop for single shell_job
	stopReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:28791/api/live/task/stop", strings.NewReader(`{"kind":"shell_job","id":"job-1"}`))
	stopRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(stopRec, stopReq)
	if stopRec.Code != http.StatusOK {
		t.Fatalf("expected 200 stop, got %d: %s", stopRec.Code, stopRec.Body.String())
	}
	if tp.stoppedKind != "shell_job" || tp.stoppedID != "job-1" {
		t.Fatalf("expected StopTask(shell_job, job-1), got (%q, %q)", tp.stoppedKind, tp.stoppedID)
	}
}
