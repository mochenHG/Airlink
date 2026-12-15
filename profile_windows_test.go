package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestProfileLocations(t *testing.T) {
	root := t.TempDir()
	check := func(settingsDir, assetsDir string) {
		t.Helper()
		config, assets := resolveProfile(root, profileOverride())
		if config != filepath.Join(settingsDir, "settings.json") || assets != assetsDir {
			t.Fatal("unexpected profile locations", config, assets)
		}
	}
	t.Setenv("AIRLINK_DATA", "")
	t.Setenv("GAMETRANS_DATA", "")
	data := filepath.Join(root, "local")
	check(data, data)
	if err := os.WriteFile(filepath.Join(root, "portable.txt"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	check(root, data)
	legacy, primary := t.TempDir(), t.TempDir()
	t.Setenv("GAMETRANS_DATA", legacy)
	check(legacy, filepath.Join(legacy, "local"))
	t.Setenv("AIRLINK_DATA", primary)
	check(primary, filepath.Join(primary, "local"))
}
