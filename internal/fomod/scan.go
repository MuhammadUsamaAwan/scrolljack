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

var ErrNoFomod = errors.New("this archive has no FOMOD installer (fomod/ModuleConfig.xml not found)")

// Archive is the content of a mod archive relative to its FOMOD root.
type Archive struct {
	Root   string            // lower-case folder containing "fomod/", "" for the archive root
	Hashes map[string]string // lower-case '/' path -> hash; only for hashed files
	Paths  []string          // every file, lower-case '/' path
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

// Scan reads a mod archive once: it finds the FOMOD script and hashes every
// file whose size matches one of wantSizes (files of any other size can't be
// identical to an installed file, so hashing them is wasted work).
func Scan(archivePath string, wantSizes map[int64]bool) (*Config, *Archive, error) {
	type file struct {
		path, hash string
	}
	var (
		files      []file
		configRaw  []byte
		configPath string
	)
	err := archive.Walk(archivePath, func(e archive.Entry, open func() (io.ReadCloser, error)) error {
		lower := strings.ToLower(e.Path)
		isConfig := path.Base(lower) == "moduleconfig.xml" && path.Base(path.Dir(lower)) == "fomod"
		if isConfig && (configPath == "" || strings.Count(lower, "/") < strings.Count(configPath, "/")) {
			if e.Size > maxConfigSize {
				return errors.New("ModuleConfig.xml is unreasonably large")
			}
			rc, err := open()
			if err != nil {
				return err
			}
			defer rc.Close()
			configRaw, err = io.ReadAll(rc)
			configPath = lower
			return err
		}
		f := file{path: lower}
		if wantSizes[e.Size] {
			rc, err := open()
			if err != nil {
				return err
			}
			defer rc.Close()
			if f.hash, err = wabbajack.HashReader(rc); err != nil {
				return err
			}
		}
		files = append(files, f)
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	if configPath == "" {
		return nil, nil, ErrNoFomod
	}
	cfg, err := Parse(configRaw)
	if err != nil {
		return nil, nil, err
	}

	// Paths in the script are relative to the folder that contains "fomod".
	root := path.Dir(path.Dir(configPath))
	prefix := ""
	if root != "." {
		prefix = root + "/"
	}
	a := &Archive{Root: strings.TrimSuffix(prefix, "/"), Hashes: map[string]string{}}
	for _, f := range files {
		if !strings.HasPrefix(f.path, prefix) {
			continue
		}
		rel := strings.TrimPrefix(f.path, prefix)
		a.Paths = append(a.Paths, rel)
		if f.hash != "" {
			a.Hashes[rel] = f.hash
		}
	}
	sort.Strings(a.Paths)
	return cfg, a, nil
}
