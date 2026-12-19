package media

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gemini-mcp-hub/internal/config"
	"gemini-mcp-hub/internal/logger"
	"gemini-mcp-hub/internal/security"
)

func createTestPNG(t *testing.T, path string, w, h int) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{uint8(x % 256), uint8(y % 256), 200, 255})
		}
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
}

func TestInspectImageAndPreviewStore(t *testing.T) {
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "config.json")
	cfgMgr, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	_ = cfgMgr.Update(func(c *config.Config) {
		c.AllowedRoots = []string{tmp}
		c.DefaultWorkspaceDir = tmp
		c.RelayBaseURL = "https://gemini-mcp-relay.demo.workers.dev"
	})
	log, err := logger.New(filepath.Join(tmp, "logs"), "info", 5, 2, false)
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	guard := security.NewGuard(cfgMgr)
	store := NewStore(cfgMgr, log, guard)

	imgPath := filepath.Join(tmp, "demo_big.png")
	createTestPNG(t, imgPath, 1800, 900)

	// 1. Visual inspection downscales cleanly
	insp, err := InspectImage(context.Background(), imgPath, 900)
	if err != nil {
		t.Fatalf("InspectImage failed: %v", err)
	}
	if insp.OrigW != 1800 || insp.OrigH != 900 || insp.OutW != 900 || insp.OutH != 450 {
		t.Fatalf("unexpected dimensions: %+v", insp)
	}
	decoded, err := base64.StdEncoding.DecodeString(insp.Base64)
	if err != nil || len(decoded) < 100 {
		t.Fatalf("invalid base64 output: len=%d err=%v", len(decoded), err)
	}

	// 2. Register & URLs
	item, err := store.Register(imgPath, "Demo Render", insp.OrigW, insp.OrigH, "")
	if err != nil {
		t.Fatalf("Register failed: %v", err)
	}
	urls := store.BuildURLs(item)
	if !strings.HasPrefix(urls.PublicView, "https://gemini-mcp-relay.demo.workers.dev/v/") {
		t.Fatalf("unexpected publicView: %s", urls.PublicView)
	}

	// 3. Preview HTML page
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/v/"+item.Token, nil)
	store.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "作品预览") {
		t.Fatalf("preview HTML failed: code=%d", rec.Code)
	}

	// 4. Meta JSON hides local path on non-loopback host OR when proxied via X-Forwarded-Host
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/v/"+item.Token+"/meta", nil)
	req.Host = "127.0.0.1:28790"
	req.Header.Set("X-Forwarded-Host", "gemini-mcp-relay.demo.workers.dev")
	req.Header.Set("X-Forwarded-Proto", "https")
	store.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("meta failed: code=%d", rec.Code)
	}
	var meta map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &meta); err != nil {
		t.Fatal(err)
	}
	if _, leaked := meta["path"]; leaked {
		t.Fatalf("meta should NOT leak local filesystem path when proxied through tunnel!")
	}
	if meta["isLoopback"] != false {
		t.Fatalf("expected isLoopback=false for proxied request, got %v", meta["isLoopback"])
	}
	if rawU, _ := meta["rawUrl"].(string); !strings.Contains(rawU, "?v=") {
		t.Fatalf("expected cache-busting ?v= query param in rawUrl, got %q", rawU)
	}

	// 5. Raw file supports HTTP 206 Range streaming and no-cache revalidation header
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/v/"+item.Token+"/raw/demo_big.png", nil)
	req.Header.Set("Range", "bytes=0-127")
	store.ServeHTTP(rec, req)
	if rec.Code != http.StatusPartialContent || rec.Body.Len() != 128 {
		t.Fatalf("range request failed: code=%d len=%d", rec.Code, rec.Body.Len())
	}
	if cc := rec.Header().Get("Cache-Control"); !strings.Contains(cc, "no-cache") {
		t.Fatalf("expected no-cache Cache-Control on raw media, got %q", cc)
	}

	// 5b. InspectImageWithOptions(includeAudit=false) skips audit cleanly
	noAuditInsp, err := InspectImageWithOptions(context.Background(), imgPath, 900, false, 40)
	if err != nil || noAuditInsp.Audit != nil {
		t.Fatalf("expected nil audit when includeAudit=false, got err=%v audit=%+v", err, noAuditInsp.Audit)
	}

	// 6. Revoke token -> 404
	store.Delete(item.Token)
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/v/"+item.Token, nil)
	store.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 after delete, got %d", rec.Code)
	}
}
