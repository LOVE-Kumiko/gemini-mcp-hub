package config

import (
	"path/filepath"
	"testing"
)

func TestLoadCreatesWorkspaceUnderBaseDir(t *testing.T) {
	dir := t.TempDir()
	mgr, err := Load(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := mgr.Get()
	want := filepath.Join(dir, "workspace")
	if filepath.Clean(cfg.DefaultWorkspaceDir) != want {
		t.Fatalf("DefaultWorkspaceDir=%q want %q", cfg.DefaultWorkspaceDir, want)
	}
	if len(cfg.AllowedRoots) != 1 || filepath.Clean(cfg.AllowedRoots[0]) != want {
		t.Fatalf("AllowedRoots=%v want [%s]", cfg.AllowedRoots, want)
	}
}

func TestChromeDebugPort(t *testing.T) {
	cases := map[string]int{
		"http://127.0.0.1:9222": 9222,
		"http://127.0.0.1:9333": 9333,
		"http://127.0.0.1":      9222,
		"":                      9222,
		"not a url":             9222,
	}
	for in, want := range cases {
		if got := (Config{ChromeDebugURL: in}).ChromeDebugPort(); got != want {
			t.Fatalf("ChromeDebugPort(%q)=%d want %d", in, got, want)
		}
	}
}
