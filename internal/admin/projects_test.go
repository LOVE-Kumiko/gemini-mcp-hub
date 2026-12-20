package admin

import (
	"encoding/json"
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

func TestProjectsStoreAndWorkspaceSync(t *testing.T) {
	dir := t.TempDir()
	projA := filepath.Join(dir, "workspace-root", "alpha-app")
	projB := filepath.Join(dir, "extra-root", "beta-service")
	if err := os.MkdirAll(projA, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(projB, 0o755); err != nil {
		t.Fatal(err)
	}
	// Put a go.mod in projA so /api/projects/discover detects it
	if err := os.WriteFile(filepath.Join(projA, "go.mod"), []byte("module alpha\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cfgMgr, err := config.Load(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	_ = cfgMgr.Update(func(c *config.Config) {
		c.AllowedRoots = []string{filepath.Join(dir, "workspace-root")}
		c.DefaultWorkspaceDir = filepath.Join(dir, "workspace-root")
	})
	log, err := logger.New(dir, "INFO", 5, 1, false)
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()

	guard := security.NewGuard(cfgMgr)
	srv := New(cfgMgr, log, guard, nil, nil, nil, nil)
	h := srv.Handler()

	doJSON := func(method, path string, body any) *httptest.ResponseRecorder {
		var r *http.Request
		if body != nil {
			b, _ := json.Marshal(body)
			r = httptest.NewRequest(method, "http://127.0.0.1:28791"+path, strings.NewReader(string(b)))
			r.Header.Set("Content-Type", "application/json")
		} else {
			r = httptest.NewRequest(method, "http://127.0.0.1:28791"+path, nil)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec
	}

	// 1. Discover finds alpha-app
	rec := doJSON(http.MethodGet, "/api/projects/discover", nil)
	if rec.Code != 200 {
		t.Fatalf("discover failed: %d %s", rec.Code, rec.Body.String())
	}
	var disc struct {
		Candidates []struct {
			Name string `json:"name"`
			Path string `json:"path"`
		} `json:"candidates"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &disc)
	if len(disc.Candidates) != 1 || disc.Candidates[0].Name != "alpha-app" {
		t.Fatalf("unexpected discover candidates: %+v", disc.Candidates)
	}

	// 2. Create projA (auto-activates) and projB (outside initial AllowedRoots -> should auto-whitelist on activate!)
	recA := doJSON(http.MethodPost, "/api/projects/create", map[string]any{"path": projA, "makeActive": true})
	if recA.Code != 200 {
		t.Fatalf("create A failed: %d %s", recA.Code, recA.Body.String())
	}
	var crA struct {
		Project ProjectItem `json:"project"`
	}
	_ = json.Unmarshal(recA.Body.Bytes(), &crA)
	if crA.Project.Name != "alpha-app" || crA.Project.ID == "" {
		t.Fatalf("unexpected project A: %+v", crA.Project)
	}

	recB := doJSON(http.MethodPost, "/api/projects/create", map[string]any{"name": "Beta Service", "path": projB, "makeActive": false})
	if recB.Code != 200 {
		t.Fatalf("create B failed: %d %s", recB.Code, recB.Body.String())
	}
	var crB struct {
		Project ProjectItem `json:"project"`
	}
	_ = json.Unmarshal(recB.Body.Bytes(), &crB)

	// 3. Assign chat to A, then move same chatId to B -> must not duplicate AND must auto-activate target project!
	if r := doJSON(http.MethodPost, "/api/projects/chat/assign", map[string]any{
		"projectId": crA.Project.ID, "chatId": "chat123456", "title": "Initial Chat", "url": "https://gemini.google.com/app/chat123456",
	}); r.Code != 200 {
		t.Fatalf("assign A failed: %d", r.Code)
	}
	if !strings.EqualFold(filepath.Clean(cfgMgr.Get().DefaultWorkspaceDir), filepath.Clean(projA)) {
		t.Fatalf("assigning chat to A should auto-activate projA=%s, got %s", projA, cfgMgr.Get().DefaultWorkspaceDir)
	}
	if r := doJSON(http.MethodPost, "/api/projects/chat/assign", map[string]any{
		"projectId": crB.Project.ID, "chatId": "chat123456", "title": "Moved Chat", "url": "https://gemini.google.com/app/chat123456",
	}); r.Code != 200 {
		t.Fatalf("assign B failed: %d", r.Code)
	}
	if !strings.EqualFold(filepath.Clean(cfgMgr.Get().DefaultWorkspaceDir), filepath.Clean(projB)) {
		t.Fatalf("moving chat to B should auto-activate projB=%s, got %s", projB, cfgMgr.Get().DefaultWorkspaceDir)
	}

	// 4. Verify Active Project Workspace Lock (default ON):
	//    - reading projA still succeeds
	//    - writing inside projB succeeds (both absolute and relative)
	//    - writing inside projA is BLOCKED with clear redirect message
	if _, err := guard.ResolvePath(filepath.Join(projA, "go.mod"), false); err != nil {
		t.Fatalf("expected read in projA to be allowed: %v", err)
	}
	wantProjB := projB
	if resB, err := filepath.EvalSymlinks(projB); err == nil {
		wantProjB = resB
	}
	if got, err := guard.ResolvePath("main.go", true); err != nil || !strings.EqualFold(filepath.Dir(got), wantProjB) {
		t.Fatalf("expected relative write to resolve into projB=%s, got=%s err=%v", wantProjB, got, err)
	}
	if _, err := guard.ResolvePath(filepath.Join(projA, "wrong.go"), true); err == nil || !strings.Contains(err.Error(), "Active Project Workspace Lock") {
		t.Fatalf("expected write outside active projB to be blocked by Active Project Workspace Lock, got err=%v", err)
	}
	// Turning workspaceLock off via /api/policy allows cross-project writes again
	if r := doJSON(http.MethodPost, "/api/policy", map[string]any{"workspaceLock": false}); r.Code != 200 {
		t.Fatalf("unlock policy failed: %d %s", r.Code, r.Body.String())
	}
	if _, err := guard.ResolvePath(filepath.Join(projA, "ok_when_unlocked.go"), true); err != nil {
		t.Fatalf("expected write in projA to succeed after unlock: %v", err)
	}

	// 5. Activate projB -> DefaultWorkspaceDir must switch to projB and AllowedRoots must include projB
	recAct := doJSON(http.MethodPost, "/api/projects/active", map[string]any{"id": crB.Project.ID})
	if recAct.Code != 200 {
		t.Fatalf("activate B failed: %d %s", recAct.Code, recAct.Body.String())
	}
	cfgNow := cfgMgr.Get()
	if !strings.EqualFold(filepath.Clean(cfgNow.DefaultWorkspaceDir), filepath.Clean(projB)) {
		t.Fatalf("expected DefaultWorkspaceDir=%s, got %s", projB, cfgNow.DefaultWorkspaceDir)
	}

	// 5. Reload store from disk and verify persistence & zero duplicate chats
	reloaded := newProjectStore(dir).snapshot()
	if reloaded.ActiveProjectID != crB.Project.ID || len(reloaded.Projects) != 2 {
		t.Fatalf("unexpected reloaded store: %+v", reloaded)
	}
	totalChatHits := 0
	for _, p := range reloaded.Projects {
		for _, ch := range p.Chats {
			if ch.ChatID == "chat123456" {
				totalChatHits++
				if p.ID != crB.Project.ID || ch.Title != "Moved Chat" {
					t.Fatalf("chat in wrong project or stale title: proj=%s chat=%+v", p.ID, ch)
				}
			}
		}
	}
	if totalChatHits != 1 {
		t.Fatalf("expected exactly 1 occurrence of chat123456, got %d", totalChatHits)
	}
}
