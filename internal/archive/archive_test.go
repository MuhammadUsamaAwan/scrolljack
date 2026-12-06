package archive

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/klauspost/compress/zstd"
	"github.com/ulikunitz/xz"
	"github.com/ulikunitz/xz/lzma"
)

// "hello bzip2 hello bzip2\n" compressed with `bzip2 -9`.
var bzip2Hello = []byte{0x42, 0x5a, 0x68, 0x39, 0x31, 0x41, 0x59, 0x26, 0x53, 0x59, 0xb7, 0x67, 0xc1, 0x3b, 0x00, 0x00,
	0x05, 0xd9, 0x80, 0x00, 0x10, 0x40, 0x00, 0x10, 0x00, 0x12, 0x64, 0xc0, 0x10, 0x20, 0x00, 0x20, 0xaa, 0x80, 0x34,
	0xf5, 0x08, 0x06, 0x9a, 0x68, 0xc5, 0x2f, 0xe6, 0x9d, 0x5f, 0x71, 0x48, 0x44, 0x7c, 0x5d, 0xc9, 0x14, 0xe1, 0x42,
	0x42, 0xdd, 0x9f, 0x04, 0xec}

type rawEntry struct {
	name       string
	method     uint16
	compressed []byte
	plain      []byte
	badCRC     bool
}

func encode(t *testing.T, method uint16, plain []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	switch method {
	case methodDeflate64:
		// Literal-only Deflate is also valid Deflate64 (no length/distance
		// codes, which is where the formats differ).
		w, _ := flate.NewWriter(&buf, flate.HuffmanOnly)
		w.Write(plain)
		w.Close()
	case methodLZMA:
		var classic bytes.Buffer
		w, err := lzma.WriterConfig{SizeInHeader: true, Size: int64(len(plain))}.NewWriter(&classic)
		if err != nil {
			t.Fatal(err)
		}
		w.Write(plain)
		w.Close()
		c := classic.Bytes()
		buf.Write([]byte{0x10, 0x02, 0x05, 0x00}) // LZMA SDK version, 5 property bytes
		buf.Write(c[:5])
		buf.Write(c[13:])
	case methodZstd:
		enc, _ := zstd.NewWriter(nil)
		buf.Write(enc.EncodeAll(plain, nil))
	case methodXZ:
		w, _ := xz.NewWriter(&buf)
		w.Write(plain)
		w.Close()
	}
	return buf.Bytes()
}

func writeRawZip(t *testing.T, entries []rawEntry) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "test.zip")
	f, _ := os.Create(p)
	zw := zip.NewWriter(f)
	for _, e := range entries {
		crc := crc32.ChecksumIEEE(e.plain)
		if e.badCRC {
			crc++
		}
		w, err := zw.CreateRaw(&zip.FileHeader{
			Name: e.name, Method: e.method, CRC32: crc,
			CompressedSize64: uint64(len(e.compressed)), UncompressedSize64: uint64(len(e.plain)),
		})
		if err != nil {
			t.Fatal(err)
		}
		w.Write(e.compressed)
	}
	zw.Close()
	f.Close()
	return p
}

func readAll(t *testing.T, path string) (map[string][]byte, error) {
	t.Helper()
	out := map[string][]byte{}
	err := Walk(path, func(e Entry, open func() (io.ReadCloser, error)) error {
		rc, err := open()
		if err != nil {
			return err
		}
		defer rc.Close()
		b, err := io.ReadAll(rc)
		out[e.Path] = b
		return err
	})
	return out, err
}

func TestZipMethods(t *testing.T) {
	plain := []byte(strings.Repeat("Skyrim textures/meshes 0123456789\n", 500))
	var entries []rawEntry
	for name, m := range map[string]uint16{"deflate64.txt": methodDeflate64, "lzma.txt": methodLZMA, "zstd.txt": methodZstd, "xz.txt": methodXZ} {
		entries = append(entries, rawEntry{name: name, method: m, compressed: encode(t, m, plain), plain: plain})
	}
	entries = append(entries,
		rawEntry{name: "bzip2.txt", method: methodBzip2, compressed: bzip2Hello, plain: []byte("hello bzip2 hello bzip2\n")},
		rawEntry{name: "folder\\stored.txt", method: zip.Store, compressed: []byte("plain"), plain: []byte("plain")},
	)
	got, err := readAll(t, writeRawZip(t, entries))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		name := strings.ReplaceAll(e.name, `\`, "/")
		if !bytes.Equal(got[name], e.plain) {
			t.Errorf("%s: got %d bytes, want %d", name, len(got[name]), len(e.plain))
		}
	}
}

func TestZipChecksumMismatch(t *testing.T) {
	plain := []byte(strings.Repeat("x", 1000))
	p := writeRawZip(t, []rawEntry{{name: "a", method: methodZstd, compressed: encode(t, methodZstd, plain), plain: plain, badCRC: true}})
	if _, err := readAll(t, p); err != errChecksum {
		t.Errorf("err = %v, want checksum error", err)
	}
}

func TestZipUnsupportedMethodNamed(t *testing.T) {
	p := writeRawZip(t, []rawEntry{{name: "a.esp", method: methodPPMd, compressed: []byte{1, 2, 3}, plain: []byte("abc")}})
	_, err := readAll(t, p)
	if err == nil || !strings.Contains(err.Error(), "PPMd") || !strings.Contains(err.Error(), "a.esp") {
		t.Errorf("err = %v", err)
	}
}
