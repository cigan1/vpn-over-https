package installer

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
)

// Install writes the given relative paths under root and returns the list it
// wrote, so uninstall removes exactly those and nothing else.
func Install(root string, files map[string]string) ([]string, error) {
	written := make([]string, 0, len(files))
	// Sorted so a partial failure is reproducible.
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)

	for _, name := range names {
		target := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return written, err
		}
		if err := os.WriteFile(target, []byte(files[name]), 0o644); err != nil {
			return written, err
		}
		written = append(written, name)
	}
	return written, nil
}

// Uninstall removes exactly the paths Install reported writing.
//
// It takes the list rather than re-deriving it: a guessed removal that happens
// to match a user's file is worse than leaving a file behind.
func Uninstall(root string, written []string) error {
	var firstErr error
	for _, name := range written {
		if err := os.Remove(filepath.Join(root, name)); err != nil && !os.IsNotExist(err) {
			if firstErr == nil {
				firstErr = fmt.Errorf("installer: removing %s: %w", name, err)
			}
		}
	}
	return firstErr
}
