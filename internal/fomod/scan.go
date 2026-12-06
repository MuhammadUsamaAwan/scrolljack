package fomod

import (
	"errors"
	"io"
	"path"
	"sort"
	"strings"

	"scrolljack/internal/archive"
	"scrolljack/internal/wabbajack"
)

// File is one file in a scanned archive.
type File struct {
	Path  string // as stored, '/' separated
	Lower string // normalized lower-case path
	Size  int64
	Hash  string // only set for files whose size matched an installed file
}

// Archive is a scanned mod archive. Paths and Hashes are relative to the
// FOMOD root (the folder containing "fomod/"), which is what installer
// scripts refer to; Files lists everything with archive-relative paths.
type Archive struct {
	Root   string            // lower-case folder containing "fomod/", "" for the archive root
	Hashes map[string]string // lower-case '/' path -> hash; only for hashed files
	Paths  []string          // every file under Root, lower-case '/' path
	Files  []File            // every file in the archive
}

// Rel converts a path inside the archive (as recorded by Wabbajack) to the
// script-relative form used by Archive. ok is false outside the FOMOD root.
func (a *Archive) Rel(archivePath string) (string, bool) {
	p := normalize(archivePath)
	if a.Root == "" {
		return p, p != ""
	}
	if !strings.HasPrefix(p, a.Root+"/") {
		return "", false
	}
	return strings.TrimPrefix(p, a.Root+"/"), true
}

const maxConfigSize = 16 << 20

// Scan reads a mod archive once: it lists every file, reads the FOMOD script
// if there is one (cfg is nil otherwise), and hashes every file whose size
// matches one of wantSizes (files of any other size can't be identical to an
// installed file, so hashing them is wasted work).
func Scan(archivePath string, wantSizes map[int64]bool) (*Config, *Archive, error) {
	var (
		files      []File
		configRaw  []byte
		configPath string
	)
	err := archive.Walk(archivePath, func(e archive.Entry, open func() (io.ReadCloser, error)) error {
		f := File{Path: e.Path, Lower: normalize(e.Path), Size: e.Size}
		isConfig := path.Base(f.Lower) == "moduleconfig.xml" && path.Base(path.Dir(f.Lower)) == "fomod"
		if isConfig && (configPath == "" || strings.Count(f.Lower, "/") < strings.Count(configPath, "/")) {
			if e.Size > maxConfigSize {
				return errors.New("ModuleConfig.xml is unreasonably large")
			}
			rc, err := open()
			if err != nil {
				return err
			}
			defer rc.Close()
			configRaw, err = io.ReadAll(rc)
			configPath = f.Lower
			files = append(files, f)
			return err
		}
		if wantSizes[e.Size] {
			rc, err := open()
			if err != nil {
				return err
			}
			defer rc.Close()
			if f.Hash, err = wabbajack.HashReader(rc); err != nil {
				return err
			}
		}
		files = append(files, f)
		return nil
	})
	if err != nil {
		return nil, nil, err
	}

	var cfg *Config
	prefix := ""
	if configPath != "" {
		if cfg, err = Parse(configRaw); err != nil {
			return nil, nil, err
		}
		// Paths in the script are relative to the folder that contains "fomod".
		if root := path.Dir(path.Dir(configPath)); root != "." {
			prefix = root + "/"
		}
	}

	a := &Archive{Root: strings.TrimSuffix(prefix, "/"), Hashes: map[string]string{}, Files: files}
	for _, f := range files {
		if !strings.HasPrefix(f.Lower, prefix) {
			continue
		}
		rel := strings.TrimPrefix(f.Lower, prefix)
		if cfg != nil && strings.HasPrefix(rel, "fomod/") {
			continue // the installer's own files are never installed
		}
		a.Paths = append(a.Paths, rel)
		if f.Hash != "" {
			a.Hashes[rel] = f.Hash
		}
	}
	sort.Strings(a.Paths)
	return cfg, a, nil
}
