package tools

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"gemini-mcp-hub/internal/config"
	"gemini-mcp-hub/internal/logger"
	"gemini-mcp-hub/internal/mcp"
	"gemini-mcp-hub/internal/security"
)

func TestWorkflowProgressAndChoiceRoundtrip(t *testing.T) {
	dir := t.TempDir()
	cfgMgr, err := config.Load(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	log, err := logger.New(dir, "INFO", 5, 1, false)
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()

	guard := security.NewGuard(cfgMgr)
	mcpSrv := mcp.NewServer(cfgMgr, log, guard)
	defer mcpSrv.Close()
	bundle := NewBundle(cfgMgr, log, guard)
	bundle.RegisterAll(mcpSrv)
	defer bundle.Shutdown()

	// 1. Update live step progress
	res := mcpSrv.CallToolInternal(context.Background(), "update_progress", map[string]any{
		"title": "Build IP Monitor",
		"focus": "Running unit tests...",
		"steps": []any{
			map[string]any{"title": "Scaffold Go module", "status": "done"},
			map[string]any{"title": "Implement STUN probe", "status": "in_progress"},
			map[string]any{"title": "Verify UI", "status": "pending"},
		},
	})
	if res.IsError {
		t.Fatalf("update_progress failed: %+v", res)
	}
	snap := bundle.WorkflowSnapshot()
	prog, ok := snap["progress"].(ProgressState)
	if !ok || !prog.Active || len(prog.Steps) != 3 || prog.Steps[1].Status != "in_progress" {
		t.Fatalf("unexpected progress snapshot: %+v", snap["progress"])
	}

	// 2. Ask user choice in a goroutine and answer it asynchronously -> must unblock immediately!
	doneCh := make(chan *mcp.ToolResult, 1)
	go func() {
		r := mcpSrv.CallToolInternal(context.Background(), "ask_user_choice", map[string]any{
			"title":    "选择前端方案",
			"question": "希望用哪种架构？",
			"options":  []any{"(推荐) 零依赖单文件", "Vite + React"},
			"wait_sec": 10,
		})
		doneCh <- r
	}()

	var promptID string
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		s := bundle.WorkflowSnapshot()
		if list, ok := s["pendingChoices"].([]map[string]any); ok && len(list) == 1 {
			promptID, _ = list[0]["id"].(string)
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if promptID == "" {
		t.Fatal("pending choice prompt never appeared")
	}

	rawAns, _ := json.Marshal([]ChoiceAnswer{{
		Question: "希望用哪种架构？",
		Selected: []string{"(推荐) 零依赖单文件"},
	}})
	okAns, st := bundle.AnswerWorkflowChoiceJSON(promptID, rawAns, "", false)
	if !okAns || st != "answered" {
		t.Fatalf("AnswerWorkflowChoiceJSON failed: ok=%v st=%s", okAns, st)
	}

	select {
	case r := <-doneCh:
		if r.IsError || len(r.Content) == 0 {
			t.Fatalf("ask_user_choice returned error: %+v", r)
		}
		var parsed map[string]any
		if err := json.Unmarshal([]byte(r.Content[0].Text), &parsed); err != nil {
			t.Fatalf("invalid json result: %v", err)
		}
		if parsed["status"] != "answered" {
			t.Fatalf("expected answered status, got %+v", parsed)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ask_user_choice did not unblock after AnswerWorkflowChoiceJSON")
	}

	bundle.ClearWorkflowProgress()
	if bundle.WorkflowSnapshot()["progress"] != nil {
		t.Fatal("expected progress to be cleared")
	}
}
