package logger

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

type Level int

const (
	LevelDebug Level = iota
	LevelInfo
	LevelWarn
	LevelError
)

func ParseLevel(s string) Level {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "debug":
		return LevelDebug
	case "warn", "warning":
		return LevelWarn
	case "error":
		return LevelError
	default:
		return LevelInfo
	}
}

func (l Level) String() string {
	switch l {
	case LevelDebug:
		return "DEBUG"
	case LevelInfo:
		return "INFO"
	case LevelWarn:
		return "WARN"
	case LevelError:
		return "ERROR"
	default:
		return "INFO"
	}
}

type Entry struct {
	Time       string         `json:"time"`
	Level      string         `json:"level"`
	Component  string         `json:"component"`
	Message    string         `json:"msg"`
	ReqID      string         `json:"req_id,omitempty"`
	DurationMs int64          `json:"duration_ms,omitempty"`
	Fields     map[string]any `json:"fields,omitempty"`
}

type Logger struct {
	mu          sync.Mutex
	minLevel    Level
	dir         string
	maxBytes    int64
	maxBackups  int
	textPath    string
	jsonlPath   string
	textFile    *os.File
	jsonlFile   *os.File
	textSize    int64
	jsonlSize   int64
	ring        []Entry
	ringCap     int
	ringIdx     int
	ringFull    bool
	stderrEcho  bool
}

var secretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)(bearer\s+)[A-Za-z0-9._\-]{12,}`),
	regexp.MustCompile(`(?i)(api[_-]?key|token|secret|password)\s*[:=]\s*["']?[A-Za-z0-9._\-/+]{10,}["']?`),
	regexp.MustCompile(`AIza[0-9A-Za-z\-_]{30,}`),
	regexp.MustCompile(`sk-[A-Za-z0-9\-_]{20,}`),
	regexp.MustCompile(`/mcp-[0-9a-fA-F]{16,}`),
}

func Redact(s string) string {
	out := s
	for i, re := range secretPatterns {
		if i == 4 {
			out = re.ReplaceAllString(out, "/mcp-****")
		} else {
			out = re.ReplaceAllString(out, "[REDACTED]")
		}
	}
	return out
}

func New(dir string, levelStr string, maxSizeMB, maxBackups int, stderrEcho bool) (*Logger, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	if maxSizeMB <= 0 {
		maxSizeMB = 5
	}
	if maxBackups <= 0 {
		maxBackups = 5
	}
	l := &Logger{
		minLevel:   ParseLevel(levelStr),
		dir:        dir,
		maxBytes:   int64(maxSizeMB) * 1024 * 1024,
		maxBackups: maxBackups,
		textPath:   filepath.Join(dir, "mcp-hub.log"),
		jsonlPath:  filepath.Join(dir, "mcp-hub.jsonl"),
		ring:       make([]Entry, 500),
		ringCap:    500,
		stderrEcho: stderrEcho,
	}
	if err := l.openFiles(); err != nil {
		return nil, err
	}
	return l, nil
}

func (l *Logger) openFiles() error {
	tf, err := os.OpenFile(l.textPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	jf, err := os.OpenFile(l.jsonlPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		_ = tf.Close()
		return err
	}
	if st, err := tf.Stat(); err == nil {
		l.textSize = st.Size()
	}
	if st, err := jf.Stat(); err == nil {
		l.jsonlSize = st.Size()
	}
	l.textFile = tf
	l.jsonlFile = jf
	return nil
}

func (l *Logger) Close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.textFile != nil {
		_ = l.textFile.Close()
		l.textFile = nil
	}
	if l.jsonlFile != nil {
		_ = l.jsonlFile.Close()
		l.jsonlFile = nil
	}
}

func (l *Logger) rotateIfNeeded(isJSONL bool) {
	var f **os.File
	var size *int64
	var basePath string
	if isJSONL {
		f = &l.jsonlFile
		size = &l.jsonlSize
		basePath = l.jsonlPath
	} else {
		f = &l.textFile
		size = &l.textSize
		basePath = l.textPath
	}
	if *size < l.maxBytes {
		return
	}
	if *f != nil {
		_ = (*f).Close()
		*f = nil
	}
	for i := l.maxBackups - 1; i >= 1; i-- {
		src := fmt.Sprintf("%s.%d", basePath, i)
		dst := fmt.Sprintf("%s.%d", basePath, i+1)
		_ = os.Remove(dst)
		_ = os.Rename(src, dst)
	}
	_ = os.Remove(basePath + ".1")
	_ = os.Rename(basePath, basePath+".1")

	nf, err := os.OpenFile(basePath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err == nil {
		*f = nf
		*size = 0
	}
}

func truncateRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "...(truncated)"
}

func (l *Logger) Log(level Level, component, msg string, reqID string, durationMs int64, fields map[string]any) {
	if level < l.minLevel {
		return
	}
	now := time.Now()
	cleanMsg := Redact(msg)

	var cleanFields map[string]any
	if len(fields) > 0 {
		cleanFields = make(map[string]any, len(fields))
		for k, v := range fields {
			if s, ok := v.(string); ok {
				cleanFields[k] = Redact(truncateRunes(s, 400))
			} else {
				cleanFields[k] = v
			}
		}
	}

	entry := Entry{
		Time:       now.Format("2006-01-02 15:04:05.000"),
		Level:      level.String(),
		Component:  component,
		Message:    cleanMsg,
		ReqID:      reqID,
		DurationMs: durationMs,
		Fields:     cleanFields,
	}

	var sb strings.Builder
	sb.WriteString(entry.Time)
	sb.WriteString(" [")
	sb.WriteString(entry.Level)
	sb.WriteString("] [")
	sb.WriteString(component)
	sb.WriteString("]")
	if reqID != "" {
		sb.WriteString(" req=")
		sb.WriteString(reqID)
	}
	if durationMs > 0 {
		sb.WriteString(fmt.Sprintf(" dur=%dms", durationMs))
	}
	sb.WriteString(" ")
	sb.WriteString(cleanMsg)
	if len(cleanFields) > 0 {
		if fb, err := json.Marshal(cleanFields); err == nil {
			sb.WriteString(" ")
			sb.Write(fb)
		}
	}
	sb.WriteByte('\n')
	textLine := sb.String()

	jsonBytes, _ := json.Marshal(entry)
	jsonBytes = append(jsonBytes, '\n')

	l.mu.Lock()
	defer l.mu.Unlock()

	l.ring[l.ringIdx] = entry
	l.ringIdx = (l.ringIdx + 1) % l.ringCap
	if l.ringIdx == 0 {
		l.ringFull = true
	}

	if l.textFile != nil {
		l.rotateIfNeeded(false)
		if n, err := l.textFile.WriteString(textLine); err == nil {
			l.textSize += int64(n)
		}
	}
	if l.jsonlFile != nil {
		l.rotateIfNeeded(true)
		if n, err := l.jsonlFile.Write(jsonBytes); err == nil {
			l.jsonlSize += int64(n)
		}
	}
	if l.stderrEcho {
		_, _ = os.Stderr.WriteString(textLine)
	}
}

func (l *Logger) Debug(comp, msg string, fields ...map[string]any) {
	l.Log(LevelDebug, comp, msg, "", 0, firstMap(fields))
}

func (l *Logger) Info(comp, msg string, fields ...map[string]any) {
	l.Log(LevelInfo, comp, msg, "", 0, firstMap(fields))
}

func (l *Logger) Warn(comp, msg string, fields ...map[string]any) {
	l.Log(LevelWarn, comp, msg, "", 0, firstMap(fields))
}

func (l *Logger) Error(comp, msg string, fields ...map[string]any) {
	l.Log(LevelError, comp, msg, "", 0, firstMap(fields))
}

func firstMap(ms []map[string]any) map[string]any {
	if len(ms) > 0 {
		return ms[0]
	}
	return nil
}

func (l *Logger) Recent(levelFilter, contains string, limit int) []Entry {
	if limit <= 0 || limit > l.ringCap {
		limit = 100
	}
	lvl := strings.ToUpper(strings.TrimSpace(levelFilter))
	sub := strings.ToLower(strings.TrimSpace(contains))

	l.mu.Lock()
	var ordered []Entry
	if l.ringFull {
		ordered = make([]Entry, 0, l.ringCap)
		ordered = append(ordered, l.ring[l.ringIdx:]...)
		ordered = append(ordered, l.ring[:l.ringIdx]...)
	} else {
		ordered = append([]Entry(nil), l.ring[:l.ringIdx]...)
	}
	l.mu.Unlock()

	var out []Entry
	for i := len(ordered) - 1; i >= 0 && len(out) < limit; i-- {
		e := ordered[i]
		if lvl != "" && lvl != "ALL" && e.Level != lvl {
			continue
		}
		if sub != "" {
			hay := strings.ToLower(e.Component + " " + e.Message + " " + e.ReqID)
			if !strings.Contains(hay, sub) {
				if fb, err := json.Marshal(e.Fields); err != nil || !strings.Contains(strings.ToLower(string(fb)), sub) {
					continue
				}
			}
		}
		out = append(out, e)
	}
	// Reverse to chronological order (oldest -> newest)
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out
}

func (l *Logger) LogFiles() (string, string) {
	return l.textPath, l.jsonlPath
}
