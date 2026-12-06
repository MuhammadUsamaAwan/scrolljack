package wabbajack

import (
	"archive/zip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

// File is an opened .wabbajack archive.
type File struct {
	zr      *zip.ReadCloser
	entries map[string]*zip.File
}

func Open(path string) (*File, error) {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return nil, fmt.Errorf("not a valid .wabbajack file: %w", err)
	}
	f := &File{zr: zr, entries: make(map[string]*zip.File, len(zr.File))}
	for _, e := range zr.File {
		f.entries[e.Name] = e
	}
	return f, nil
}

func (f *File) Close() error { return f.zr.Close() }

// Entry opens an inline data entry by name.
func (f *File) Entry(name string) (io.ReadCloser, int64, error) {
	e, ok := f.entries[name]
	if !ok {
		return nil, 0, fmt.Errorf("entry %q: %w", name, errNotFound)
	}
	rc, err := e.Open()
	if err != nil {
		return nil, 0, err
	}
	return rc, int64(e.UncompressedSize64), nil
}

// ReadEntry reads a whole entry, refusing entries above max bytes.
func (f *File) ReadEntry(name string, max int64) ([]byte, error) {
	rc, size, err := f.Entry(name)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	if max > 0 && size > max {
		return nil, fmt.Errorf("entry %q is too large (%d bytes)", name, size)
	}
	return io.ReadAll(rc)
}

// Modlist decodes the "modlist" JSON document.
func (f *File) Modlist() (*Modlist, error) {
	rc, _, err := f.Entry("modlist")
	if err != nil {
		return nil, fmt.Errorf("no modlist definition inside file: %w", err)
	}
	defer rc.Close()
	var ml Modlist
	if err := json.NewDecoder(rc).Decode(&ml); err != nil {
		return nil, fmt.Errorf("decoding modlist: %w", err)
	}
	if ml.Name == "" && len(ml.Directives) == 0 {
		return nil, errors.New("modlist definition is empty")
	}
	for i := range ml.Directives {
		ml.Directives[i].Type = directiveType(ml.Directives[i].Type)
	}
	return &ml, nil
}

// directiveType normalizes a directive's "$type". Wabbajack 2.x wrote
// names like "FromArchive, Wabbajack.Lib" and 3.x still writes
// "MergedPatch, Wabbajack.Lib"; both forms are valid.
func directiveType(t string) string {
	t, _, _ = strings.Cut(t, ",")
	return strings.TrimSpace(t)
}

var errNotFound = errors.New("not found")

// IsNotFound reports whether err came from a missing entry.
func IsNotFound(err error) bool { return errors.Is(err, errNotFound) }
