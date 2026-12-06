// Package patch applies Wabbajack's Octodiff binary patches.
package patch

import (
	"bufio"
	"fmt"
	"io"
	"os"

	"scrolljack/internal/wabbajack"

	"github.com/OctopusDeploy/go-octodiff/pkg/octodiff"
)

// Result describes a patch application.
type Result struct {
	SourceHash string
	OutputHash string
	OutputSize int64
}

// Apply patches the file at srcPath with delta, writing the result to dstPath.
func Apply(srcPath string, delta io.Reader, dstPath string) (*Result, error) {
	src, err := os.Open(srcPath)
	if err != nil {
		return nil, err
	}
	defer src.Close()

	srcHash, err := wabbajack.HashReader(src)
	if err != nil {
		return nil, fmt.Errorf("hashing source file: %w", err)
	}
	if _, err := src.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}

	dst, err := os.Create(dstPath)
	if err != nil {
		return nil, err
	}
	defer dst.Close()

	h := wabbajack.Hasher()
	w := bufio.NewWriter(io.MultiWriter(dst, h))
	cw := &countWriter{w: w}
	if err := octodiff.ApplyDelta(src, octodiff.NewBinaryDeltaReader(bufio.NewReader(delta)), cw); err != nil {
		return nil, fmt.Errorf("applying patch (is this the right source file?): %w", err)
	}
	if err := w.Flush(); err != nil {
		return nil, err
	}
	if err := dst.Close(); err != nil {
		return nil, err
	}
	return &Result{SourceHash: srcHash, OutputHash: wabbajack.EncodeHash(h.Sum64()), OutputSize: cw.n}, nil
}

type countWriter struct {
	w io.Writer
	n int64
}

func (c *countWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}
