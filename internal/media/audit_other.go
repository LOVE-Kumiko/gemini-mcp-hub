//go:build !windows

package media

import "context"

func batchOCRFiles(_ context.Context, _ []string) (map[string][]OCRBox, bool) {
	return nil, false
}
