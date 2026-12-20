package tools

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

// TaskSnapshot exposes a unified read-only snapshot of all background shell jobs,
// persistent terminal sessions, and Antigravity agent tasks for the Live Monitor UI.
func (b *Bundle) TaskSnapshot() map[string]any {
	// 1. Background shell / script jobs
	b.jobMu.Lock()
	shellJobs := make([]map[string]any, 0, len(b.jobs))
	for _, j := range b.jobs {
		j.mu.Lock()
		dur := time.Since(j.startedAt).Milliseconds()
		if !j.finishedAt.IsZero() {
			dur = j.finishedAt.Sub(j.startedAt).Milliseconds()
		}
		shellJobs = append(shellJobs, map[string]any{
			"id":         j.id,
			"label":      truncateHeadRunes(strings.TrimSpace(j.label), 120, "..."),
			"status":     j.status,
			"exitCode":   j.exitCode,
			"durationMs": dur,
			"cwd":        j.cwd,
			"startedAt":  j.startedAt.Format(time.RFC3339),
			"stdout":     truncateTailRunes(j.stdout.String(), 6000, "...(truncated)\n"),
			"stderr":     truncateTailRunes(j.stderr.String(), 3000, "...(truncated)\n"),
		})
		j.mu.Unlock()
	}
	b.jobMu.Unlock()
	sort.Slice(shellJobs, func(i, j int) bool {
		ri := shellJobs[i]["status"] == "running"
		rj := shellJobs[j]["status"] == "running"
		if ri != rj {
			return ri
		}
		return fmt.Sprint(shellJobs[i]["startedAt"]) > fmt.Sprint(shellJobs[j]["startedAt"])
	})
	if len(shellJobs) > 15 {
		shellJobs = shellJobs[:15]
	}

	// 2. Persistent terminal sessions
	b.termMu.Lock()
	terminals := make([]map[string]any, 0, len(b.sessions))
	for _, s := range b.sessions {
		s.mu.Lock()
		if !s.closed {
			terminals = append(terminals, map[string]any{
				"id":       s.id,
				"shell":    s.shell,
				"cwd":      s.cwd,
				"created":  s.created.Format(time.RFC3339),
				"lastUsed": s.lastUsed.Format(time.RFC3339),
			})
		}
		s.mu.Unlock()
	}
	b.termMu.Unlock()
	sort.Slice(terminals, func(i, j int) bool {
		return fmt.Sprint(terminals[i]["lastUsed"]) > fmt.Sprint(terminals[j]["lastUsed"])
	})

	// 3. Antigravity background tasks
	b.taskMu.Lock()
	agents := make([]map[string]any, 0, len(b.tasks))
	for _, t := range b.tasks {
		t.mu.Lock()
		agents = append(agents, map[string]any{
			"id":         t.ID,
			"prompt":     truncateHeadRunes(strings.TrimSpace(t.Prompt), 120, "..."),
			"status":     t.Status,
			"cwd":        t.Cwd,
			"model":      t.Model,
			"exitCode":   t.ExitCode,
			"startedAt":  t.StartedAt,
			"finishedAt": t.FinishedAt,
			"output":     truncateTailRunes(t.buf.String(), 6000, "...(truncated)\n"),
			"error":      t.Error,
		})
		t.mu.Unlock()
	}
	b.taskMu.Unlock()
	sort.Slice(agents, func(i, j int) bool {
		ri := agents[i]["status"] == "running"
		rj := agents[j]["status"] == "running"
		if ri != rj {
			return ri
		}
		return fmt.Sprint(agents[i]["startedAt"]) > fmt.Sprint(agents[j]["startedAt"])
	})
	if len(agents) > 15 {
		agents = agents[:15]
	}

	return map[string]any{
		"shellJobs": shellJobs,
		"terminals": terminals,
		"agents":    agents,
	}
}

// StopTask terminates a single background task by kind ("shell_job", "terminal", "agent") and id.
func (b *Bundle) StopTask(kind, id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return errors.New("task id is required")
	}
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "shell_job":
		b.jobMu.Lock()
		j, ok := b.jobs[id]
		b.jobMu.Unlock()
		if !ok {
			return fmt.Errorf("shell job not found: %s", id)
		}
		j.kill()
		b.log.Warn("live", "Stopped background shell job from Live Monitor", map[string]any{"job_id": id})
		return nil

	case "terminal":
		b.termMu.Lock()
		s, ok := b.sessions[id]
		if ok {
			delete(b.sessions, id)
		}
		b.termMu.Unlock()
		if !ok {
			return fmt.Errorf("terminal session not found: %s", id)
		}
		s.close()
		b.log.Warn("live", "Closed terminal session from Live Monitor", map[string]any{"session_id": id})
		return nil

	case "agent":
		b.taskMu.Lock()
		t, ok := b.tasks[id]
		b.taskMu.Unlock()
		if !ok {
			return fmt.Errorf("agent task not found: %s", id)
		}
		if t.cancel != nil {
			t.cancel()
		}
		t.mu.Lock()
		if t.Status == "running" {
			t.Status = "cancelled"
			t.FinishedAt = time.Now().Format(time.RFC3339)
		}
		t.mu.Unlock()
		b.log.Warn("live", "Cancelled Antigravity task from Live Monitor", map[string]any{"task_id": id})
		return nil

	default:
		return fmt.Errorf("unsupported task kind: %s", kind)
	}
}
