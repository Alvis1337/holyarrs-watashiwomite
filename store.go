package main

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// writeJSON writes v atomically (temp file, then rename), readable only by
// the plugin.
func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", " ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func readJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

func ensureDir(dir string) error { return os.MkdirAll(dir, 0o700) }

func dataPath(dir string, parts ...string) string {
	return filepath.Join(append([]string{dir}, parts...)...)
}
