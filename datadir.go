package main

import (
	"os"
	"path/filepath"
	"strings"
)

const portableDirName = "scrolljack-data"

// defaultDataDir keeps the library next to the executable so Scrolljack is
// portable (USB stick, any folder). It falls back to the user config dir when
// the executable's folder can't be used: not writable (Program Files, a
// read-only mount, macOS app translocation) or a temporary build (go run).
func defaultDataDir() (string, error) {
	if exe, err := os.Executable(); err == nil {
		if exe, err = filepath.EvalSymlinks(exe); err == nil {
			if dir, ok := portableDir(filepath.Dir(exe)); ok {
				return dir, nil
			}
		}
	}
	cfg, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(cfg, "scrolljack"), nil
}

// portableDir returns <exeDir>/scrolljack-data if it exists or can be created.
func portableDir(exeDir string) (string, bool) {
	if isTempDir(exeDir) {
		return "", false
	}
	dir := filepath.Join(exeDir, portableDirName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", false
	}
	probe, err := os.CreateTemp(dir, ".write-test-*")
	if err != nil {
		return "", false
	}
	probe.Close()
	os.Remove(probe.Name())
	return dir, true
}

func isTempDir(dir string) bool {
	resolve := func(p string) string {
		if r, err := filepath.EvalSymlinks(p); err == nil {
			return r
		}
		return p
	}
	rel, err := filepath.Rel(resolve(os.TempDir()), resolve(dir))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
