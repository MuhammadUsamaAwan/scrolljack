package main

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestPortableDir(t *testing.T) {
	// t.TempDir lives under os.TempDir, which counts as a throwaway build dir.
	if _, ok := portableDir(t.TempDir()); ok {
		t.Error("executables in the temp dir (go run) must not get a portable data dir")
	}

	home, err := os.MkdirTemp(".", "exe-dir-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(home)
	exeDir, _ := filepath.Abs(home)

	dir, ok := portableDir(exeDir)
	if !ok || dir != filepath.Join(exeDir, portableDirName) {
		t.Fatalf("portableDir = %q, %v", dir, ok)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 0 {
		t.Errorf("write probe left files behind: %v", entries)
	}

	if runtime.GOOS != "windows" && os.Getuid() != 0 {
		readOnly := filepath.Join(exeDir, "ro")
		os.Mkdir(readOnly, 0o555)
		if _, ok := portableDir(readOnly); ok {
			t.Error("read-only folder should fall back to the config dir")
		}
	}
}
