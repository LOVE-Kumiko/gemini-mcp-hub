package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/gorilla/websocket"

	"gemini-mcp-hub/internal/mcp"
)

func writeFileDirect(p string, data []byte) error { return os.WriteFile(p, data, 0o600) }
func removeFileDirect(p string)                   { _ = os.Remove(p) }

func (b *Bundle) registerBrowserTools(s *mcp.Server) {
	s.Register(&mcp.ToolDef{
		Name:        "browser_control",
		Description: "Full Browser Computer Use via Chrome DevTools Protocol (auto-launches Chrome/Edge on port 9222 if needed). Best workflow: call 'annotate' to paint [1][2][3] numbered badges over every clickable button/input and get both an annotated screenshot + element list, then call 'click_id' or 'type_id' by element ID with 100% precision! Actions: list_tabs, new_tab, navigate, back, annotate, click_id, type_id, click_selector, type_selector, scroll, get_text, eval_js, screenshot.",
		InputSchema: schemaObj(map[string]any{
			"action":           schemaStr("One of: list_tabs, new_tab, navigate, back, annotate, click_id, type_id, click_selector, type_selector, scroll, get_text, eval_js, screenshot"),
			"url":              schemaStr("Target URL (for navigate / new_tab)"),
			"element_id":       schemaInt("Numeric badge ID returned by 'annotate' (for click_id / type_id)"),
			"selector":         schemaStr("CSS selector (for click_selector / type_selector)"),
			"text":             schemaStr("Text to type (for type_id / type_selector)"),
			"clear":            schemaBool("Clear existing input text before typing (default true)"),
			"submit":           schemaBool("Press Enter after typing (default false)"),
			"delta_y":          schemaInt("Vertical scroll pixels (positive=down, negative=up, default 600)"),
			"expression":       schemaStr("JavaScript expression (for eval_js)"),
			"tab_index":        schemaInt("Tab index from list_tabs (default 0)"),
			"screenshot_after": schemaBool("Capture updated screenshot after click/type/scroll (default false)"),
		}, []string{"action"}),
		Annotations: writeAnnot("Browser Computer Use (Set-of-Mark + CDP)"),
		Handler:     b.handleBrowserControl,
	})
}

type cdpTarget struct {
	ID                   string `json:"id"`
	Title                string `json:"title"`
	Type                 string `json:"type"`
	URL                  string `json:"url"`
	WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
}

func findChromiumBinary() string {
	candidates := []string{
		`C:\Program Files\Google\Chrome\Application\chrome.exe`,
		`C:\Program Files (x86)\Google\Chrome\Application\chrome.exe`,
		filepath.Join(os.Getenv("LOCALAPPDATA"), `Google\Chrome\Application\chrome.exe`),
		`C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe`,
		`C:\Program Files\Microsoft\Edge\Application\msedge.exe`,
	}
	for _, c := range candidates {
		if c != "" {
			if _, err := os.Stat(c); err == nil {
				return c
			}
		}
	}
	return ""
}

func (b *Bundle) tryFetchCDPTabsOnce(ctx context.Context, base string) ([]cdpTarget, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/json/list", nil)
	if err != nil {
		return nil, err
	}
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var targets []cdpTarget
	if err := json.NewDecoder(resp.Body).Decode(&targets); err != nil {
		return nil, err
	}
	var pages []cdpTarget
	for _, t := range targets {
		if t.Type == "page" && t.WebSocketDebuggerURL != "" {
			pages = append(pages, t)
		}
	}
	return pages, nil
}

func (b *Bundle) fetchCDPTabs(ctx context.Context) ([]cdpTarget, error) {
	base := strings.TrimRight(b.cfgMgr.Get().ChromeDebugURL, "/")
	if pages, err := b.tryFetchCDPTabsOnce(ctx, base); err == nil {
		return pages, nil
	}

	bin := findChromiumBinary()
	if bin == "" {
		return nil, fmt.Errorf("cannot connect to DevTools at %s and no Chrome/Edge executable was found", base)
	}
	profileDir := filepath.Join(b.cfgMgr.DataDir(), "browser-profile")
	_ = os.MkdirAll(profileDir, 0o755)
	b.log.Info("browser", "Auto-launching browser with remote debugging port 9222", map[string]any{"bin": filepath.Base(bin)})

	cmd := exec.Command(bin,
		"--remote-debugging-port=9222",
		"--user-data-dir="+profileDir,
		"--no-first-run",
		"--no-default-browser-check",
		"about:blank",
	)
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("failed to auto-launch browser: %w", err)
	}
	go func() { _ = cmd.Wait() }()

	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(400 * time.Millisecond):
		}
		if pages, err := b.tryFetchCDPTabsOnce(ctx, base); err == nil && len(pages) > 0 {
			return pages, nil
		}
	}
	return nil, fmt.Errorf("browser launched but DevTools port at %s did not respond in time", base)
}

type cdpSession struct {
	conn *websocket.Conn
	seq  int
}

func openCDPSession(ctx context.Context, wsURL string) (*cdpSession, error) {
	tctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	conn, _, err := websocket.DefaultDialer.DialContext(tctx, wsURL, nil)
	if err != nil {
		return nil, err
	}
	return &cdpSession{conn: conn}, nil
}

func (c *cdpSession) close() { _ = c.conn.Close() }

func (c *cdpSession) call(method string, params map[string]any) (json.RawMessage, error) {
	c.seq++
	id := c.seq
	if params == nil {
		params = map[string]any{}
	}
	if err := c.conn.WriteJSON(map[string]any{"id": id, "method": method, "params": params}); err != nil {
		return nil, err
	}
	_ = c.conn.SetReadDeadline(time.Now().Add(15 * time.Second))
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

func (c *cdpSession) evalValue(expr string) (any, error) {
	raw, err := c.call("Runtime.evaluate", map[string]any{
		"expression":    expr,
		"returnByValue": true,
		"awaitPromise":  true,
	})
	if err != nil {
		return nil, err
	}
	var wrap struct {
		Result struct {
			Value any `json:"value"`
		} `json:"result"`
		ExceptionDetails *struct {
			Text string `json:"text"`
		} `json:"exceptionDetails"`
	}
	if err := json.Unmarshal(raw, &wrap); err != nil {
		return nil, err
	}
	if wrap.ExceptionDetails != nil {
		return nil, errors.New(wrap.ExceptionDetails.Text)
	}
	return wrap.Result.Value, nil
}

func (c *cdpSession) screenshotBase64() (string, error) {
	raw, err := c.call("Page.captureScreenshot", map[string]any{"format": "png"})
	if err != nil {
		return "", err
	}
	var parsed struct {
		Data string `json:"data"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil || parsed.Data == "" {
		return "", errors.New("screenshot failed")
	}
	return parsed.Data, nil
}

func (c *cdpSession) clickPoint(x, y float64) error {
	for _, evType := range []string{"mouseMoved", "mousePressed", "mouseReleased"} {
		params := map[string]any{"type": evType, "x": x, "y": y}
		if evType != "mouseMoved" {
			params["button"] = "left"
			params["clickCount"] = 1
		}
		if _, err := c.call("Input.dispatchMouseEvent", params); err != nil {
			return err
		}
	}
	return nil
}

const annotateJS = `(() => {
  document.querySelectorAll('.__mcp_som_badge').forEach(e => e.remove());
  const sel = 'a[href], button, input:not([type="hidden"]), textarea, select, [role="button"], [role="link"], [role="textbox"], [role="tab"], [contenteditable="true"], [onclick]';
  const els = Array.from(document.querySelectorAll(sel));
  const items = [];
  const vw = window.innerWidth, vh = window.innerHeight;
  let id = 1;
  for (const el of els) {
    if (id > 120) break;
    const rect = el.getBoundingClientRect();
    if (rect.width < 6 || rect.height < 6) continue;
    if (rect.bottom < 0 || rect.top > vh || rect.right < 0 || rect.left > vw) continue;
    const cs = getComputedStyle(el);
    if (cs.visibility === 'hidden' || cs.display === 'none' || parseFloat(cs.opacity) === 0) continue;
    el.setAttribute('data-mcp-id', String(id));
    const badge = document.createElement('div');
    badge.className = '__mcp_som_badge';
    badge.textContent = String(id);
    Object.assign(badge.style, {
      position: 'fixed',
      left: Math.max(0, rect.left - 2) + 'px',
      top: Math.max(0, rect.top - 2) + 'px',
      zIndex: '2147483647',
      background: '#ff1744',
      color: '#ffffff',
      font: 'bold 11px/1.2 monospace',
      padding: '1px 4px',
      borderRadius: '4px',
      border: '1px solid #ffffff',
      boxShadow: '0 1px 4px rgba(0,0,0,0.45)',
      pointerEvents: 'none'
    });
    document.body.appendChild(badge);
    const rawLabel = (
      el.innerText ||
      el.value ||
      el.getAttribute('aria-label') ||
      el.getAttribute('placeholder') ||
      el.getAttribute('title') ||
      (el.id && document.querySelector('label[for="' + el.id + '"]')?.innerText) ||
      el.closest('label')?.innerText ||
      el.closest('.switch-card, .switch-row, .card, li, tr')?.querySelector('.sw-title, .switch-title, h2, h3, strong, label')?.innerText ||
      ''
    ).trim().replace(/\s+/g, ' ').slice(0, 80);
    items.push({
      id,
      tag: el.tagName.toLowerCase(),
      type: el.getAttribute('type') || undefined,
      role: el.getAttribute('role') || undefined,
      text: rawLabel,
      cx: Math.round(rect.left + rect.width / 2),
      cy: Math.round(rect.top + rect.height / 2)
    });
    id++;
  }
  const pageText = (document.body?.innerText || '').replace(/\n{3,}/g, '\n\n').trim().slice(0, 2400);
  return { url: location.href, title: document.title, count: items.length, elements: items, pageTextPreview: pageText };
})()`

const clearBadgesJS = `document.querySelectorAll('.__mcp_som_badge').forEach(e => e.remove())`

func (b *Bundle) handleBrowserControl(ctx context.Context, args map[string]any) (*mcp.ToolResult, error) {
	action := strings.ToLower(strArg(args, "action", "list_tabs"))
	tabs, err := b.fetchCDPTabs(ctx)
	if err != nil {
		return nil, err
	}
	if action == "list_tabs" {
		return mcp.JSONResult(map[string]any{"count": len(tabs), "tabs": tabs}), nil
	}
	if action == "new_tab" {
		targetURL := strArg(args, "url", "about:blank")
		base := strings.TrimRight(b.cfgMgr.Get().ChromeDebugURL, "/")
		req, _ := http.NewRequestWithContext(ctx, http.MethodPut, base+"/json/new?"+targetURL, nil)
		resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		var created cdpTarget
		_ = json.NewDecoder(resp.Body).Decode(&created)
		return mcp.JSONResult(map[string]any{"ok": true, "tab": created}), nil
	}

	if len(tabs) == 0 {
		return nil, errors.New("no open browser page tabs found")
	}
	idx := intArg(args, "tab_index", 0)
	if idx < 0 || idx >= len(tabs) {
		idx = 0
	}
	sess, err := openCDPSession(ctx, tabs[idx].WebSocketDebuggerURL)
	if err != nil {
		return nil, err
	}
	defer sess.close()

	attachOptionalShot := func(resObj any) *mcp.ToolResult {
		bJSON, _ := json.MarshalIndent(resObj, "", "  ")
		items := []mcp.ContentItem{{Type: "text", Text: string(bJSON)}}
		if boolArg(args, "screenshot_after", false) {
			time.Sleep(350 * time.Millisecond)
			if shot, err := sess.screenshotBase64(); err == nil {
				items = append(items, mcp.ContentItem{Type: "image", Data: shot, MimeType: "image/png"})
			}
		}
		return &mcp.ToolResult{Content: items}
	}

	switch action {
	case "navigate":
		u := strArg(args, "url", "")
		if u == "" {
			return nil, errors.New("url is required")
		}
		res, err := sess.call("Page.navigate", map[string]any{"url": u})
		if err != nil {
			return nil, err
		}
		return attachOptionalShot(map[string]any{"ok": true, "url": u, "cdp": string(res)}), nil

	case "back":
		_, err := sess.evalValue("history.back(); true")
		if err != nil {
			return nil, err
		}
		return attachOptionalShot(map[string]any{"ok": true, "action": "back"}), nil

	case "annotate":
		val, err := sess.evalValue(annotateJS)
		if err != nil {
			return nil, err
		}
		shot, shotErr := sess.screenshotBase64()
		_, _ = sess.evalValue(clearBadgesJS)
		if shotErr != nil {
			return nil, shotErr
		}
		bJSON, _ := json.MarshalIndent(val, "", "  ")
		return &mcp.ToolResult{
			Content: []mcp.ContentItem{
				{Type: "text", Text: "Annotated interactive elements (use click_id / type_id with these IDs):\n" + string(bJSON)},
				{Type: "image", Data: shot, MimeType: "image/png"},
			},
		}, nil

	case "click_id", "click_selector":
		var sel string
		if action == "click_id" {
			eid := intArg(args, "element_id", 0)
			if eid <= 0 {
				return nil, errors.New("element_id is required (get it from action='annotate')")
			}
			sel = fmt.Sprintf(`[data-mcp-id="%d"]`, eid)
		} else {
			sel = strArg(args, "selector", "")
			if sel == "" {
				return nil, errors.New("selector is required")
			}
		}
		selJSON, _ := json.Marshal(sel)
		locateJS := fmt.Sprintf(`(() => {
			const el = document.querySelector(%s);
			if (!el) return { found: false };
			el.scrollIntoView({ block: 'center', inline: 'center' });
			const r = el.getBoundingClientRect();
			return { found: true, x: r.left + r.width / 2, y: r.top + r.height / 2, tag: el.tagName.toLowerCase() };
		})()`, string(selJSON))
		val, err := sess.evalValue(locateJS)
		if err != nil {
			return nil, err
		}
		m, _ := val.(map[string]any)
		if m == nil || m["found"] != true {
			return nil, fmt.Errorf("element not found for %s (run action='annotate' again to refresh IDs)", sel)
		}
		x, _ := m["x"].(float64)
		y, _ := m["y"].(float64)
		if err := sess.clickPoint(x, y); err != nil {
			return nil, err
		}
		return attachOptionalShot(map[string]any{"ok": true, "action": action, "selector": sel, "x": int(x), "y": int(y)}), nil

	case "type_id", "type_selector":
		text := strArg(args, "text", "")
		var sel string
		if action == "type_id" {
			eid := intArg(args, "element_id", 0)
			if eid <= 0 {
				return nil, errors.New("element_id is required")
			}
			sel = fmt.Sprintf(`[data-mcp-id="%d"]`, eid)
		} else {
			sel = strArg(args, "selector", "")
			if sel == "" {
				return nil, errors.New("selector is required")
			}
		}
		clearFirst := boolArg(args, "clear", true)
		selJSON, _ := json.Marshal(sel)
		focusJS := fmt.Sprintf(`(() => {
			const el = document.querySelector(%s);
			if (!el) return { found: false };
			el.scrollIntoView({ block: 'center', inline: 'center' });
			el.focus();
			if (%v) {
				if ('value' in el) { el.value = ''; el.dispatchEvent(new Event('input', { bubbles: true })); }
				else if (el.isContentEditable) { el.textContent = ''; }
			}
			const r = el.getBoundingClientRect();
			return { found: true, x: r.left + r.width / 2, y: r.top + r.height / 2 };
		})()`, string(selJSON), clearFirst)
		val, err := sess.evalValue(focusJS)
		if err != nil {
			return nil, err
		}
		m, _ := val.(map[string]any)
		if m == nil || m["found"] != true {
			return nil, fmt.Errorf("input element not found for %s", sel)
		}
		x, _ := m["x"].(float64)
		y, _ := m["y"].(float64)
		_ = sess.clickPoint(x, y)
		if _, err := sess.call("Input.insertText", map[string]any{"text": text}); err != nil {
			return nil, err
		}
		if boolArg(args, "submit", false) {
			_, _ = sess.call("Input.dispatchKeyEvent", map[string]any{"type": "keyDown", "key": "Enter", "code": "Enter", "windowsVirtualKeyCode": 13})
			_, _ = sess.call("Input.dispatchKeyEvent", map[string]any{"type": "keyUp", "key": "Enter", "code": "Enter", "windowsVirtualKeyCode": 13})
		}
		return attachOptionalShot(map[string]any{"ok": true, "action": action, "chars": len([]rune(text)), "submitted": boolArg(args, "submit", false)}), nil

	case "scroll":
		dy := intArg(args, "delta_y", 600)
		_, err := sess.evalValue(fmt.Sprintf("window.scrollBy({ top: %d, behavior: 'instant' }); window.scrollY", dy))
		if err != nil {
			return nil, err
		}
		return attachOptionalShot(map[string]any{"ok": true, "action": "scroll", "delta_y": dy}), nil

	case "eval_js":
		expr := strArg(args, "expression", "")
		if expr == "" {
			return nil, errors.New("expression is required")
		}
		val, err := sess.evalValue(expr)
		if err != nil {
			return nil, err
		}
		return mcp.JSONResult(map[string]any{"ok": true, "value": val}), nil

	case "get_text":
		val, err := sess.evalValue("document.body ? document.body.innerText : ''")
		if err != nil {
			return nil, err
		}
		return mcp.TextResult(fmt.Sprint(val)), nil

	case "screenshot":
		shot, err := sess.screenshotBase64()
		if err != nil {
			return nil, err
		}
		return &mcp.ToolResult{
			Content: []mcp.ContentItem{
				{Type: "text", Text: "Captured browser tab screenshot: " + tabs[idx].Title},
				{Type: "image", Data: shot, MimeType: "image/png"},
			},
		}, nil

	default:
		return nil, fmt.Errorf("unknown browser_control action: %s", action)
	}
}
