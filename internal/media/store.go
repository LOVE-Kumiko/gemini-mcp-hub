package media

import (
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"gemini-mcp-hub/internal/config"
	"gemini-mcp-hub/internal/logger"
	"gemini-mcp-hub/internal/security"
)

//go:embed view.html
var viewHTML []byte

const (
	defaultTTL = 72 * time.Hour
	maxItems   = 120
)

type Item struct {
	Token     string `json:"token"`
	Path      string `json:"path"`
	FileName  string `json:"fileName"`
	Title     string `json:"title"`
	Kind      string `json:"kind"` // image | video | audio | pdf | html | file
	MIME      string `json:"mime"`
	Size      int64  `json:"size"`
	Width     int    `json:"width,omitempty"`
	Height    int    `json:"height,omitempty"`
	Duration  string `json:"duration,omitempty"`
	CreatedAt string `json:"createdAt"`
	ExpiresAt int64  `json:"expiresAt"`
}

type URLs struct {
	PublicView string `json:"publicView,omitempty"`
	PublicRaw  string `json:"publicRaw,omitempty"`
	LocalView  string `json:"localView"`
	LocalRaw   string `json:"localRaw"`
}

type Store struct {
	cfgMgr   *config.Manager
	log      *logger.Logger
	guard    *security.Guard
	savePath string

	mu     sync.RWMutex
	items  map[string]*Item
	byPath map[string]string
	order  []string
}

func NewStore(cfgMgr *config.Manager, log *logger.Logger, guard *security.Guard) *Store {
	s := &Store{
		cfgMgr:   cfgMgr,
		log:      log,
		guard:    guard,
		savePath: filepath.Join(cfgMgr.DataDir(), "media-gallery.json"),
		items:    make(map[string]*Item),
		byPath:   make(map[string]string),
	}
	s.loadLocked()
	return s
}

func randomToken() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func DetectKindAndMIME(path string) (kind string, mimeType string) {
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".png":
		return "image", "image/png"
	case ".jpg", ".jpeg":
		return "image", "image/jpeg"
	case ".webp":
		return "image", "image/webp"
	case ".gif":
		return "image", "image/gif"
	case ".bmp":
		return "image", "image/bmp"
	case ".svg":
		return "image", "image/svg+xml"
	case ".mp4", ".m4v":
		return "video", "video/mp4"
	case ".webm":
		return "video", "video/webm"
	case ".mov":
		return "video", "video/quicktime"
	case ".mkv":
		return "video", "video/x-matroska"
	case ".avi":
		return "video", "video/x-msvideo"
	case ".mp3":
		return "audio", "audio/mpeg"
	case ".wav":
		return "audio", "audio/wav"
	case ".m4a":
		return "audio", "audio/mp4"
	case ".ogg":
		return "audio", "audio/ogg"
	case ".flac":
		return "audio", "audio/flac"
	case ".pdf":
		return "pdf", "application/pdf"
	case ".html", ".htm":
		return "html", "text/html; charset=utf-8"
	default:
		return "file", "application/octet-stream"
	}
}

func IsInspectableMedia(path string) bool {
	k, _ := DetectKindAndMIME(path)
	return k == "image" || k == "video"
}

func (s *Store) Register(resolvedPath string, title string, width, height int, duration string) (*Item, error) {
	fi, err := os.Stat(resolvedPath)
	if err != nil {
		return nil, err
	}
	if fi.IsDir() {
		return nil, fmt.Errorf("%q is a directory", resolvedPath)
	}
	kind, mimeType := DetectKindAndMIME(resolvedPath)
	if width == 0 && height == 0 && kind == "image" {
		if f, err := os.Open(resolvedPath); err == nil {
			if cfg, _, err := image.DecodeConfig(f); err == nil {
				width, height = cfg.Width, cfg.Height
			}
			f.Close()
		}
	}
	fileName := filepath.Base(resolvedPath)
	if strings.TrimSpace(title) == "" {
		title = fileName
	}

	now := time.Now()
	keyPath := strings.ToLower(filepath.Clean(resolvedPath))

	s.mu.Lock()
	defer s.mu.Unlock()

	s.pruneExpiredLocked(now)

	var tok string
	if existingTok, ok := s.byPath[keyPath]; ok {
		if _, exists := s.items[existingTok]; exists {
			tok = existingTok
		}
	}
	if tok == "" {
		tok = randomToken()
	}

	item := &Item{
		Token:     tok,
		Path:      resolvedPath,
		FileName:  fileName,
		Title:     strings.TrimSpace(title),
		Kind:      kind,
		MIME:      mimeType,
		Size:      fi.Size(),
		Width:     width,
		Height:    height,
		Duration:  duration,
		CreatedAt: now.Format("2006-01-02 15:04:05"),
		ExpiresAt: now.Add(defaultTTL).Unix(),
	}
	s.items[tok] = item
	s.byPath[keyPath] = tok

	// Move to front of order
	nextOrder := make([]string, 0, len(s.order)+1)
	nextOrder = append(nextOrder, tok)
	for _, id := range s.order {
		if id != tok {
			nextOrder = append(nextOrder, id)
		}
	}
	if len(nextOrder) > maxItems {
		for _, dropped := range nextOrder[maxItems:] {
			if old, ok := s.items[dropped]; ok {
				delete(s.byPath, strings.ToLower(filepath.Clean(old.Path)))
				delete(s.items, dropped)
			}
		}
		nextOrder = nextOrder[:maxItems]
	}
	s.order = nextOrder
	s.saveLocked()

	cp := *item
	return &cp, nil
}

func (s *Store) Get(token string) (*Item, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	it, ok := s.items[token]
	if !ok {
		return nil, false
	}
	if time.Now().Unix() > it.ExpiresAt {
		return nil, false
	}
	cp := *it
	return &cp, true
}

func (s *Store) Delete(token string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	it, ok := s.items[token]
	if !ok {
		return false
	}
	delete(s.items, token)
	delete(s.byPath, strings.ToLower(filepath.Clean(it.Path)))
	next := make([]string, 0, len(s.order))
	for _, id := range s.order {
		if id != token {
			next = append(next, id)
		}
	}
	s.order = next
	s.saveLocked()
	return true
}

func (s *Store) List(limit int) []*Item {
	if limit <= 0 || limit > maxItems {
		limit = 60
	}
	now := time.Now().Unix()
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*Item, 0, len(s.order))
	for _, tok := range s.order {
		if len(out) >= limit {
			break
		}
		it, ok := s.items[tok]
		if !ok || now > it.ExpiresAt {
			continue
		}
		if _, err := os.Stat(it.Path); err != nil {
			continue
		}
		cp := *it
		out = append(out, &cp)
	}
	return out
}

func (s *Store) BuildURLs(it *Item) URLs {
	cfg := s.cfgMgr.Get()
	encName := url.PathEscape(it.FileName)
	u := URLs{
		LocalView: fmt.Sprintf("http://127.0.0.1:%d/v/%s", cfg.AdminPort, it.Token),
		LocalRaw:  fmt.Sprintf("http://127.0.0.1:%d/v/%s/raw/%s", cfg.AdminPort, it.Token, encName),
	}
	if cfg.RelayBaseURL != "" {
		base := strings.TrimRight(cfg.RelayBaseURL, "/")
		u.PublicView = fmt.Sprintf("%s/v/%s", base, it.Token)
		u.PublicRaw = fmt.Sprintf("%s/v/%s/raw/%s", base, it.Token, encName)
	}
	return u
}

// ServeHTTP handles /v/<token>, /v/<token>/meta, and /v/<token>/raw/<filename>
// on both loopback Admin UI (:28791) and public Cloudflare Tunnel (:28790).
func (s *Store) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	trimmed := strings.TrimPrefix(r.URL.Path, "/v/")
	parts := strings.Split(trimmed, "/")
	if len(parts) == 0 || len(parts[0]) < 16 {
		http.NotFound(w, r)
		return
	}
	tok := parts[0]
	it, ok := s.Get(tok)
	if !ok {
		http.Error(w, "Preview link expired or not found", http.StatusNotFound)
		return
	}
	// Always re-verify allowedRoots & sensitive-path guard on every serve!
	resolved, err := s.guard.ResolvePath(it.Path, false)
	if err != nil {
		http.Error(w, "Access denied by security guard", http.StatusForbidden)
		return
	}
	fi, err := os.Stat(resolved)
	if err != nil || fi.IsDir() {
		http.Error(w, "File no longer exists", http.StatusNotFound)
		return
	}

	if len(parts) >= 2 && parts[1] == "raw" {
		f, err := os.Open(resolved)
		if err != nil {
			http.Error(w, "Failed to open file", http.StatusInternalServerError)
			return
		}
		defer f.Close()

		w.Header().Set("Content-Type", it.MIME)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "private, no-cache, must-revalidate")
		w.Header().Set("Accept-Ranges", "bytes")
		if r.URL.Query().Get("download") == "1" {
			w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, sanitizeHeaderName(it.FileName)))
		}
		if it.Kind == "html" {
			w.Header().Set("Content-Security-Policy", "sandbox allow-scripts allow-same-origin")
		}
		http.ServeContent(w, r, it.FileName, fi.ModTime(), f)
		return
	}

	if len(parts) >= 2 && parts[1] == "meta" {
		cfg := s.cfgMgr.Get()
		isLoopback := isLoopbackRequest(r)
		payload := map[string]any{
			"token":      it.Token,
			"fileName":   it.FileName,
			"title":      it.Title,
			"kind":       it.Kind,
			"mime":       it.MIME,
			"size":       fi.Size(),
			"width":      it.Width,
			"height":     it.Height,
			"duration":   it.Duration,
			"createdAt":  it.CreatedAt,
			"rawUrl":     fmt.Sprintf("/v/%s/raw/%s?v=%d", it.Token, url.PathEscape(it.FileName), fi.ModTime().Unix()),
			"localUrl":   fmt.Sprintf("http://127.0.0.1:%d/v/%s", cfg.AdminPort, it.Token),
			"isLoopback": isLoopback,
		}
		if isLoopback {
			payload["path"] = resolved
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(payload)
		return
	}

	// Default: serve interactive Preview HTML page
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(viewHTML)
}

func isLoopbackRequest(r *http.Request) bool {
	if strings.TrimSpace(r.Header.Get("X-Forwarded-Host")) != "" || strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")) != "" {
		return false
	}
	h := strings.Split(r.Host, ":")[0]
	return h == "127.0.0.1" || h == "localhost"
}

func sanitizeHeaderName(s string) string {
	s = strings.ReplaceAll(s, `"`, "")
	s = strings.ReplaceAll(s, "\r", "")
	s = strings.ReplaceAll(s, "\n", "")
	return s
}

func (s *Store) pruneExpiredLocked(now time.Time) {
	ts := now.Unix()
	next := make([]string, 0, len(s.order))
	for _, tok := range s.order {
		it, ok := s.items[tok]
		if !ok {
			continue
		}
		if ts > it.ExpiresAt {
			delete(s.byPath, strings.ToLower(filepath.Clean(it.Path)))
			delete(s.items, tok)
			continue
		}
		next = append(next, tok)
	}
	s.order = next
}

func (s *Store) loadLocked() {
	b, err := os.ReadFile(s.savePath)
	if err != nil {
		return
	}
	var list []*Item
	if err := json.Unmarshal(b, &list); err != nil {
		return
	}
	now := time.Now().Unix()
	for _, it := range list {
		if it == nil || it.Token == "" || it.Path == "" || now > it.ExpiresAt {
			continue
		}
		s.items[it.Token] = it
		s.byPath[strings.ToLower(filepath.Clean(it.Path))] = it.Token
		s.order = append(s.order, it.Token)
	}
}

func (s *Store) saveLocked() {
	list := make([]*Item, 0, len(s.order))
	for _, tok := range s.order {
		if it, ok := s.items[tok]; ok {
			list = append(list, it)
		}
	}
	b, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return
	}
	tmp := s.savePath + ".tmp"
	if os.WriteFile(tmp, b, 0o600) == nil {
		_ = os.Rename(tmp, s.savePath)
	}
}
