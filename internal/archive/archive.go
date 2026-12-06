// Package archive walks the files of zip, 7z and rar archives without
// extracting them to disk. All formats are handled in pure Go.
package archive

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/bodgit/sevenzip"
	"github.com/nwaples/rardecode/v2"
)

// Entry is a regular file inside an archive.
type Entry struct {
	Path string // '/' separated
	Size int64
}

// WalkFunc is called for every regular file. Open may be called at most once
// and only during the callback.
type WalkFunc func(e Entry, open func() (io.ReadCloser, error)) error

var ErrUnsupported = errors.New("unsupported archive format (expected zip, 7z or rar)")

// Walk detects the archive format from its magic bytes and visits each file.
func Walk(path string, fn WalkFunc) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	var magic [8]byte
	n, _ := io.ReadFull(f, magic[:])
	f.Close()

	switch m := magic[:n]; {
	case bytes.HasPrefix(m, []byte("PK\x03\x04")), bytes.HasPrefix(m, []byte("PK\x05\x06")):
		return walkZip(path, fn)
	case bytes.HasPrefix(m, []byte("7z\xBC\xAF\x27\x1C")):
		return walk7z(path, fn)
	case bytes.HasPrefix(m, []byte("Rar!\x1A\x07")):
		return walkRar(path, fn)
	default:
		return ErrUnsupported
	}
}

func walkZip(path string, fn WalkFunc) error {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return fmt.Errorf("reading zip: %w", err)
	}
	defer zr.Close()
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		f := f
		e := Entry{Path: clean(f.Name), Size: int64(f.UncompressedSize64)}
		if err := fn(e, func() (io.ReadCloser, error) { return openZip(f) }); err != nil {
			return err
		}
	}
	return nil
}

func walk7z(path string, fn WalkFunc) error {
	r, err := sevenzip.OpenReader(path)
	if err != nil {
		return fmt.Errorf("reading 7z: %w", err)
	}
	defer r.Close()
	// Files are visited in archive order, which lets the decoder stream solid
	// blocks instead of re-decompressing them per file.
	for _, f := range r.File {
		info := f.FileInfo()
		if info.IsDir() {
			continue
		}
		f := f
		e := Entry{Path: clean(f.Name), Size: info.Size()}
		if err := fn(e, func() (io.ReadCloser, error) { return f.Open() }); err != nil {
			return err
		}
	}
	return nil
}

func walkRar(path string, fn WalkFunc) error {
	r, err := rardecode.OpenReader(path)
	if err != nil {
		return fmt.Errorf("reading rar: %w", err)
	}
	defer r.Close()
	for {
		h, err := r.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("reading rar: %w", err)
		}
		if h.IsDir {
			continue
		}
		e := Entry{Path: clean(h.Name), Size: h.UnPackedSize}
		if err := fn(e, func() (io.ReadCloser, error) { return io.NopCloser(r), nil }); err != nil {
			return err
		}
	}
}

func clean(p string) string {
	p = strings.ReplaceAll(p, `\`, "/")
	return strings.TrimPrefix(p, "./")
}
