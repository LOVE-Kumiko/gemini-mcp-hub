package tools

import (
	"fmt"
	"os/exec"
	"sync"
	"sync/atomic"
	"syscall"

	"gemini-mcp-hub/internal/config"
	"gemini-mcp-hub/internal/logger"
	"gemini-mcp-hub/internal/mcp"
	"gemini-mcp-hub/internal/media"
	"gemini-mcp-hub/internal/sandbox"
	"gemini-mcp-hub/internal/security"
)

var globalToolSeq atomic.Uint64

func nextUniqueSeq() uint64 {
	return globalToolSeq.Add(1)
}

func truncateHeadRunes(s string, maxRunes int, suffix string) string {
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes]) + suffix
}

func truncateTailRunes(s string, maxRunes int, prefix string) string {
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return prefix + string(r[len(r)-maxRunes:])
}

type Bundle struct {
	cfgMgr  *config.Manager
	log     *logger.Logger
	guard   *security.Guard
	media   *media.Store
	sandbox *sandbox.Manager
	server  *mcp.Server

	termMu   sync.Mutex
	sessions map[string]*termSession

	taskMu sync.Mutex
	tasks  map[string]*agentTask

	jobMu sync.Mutex
	jobs  map[string]*shellJob

	wfUI *workflowUIStore
}

func NewBundle(cfgMgr *config.Manager, log *logger.Logger, guard *security.Guard) *Bundle {
	return &Bundle{
		cfgMgr:   cfgMgr,
		log:      log,
		guard:    guard,
		sessions: make(map[string]*termSession),
		tasks:    make(map[string]*agentTask),
		jobs:     make(map[string]*shellJob),
		wfUI:     newWorkflowUIStore(),
	}
}

func (b *Bundle) SetMediaStore(m *media.Store) {
	b.media = m
}

func (b *Bundle) SetSandboxManager(sm *sandbox.Manager) {
	b.sandbox = sm
}

func (b *Bundle) RegisterAll(s *mcp.Server) {
	b.server = s
	b.registerFileTools(s)
	b.registerMediaTools(s)
	b.registerGitTools(s)
	b.registerExecTools(s)
	b.registerDesktopTools(s)
	b.registerWindowBgTools(s)
	b.registerSandboxTools(s)
	b.registerBrowserTools(s)
	b.registerAgentAndLogTools(s)
	b.registerAgenticTools(s)
	b.registerWorkflowUITools(s)
}

func (b *Bundle) Shutdown() {
	b.termMu.Lock()
	for id, sess := range b.sessions {
		sess.close()
		delete(b.sessions, id)
	}
	b.termMu.Unlock()

	b.taskMu.Lock()
	for _, t := range b.tasks {
		if t.cancel != nil {
			t.cancel()
		}
	}
	b.taskMu.Unlock()

	b.jobMu.Lock()
	for _, j := range b.jobs {
		j.kill()
	}
	b.jobMu.Unlock()
}

func hideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
}

func readOnlyAnnot(title string) mcp.ToolAnnotations {
	return mcp.ToolAnnotations{
		Title:           title,
		ReadOnlyHint:    true,
		DestructiveHint: false,
		IdempotentHint:  true,
		OpenWorldHint:   false,
	}
}

func writeAnnot(title string) mcp.ToolAnnotations {
	return mcp.ToolAnnotations{
		Title:           title,
		ReadOnlyHint:    false,
		DestructiveHint: true,
		IdempotentHint:  false,
		OpenWorldHint:   true,
	}
}

func schemaObj(props map[string]any, required []string) map[string]any {
	m := map[string]any{
		"type":       "object",
		"properties": props,
	}
	if len(required) > 0 {
		m["required"] = required
	}
	return m
}

func schemaStr(desc string) map[string]any {
	return map[string]any{"type": "string", "description": desc}
}

func schemaInt(desc string) map[string]any {
	return map[string]any{"type": "integer", "description": desc}
}

func schemaBool(desc string) map[string]any {
	return map[string]any{"type": "boolean", "description": desc}
}

func strArg(args map[string]any, key, def string) string {
	v, ok := args[key]
	if !ok || v == nil {
		return def
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprint(v)
}

func intArg(args map[string]any, key string, def int) int {
	v, ok := args[key]
	if !ok || v == nil {
		return def
	}
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case int64:
		return int(n)
	default:
		return def
	}
}

func boolArg(args map[string]any, key string, def bool) bool {
	v, ok := args[key]
	if !ok || v == nil {
		return def
	}
	if b, ok := v.(bool); ok {
		return b
	}
	return def
}
