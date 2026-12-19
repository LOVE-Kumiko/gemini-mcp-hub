package admin

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image/jpeg"
	"image/png"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gorilla/websocket"

	"gemini-mcp-hub/internal/media"
)

//go:embed live.html
var liveHTML []byte

type liveCDPTarget struct {
	ID                   string `json:"id"`
	Title                string `json:"title"`
	Type                 string `json:"type"`
	URL                  string `json:"url"`
	WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
}

func (a *Server) fetchLiveCDPTabs(ctx context.Context) []liveCDPTarget {
	base := strings.TrimRight(a.cfgMgr.Get().ChromeDebugURL, "/")
	if base == "" {
		base = "http://127.0.0.1:9222"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/json/list", nil)
	if err != nil {
		return nil
	}
	resp, err := (&http.Client{Timeout: 800 * time.Millisecond}).Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	var raw []liveCDPTarget
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		return nil
	}
	var pages []liveCDPTarget
	for _, t := range raw {
		if t.Type == "page" && t.WebSocketDebuggerURL != "" {
			pages = append(pages, t)
		}
	}
	return pages
}

type liveCDPConn struct {
	wsURL string
	conn  *websocket.Conn
	seq   int
}

func dialLiveCDP(ctx context.Context, wsURL string) (*liveCDPConn, error) {
	tctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	conn, _, err := websocket.DefaultDialer.DialContext(tctx, wsURL, nil)
	if err != nil {
		return nil, err
	}
	return &liveCDPConn{wsURL: wsURL, conn: conn}, nil
}

func (c *liveCDPConn) close() {
	if c != nil && c.conn != nil {
		_ = c.conn.Close()
	}
}

func (c *liveCDPConn) call(method string, params map[string]any, timeout time.Duration) (json.RawMessage, error) {
	c.seq++
	id := c.seq
	if params == nil {
		params = map[string]any{}
	}
	_ = c.conn.SetWriteDeadline(time.Now().Add(timeout))
	if err := c.conn.WriteJSON(map[string]any{"id": id, "method": method, "params": params}); err != nil {
		return nil, err
	}
	_ = c.conn.SetReadDeadline(time.Now().Add(timeout))
	for {
		var msg struct {
			ID     int             `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := c.conn.ReadJSON(&msg); err != nil {
			return nil, err
		}
		if msg.ID != id {
			continue
		}
		if msg.Error != nil {
			return nil, errors.New(msg.Error.Message)
		}
		return msg.Result, nil
	}
}

func (c *liveCDPConn) captureJPEG(quality int) ([]byte, int, int, error) {
	// Capture directly from compositor surface without Page.bringToFront (zero foreground focus steal!)
	raw, err := c.call("Page.captureScreenshot", map[string]any{
		"format":      "jpeg",
		"quality":     quality,
		"fromSurface": true,
	}, 3*time.Second)
	if err != nil {
		return nil, 0, 0, err
	}
	var parsed struct {
		Data string `json:"data"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil || parsed.Data == "" {
		return nil, 0, 0, errors.New("empty screenshot")
	}
	jpg, err := base64.StdEncoding.DecodeString(parsed.Data)
	if err != nil {
		return nil, 0, 0, err
	}
	// Query logical CSS viewport size so mouse click takeover coordinates map 1:1 even under 2x DPR
	vw, vh := 1280, 900
	if evRaw, eErr := c.call("Runtime.evaluate", map[string]any{
		"expression":    `({w: window.innerWidth||1280, h: window.innerHeight||900})`,
		"returnByValue": true,
	}, 800*time.Millisecond); eErr == nil {
		var w struct {
			Result struct {
				Value struct {
					W int `json:"w"`
					H int `json:"h"`
				} `json:"value"`
			} `json:"result"`
		}
		if json.Unmarshal(evRaw, &w) == nil && w.Result.Value.W > 0 && w.Result.Value.H > 0 {
			vw, vh = w.Result.Value.W, w.Result.Value.H
		}
	}
	return jpg, vw, vh, nil
}

func (a *Server) resolveLiveSource(ctx context.Context, requested string) (string, *liveCDPTarget) {
	req := strings.ToLower(strings.TrimSpace(requested))
	tabs := a.fetchLiveCDPTabs(ctx)
	var activeTab *liveCDPTarget
	for i := range tabs {
		u := strings.ToLower(tabs[i].URL)
		if strings.Contains(u, "127.0.0.1:28791/live") || strings.Contains(u, "localhost:28791/live") {
			continue
		}
		if activeTab == nil {
			activeTab = &tabs[i]
		}
		if u != "" && u != "about:blank" {
			activeTab = &tabs[i]
			break
		}
	}
	sbWinCount := 0
	if a.sandbox != nil {
		if st := a.sandbox.Status(); st != nil {
			if wc, ok := st["windowCount"].(int); ok {
				sbWinCount = wc
			}
		}
	}

	switch req {
	case "browser":
		if activeTab != nil {
			return "browser", activeTab
		}
		return "idle", nil
	case "sandbox":
		if a.sandbox != nil && sbWinCount > 0 {
			return "sandbox", nil
		}
		return "idle", nil
	default: // "auto"
		if activeTab != nil && activeTab.URL != "" && activeTab.URL != "about:blank" {
			return "browser", activeTab
		}
		if a.sandbox != nil && sbWinCount > 0 {
			return "sandbox", nil
		}
		if activeTab != nil {
			return "browser", activeTab
		}
		return "idle", nil
	}
}

func (a *Server) captureSandboxJPEG() ([]byte, int, int, error) {
	if a.sandbox == nil {
		return nil, 0, 0, errors.New("sandbox unavailable")
	}
	pngBytes, cw, ch, err := a.sandbox.CaptureCanvas(0, false, 1280)
	if err != nil {
		return nil, 0, 0, err
	}
	img, err := png.Decode(bytes.NewReader(pngBytes))
	if err != nil {
		return nil, 0, 0, err
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 80}); err != nil {
		return nil, 0, 0, err
	}
	return buf.Bytes(), cw, ch, nil
}

func (a *Server) handleLivePage(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", "frame-ancestors 'self' chrome-extension: edge-extension: http://127.0.0.1:* http://localhost:*")
	_, _ = w.Write(liveHTML)
}

func (a *Server) handleLiveState(w http.ResponseWriter, r *http.Request) {
	reqSrc := r.URL.Query().Get("source")
	src, tab := a.resolveLiveSource(r.Context(), reqSrc)

	tabs := a.fetchLiveCDPTabs(r.Context())
	var sbStatus map[string]any
	if a.sandbox != nil {
		sbStatus = a.sandbox.Status()
	}

	recent := a.log.Recent("ALL", "", 20)
	activity := make([]map[string]any, 0, 4)
	for i := len(recent) - 1; i >= 0 && len(activity) < 4; i-- {
		e := recent[i]
		if e.Component == "tool" || e.Component == "browser" || e.Component == "sandbox" {
			activity = append(activity, map[string]any{
				"time":        e.Time,
				"level":       e.Level,
				"component":   e.Component,
				"msg":         e.Message,
				"duration_ms": e.DurationMs,
			})
		}
	}

	a.liveMu.RLock()
	lw, lh := a.liveW, a.liveH
	a.liveMu.RUnlock()

	out := map[string]any{
		"ok":             true,
		"activeSource":   src,
		"browserActive":  len(tabs) > 0,
		"browserTabs":    len(tabs),
		"sandbox":        sbStatus,
		"width":          lw,
		"height":         lh,
		"recentActivity": activity,
	}
	if tab != nil {
		out["browserTitle"] = tab.Title
		out["browserUrl"] = tab.URL
	}
	w.Header().Set("Access-Control-Allow-Origin", "*")
	writeJSON(w, out)
}

func (a *Server) handleLiveFrame(w http.ResponseWriter, r *http.Request) {
	src, tab := a.resolveLiveSource(r.Context(), r.URL.Query().Get("source"))
	var (
		jpg []byte
		cw  int
		ch  int
		err error
	)
	switch src {
	case "browser":
		conn, derr := dialLiveCDP(r.Context(), tab.WebSocketDebuggerURL)
		if derr != nil {
			http.Error(w, derr.Error(), http.StatusServiceUnavailable)
			return
		}
		defer conn.close()
		jpg, cw, ch, err = conn.captureJPEG(78)
	case "sandbox":
		jpg, cw, ch, err = a.captureSandboxJPEG()
	default:
		http.Error(w, "no active background browser or sandbox desktop", http.StatusNoContent)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	a.liveMu.Lock()
	a.liveW, a.liveH = cw, ch
	a.liveMu.Unlock()

	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Live-Source", src)
	w.Header().Set("X-Live-Width", fmt.Sprint(cw))
	w.Header().Set("X-Live-Height", fmt.Sprint(ch))
	_, _ = w.Write(jpg)
}

// handleLiveStream serves a low-latency multipart/x-mixed-replace MJPEG stream (~4-5 FPS while active,
// zero CPU the instant the client disconnects).
func (a *Server) handleLiveStream(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	reqSrc := r.URL.Query().Get("source")
	w.Header().Set("Content-Type", "multipart/x-mixed-replace; boundary=gmhframe")
	w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate")
	w.Header().Set("Pragma", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	ctx := r.Context()
	var cdp *liveCDPConn
	defer func() {
		if cdp != nil {
			cdp.close()
		}
	}()

	writeFrame := func(jpg []byte) bool {
		hdr := fmt.Sprintf("--gmhframe\r\nContent-Type: image/jpeg\r\nContent-Length: %d\r\n\r\n", len(jpg))
		if _, err := w.Write([]byte(hdr)); err != nil {
			return false
		}
		if _, err := w.Write(jpg); err != nil {
			return false
		}
		if _, err := w.Write([]byte("\r\n")); err != nil {
			return false
		}
		flusher.Flush()
		return true
	}

	for {
		if ctx.Err() != nil {
			return
		}
		t0 := time.Now()
		src, tab := a.resolveLiveSource(ctx, reqSrc)

		var (
			jpg []byte
			cw  int
			ch  int
			err error
		)

		switch src {
		case "browser":
			if cdp == nil || cdp.wsURL != tab.WebSocketDebuggerURL {
				if cdp != nil {
					cdp.close()
					cdp = nil
				}
				cdp, err = dialLiveCDP(ctx, tab.WebSocketDebuggerURL)
			}
			if err == nil && cdp != nil {
				jpg, cw, ch, err = cdp.captureJPEG(75)
				if err != nil {
					cdp.close()
					cdp = nil
				}
			}
		case "sandbox":
			if cdp != nil {
				cdp.close()
				cdp = nil
			}
			jpg, cw, ch, err = a.captureSandboxJPEG()
		default:
			if cdp != nil {
				cdp.close()
				cdp = nil
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(750 * time.Millisecond):
			}
			continue
		}

		if err == nil && len(jpg) > 0 {
			a.liveMu.Lock()
			a.liveW, a.liveH = cw, ch
			a.liveMu.Unlock()
			if !writeFrame(jpg) {
				return
			}
		}

		// Target ~4.5 FPS (220ms/frame) so motion feels smooth while CPU stays minimal
		elapsed := time.Since(t0)
		wait := 220*time.Millisecond - elapsed
		if wait < 40*time.Millisecond {
			wait = 40 * time.Millisecond
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

func (a *Server) handleLiveInput(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST required", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Source string  `json:"source"`
		Action string  `json:"action"` // click, scroll, type, key, navigate, back, reload
		X      float64 `json:"x"`
		Y      float64 `json:"y"`
		DeltaY float64 `json:"deltaY"`
		Text   string  `json:"text"`
		Key    string  `json:"key"`
		URL    string  `json:"url"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	src, tab := a.resolveLiveSource(r.Context(), body.Source)
	switch src {
	case "browser":
		conn, err := dialLiveCDP(r.Context(), tab.WebSocketDebuggerURL)
		if err != nil {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		defer conn.close()
		switch strings.ToLower(body.Action) {
		case "click":
			_, _ = conn.call("Input.dispatchMouseEvent", map[string]any{"type": "mouseMoved", "x": body.X, "y": body.Y}, 2*time.Second)
			_, _ = conn.call("Input.dispatchMouseEvent", map[string]any{"type": "mousePressed", "x": body.X, "y": body.Y, "button": "left", "clickCount": 1}, 2*time.Second)
			_, _ = conn.call("Input.dispatchMouseEvent", map[string]any{"type": "mouseReleased", "x": body.X, "y": body.Y, "button": "left", "clickCount": 1}, 2*time.Second)
		case "scroll":
			_, _ = conn.call("Input.dispatchMouseEvent", map[string]any{"type": "mouseWheel", "x": body.X, "y": body.Y, "deltaX": 0, "deltaY": body.DeltaY}, 2*time.Second)
		case "type":
			if body.Text != "" {
				_, _ = conn.call("Input.insertText", map[string]any{"text": body.Text}, 2*time.Second)
			}
		case "key":
			k := body.Key
			vkMap := map[string]int{"Enter": 13, "Backspace": 8, "Tab": 9, "Escape": 27, "ArrowUp": 38, "ArrowDown": 40, "ArrowLeft": 37, "ArrowRight": 39, " ": 32}
			vk := vkMap[k]
			pDown := map[string]any{"type": "rawKeyDown", "key": k, "windowsVirtualKeyCode": vk}
			pUp := map[string]any{"type": "keyUp", "key": k, "windowsVirtualKeyCode": vk}
			_, _ = conn.call("Input.dispatchKeyEvent", pDown, 2*time.Second)
			if k == "Enter" {
				_, _ = conn.call("Input.dispatchKeyEvent", map[string]any{"type": "char", "text": "\r"}, 2*time.Second)
			}
			_, _ = conn.call("Input.dispatchKeyEvent", pUp, 2*time.Second)
		case "navigate":
			u := strings.TrimSpace(body.URL)
			if u != "" {
				if !strings.Contains(u, "://") {
					u = "https://" + u
				}
				_, _ = conn.call("Page.navigate", map[string]any{"url": u}, 5*time.Second)
			}
		case "back":
			_, _ = conn.call("Runtime.evaluate", map[string]any{"expression": "history.back()"}, 2*time.Second)
		case "reload":
			_, _ = conn.call("Page.reload", nil, 3*time.Second)
		}
		writeJSON(w, map[string]any{"ok": true, "source": "browser", "action": body.Action})

	case "sandbox":
		if a.sandbox == nil {
			http.Error(w, "sandbox unavailable", http.StatusServiceUnavailable)
			return
		}
		var err error
		switch strings.ToLower(body.Action) {
		case "click":
			_, err = a.sandbox.Interact(0, "click", map[string]any{"x": int(body.X), "y": int(body.Y)})
		case "type":
			_, err = a.sandbox.Interact(0, "type_text", map[string]any{"text": body.Text})
		case "key":
			_, err = a.sandbox.Interact(0, "key", map[string]any{"key": strings.ToLower(body.Key)})
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(w, map[string]any{"ok": true, "source": "sandbox", "action": body.Action})

	default:
		http.Error(w, "no active computer-use session", http.StatusConflict)
	}
}

func (a *Server) handleLiveStop(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST required", http.StatusMethodNotAllowed)
		return
	}
	// 1. Gracefully close CDP debug browser if running
	closedBrowser := false
	base := strings.TrimRight(a.cfgMgr.Get().ChromeDebugURL, "/")
	if base == "" {
		base = "http://127.0.0.1:9222"
	}
	if resp, err := (&http.Client{Timeout: 1200 * time.Millisecond}).Get(base + "/json/version"); err == nil {
		var ver struct {
			WS string `json:"webSocketDebuggerUrl"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&ver)
		resp.Body.Close()
		if ver.WS != "" {
			if c, cerr := dialLiveCDP(r.Context(), ver.WS); cerr == nil {
				_, _ = c.call("Browser.close", nil, 2*time.Second)
				c.close()
				closedBrowser = true
			}
		}
	}
	// 2. Kill all tracked sandbox processes
	killed := 0
	if a.sandbox != nil {
		killed = a.sandbox.CloseAll()
	}
	a.log.Warn("live", "Emergency stop triggered from Live Monitor", map[string]any{
		"closedBrowser": closedBrowser,
		"killedSandbox": killed,
	})
	writeJSON(w, map[string]any{"ok": true, "closedBrowser": closedBrowser, "killedSandbox": killed})
}

const extManifestJSON = `{
  "manifest_version": 3,
  "name": "Gemini MCP Hub · Computer Use Side Panel",
  "version": "1.0.0",
  "description": "Watch and take over Gemini's background browser & isolated desktop live in a native right-hand Chrome/Edge Side Panel (zero foreground interference).",
  "permissions": ["sidePanel"],
  "host_permissions": ["http://127.0.0.1:28791/*"],
  "icons": {
    "128": "icon.png"
  },
  "action": {
    "default_title": "打开 Gemini Computer Use 实时侧边栏 (Alt+G)",
    "default_icon": {
      "128": "icon.png"
    }
  },
  "side_panel": {
    "default_path": "sidepanel.html"
  },
  "background": {
    "service_worker": "background.js"
  },
  "commands": {
    "_execute_action": {
      "suggested_key": {
        "default": "Alt+G"
      },
      "description": "Toggle Gemini Computer Use Live Side Panel"
    }
  }
}
`

const extBackgroundJS = `chrome.sidePanel
  .setPanelBehavior({ openPanelOnActionClick: true })
  .catch(() => {});
`

const extSidepanelHTML = `<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="UTF-8" />
<meta name="viewport" content="width=device-width, initial-scale=1.0" />
<title>Gemini Computer Use Side Panel</title>
<style>
  html, body {
    margin: 0; padding: 0; width: 100%; height: 100%; overflow: hidden;
    background: #0b1020; color: #eef4ff;
    font: 13px/1.5 "Microsoft YaHei UI", "Segoe UI", system-ui, sans-serif;
  }
  iframe { width: 100%; height: 100%; border: 0; display: none; }
  .offline {
    height: 100%; display: flex; flex-direction: column;
    align-items: center; justify-content: center; gap: 12px;
    text-align: center; padding: 24px;
  }
  .offline img { width: 64px; height: 64px; border-radius: 50%; border: 2px solid #60a5fa; }
  .offline p { color: #9eb1d6; font-size: 12.5px; max-width: 280px; margin: 0; }
  .btn {
    border: 0; border-radius: 10px; padding: 8px 16px; cursor: pointer;
    background: linear-gradient(135deg, #60a5fa, #818cf8); color: #fff;
    font: 600 12.5px/1 inherit;
  }
</style>
</head>
<body>
  <iframe id="liveFrame" allow="clipboard-read; clipboard-write"></iframe>
  <div class="offline" id="offlineBox">
    <img src="icon.png" alt="Gemini MCP Hub" />
    <strong>正在连接本机 Gemini MCP Hub...</strong>
    <p>请确认本机 <code>gemini-mcp-hub.exe</code> 已启动（监听 <code>127.0.0.1:28791</code>）。</p>
    <button class="btn" id="retryBtn">重新连接</button>
  </div>
  <script src="sidepanel.js"></script>
</body>
</html>
`

const extSidepanelJS = `const LIVE_URL = "http://127.0.0.1:28791/live";
const STATE_URL = "http://127.0.0.1:28791/api/live/state";
const frame = document.getElementById("liveFrame");
const offline = document.getElementById("offlineBox");
const retryBtn = document.getElementById("retryBtn");
let connected = false;
async function checkHub() {
  try {
    const ctrl = new AbortController();
    const t = setTimeout(() => ctrl.abort(), 1500);
    const r = await fetch(STATE_URL, { signal: ctrl.signal, cache: "no-store" });
    clearTimeout(t);
    if (r.ok) {
      if (!connected) {
        connected = true;
        frame.src = LIVE_URL;
        frame.style.display = "block";
        offline.style.display = "none";
      }
      return;
    }
  } catch (e) {}
  if (connected) {
    connected = false;
    frame.removeAttribute("src");
    frame.style.display = "none";
    offline.style.display = "flex";
  }
}
retryBtn.addEventListener("click", checkHub);
checkHub();
setInterval(checkHub, 4000);
`

// EnsureChromeExtension extracts the embedded Chrome/Edge Side Panel extension into <dataDir>/chrome-extension.
func (a *Server) EnsureChromeExtension() (string, error) {
	extDir := filepath.Join(a.cfgMgr.DataDir(), "chrome-extension")
	if err := os.MkdirAll(extDir, 0o755); err != nil {
		return "", err
	}
	files := map[string][]byte{
		"manifest.json":  []byte(extManifestJSON),
		"background.js":  []byte(extBackgroundJS),
		"sidepanel.html": []byte(extSidepanelHTML),
		"sidepanel.js":   []byte(extSidepanelJS),
		"icon.png":       geminiChanPNG,
	}
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(extDir, name), data, 0o644); err != nil {
			return "", err
		}
	}
	return extDir, nil
}

func (a *Server) handleOpenExtensionDir(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST required", http.StatusMethodNotAllowed)
		return
	}
	extDir, err := a.EnsureChromeExtension()
	if err != nil {
		http.Error(w, "failed to extract chrome-extension: "+err.Error(), http.StatusInternalServerError)
		return
	}
	if err := media.OpenLocalFile(extDir, false); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{"ok": true, "path": extDir})
}
