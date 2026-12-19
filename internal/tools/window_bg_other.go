//go:build !windows

package tools

import (
	"context"
	"errors"

	"gemini-mcp-hub/internal/mcp"
)

func (b *Bundle) registerWindowBgTools(_ *mcp.Server) {}

func (b *Bundle) handleWindowControl(_ context.Context, _ map[string]any) (*mcp.ToolResult, error) {
	return nil, errors.New("window_control is only supported on Windows")
}
