package archive

import (
	"archive/zip"
	"bytes"
	"compress/bzip2"
	"encoding/binary"
	"errors"
	"fmt"
	"hash"
	"hash/crc32"
	"io"

	"scrolljack/internal/inflate"

	"github.com/klauspost/compress/zstd"
	"github.com/ulikunitz/xz"
	"github.com/ulikunitz/xz/lzma"
)

// Zip compression methods beyond the Store/Deflate that archive/zip handles.
// 7-Zip, WinRAR and Windows produce these for mod archives.
const (
	methodDeflate64 = 9
	methodBzip2     = 12
	methodLZMA      = 14
	methodZstd      = 93
	methodXZ        = 95
	methodPPMd      = 98
	methodAES       = 99
)

var methodNames = map[uint16]string{
	1: "Shrink", 6: "Implode", methodPPMd: "PPMd", methodAES: "AES encryption", 97: "WavPack", 96: "JPEG",
}

// openZip opens a zip entry with any compression method we can decode and
// verifies its size and CRC-32.
func openZip(f *zip.File) (io.ReadCloser, error) {
	if f.Flags&0x1 != 0 || f.Method == methodAES {
		return nil, fmt.Errorf("%s is password-protected", f.Name)
	}
	if f.Method == zip.Store || f.Method == zip.Deflate {
		return f.Open()
	}
	raw, err := f.OpenRaw()
	if err != nil {
		return nil, err
	}
	var dec io.Reader
	var closer io.Closer
	switch f.Method {
	case methodDeflate64:
		dec = inflate.NewReader64(raw)
	case methodBzip2:
		dec = bzip2.NewReader(raw)
	case methodLZMA:
		dec, err = zipLZMA(raw, f.UncompressedSize64)
	case methodZstd:
		var z *zstd.Decoder
		z, err = zstd.NewReader(raw, zstd.WithDecoderConcurrency(1))
		dec, closer = z, closerFunc(func() error { z.Close(); return nil })
	case methodXZ:
		dec, err = xz.NewReader(raw)
	default:
		name := methodNames[f.Method]
		if name == "" {
			name = fmt.Sprintf("method %d", f.Method)
		}
		return nil, fmt.Errorf("%s uses %s compression, which Scrolljack can't read; re-pack the archive as 7z or a normal zip", f.Name, name)
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", f.Name, err)
	}
	return &checked{r: dec, closer: closer, crc: crc32.NewIEEE(), want: f.CRC32, size: f.UncompressedSize64}, nil
}

// zipLZMA adapts the zip LZMA layout (version, properties size, 5 property
// bytes, data) to a classic .lzma header with the known uncompressed size,
// so streams without an end marker decode too.
func zipLZMA(r io.Reader, size uint64) (io.Reader, error) {
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}
	propSize := binary.LittleEndian.Uint16(hdr[2:])
	if propSize != 5 {
		return nil, errors.New("unexpected LZMA properties")
	}
	var classic [13]byte
	if _, err := io.ReadFull(r, classic[:5]); err != nil {
		return nil, err
	}
	binary.LittleEndian.PutUint64(classic[5:], size)
	return lzma.NewReader(io.MultiReader(bytes.NewReader(classic[:]), r))
}

// checked verifies the decoded size and CRC-32 at the end of the stream.
type checked struct {
	r      io.Reader
	closer io.Closer
	crc    hash.Hash32
	want   uint32
	size   uint64
	n      uint64
}

var errChecksum = errors.New("zip: checksum error")

func (c *checked) Read(p []byte) (int, error) {
	if c.n >= c.size {
		return 0, c.finish()
	}
	if rem := c.size - c.n; uint64(len(p)) > rem {
		p = p[:rem]
	}
	n, err := c.r.Read(p)
	c.crc.Write(p[:n])
	c.n += uint64(n)
	if c.n >= c.size {
		return n, c.finish()
	}
	if err == io.EOF {
		return n, io.ErrUnexpectedEOF
	}
	return n, err
}

func (c *checked) finish() error {
	if c.crc.Sum32() != c.want {
		return errChecksum
	}
	return io.EOF
}

func (c *checked) Close() error {
	if c.closer != nil {
		return c.closer.Close()
	}
	return nil
}

type closerFunc func() error

func (f closerFunc) Close() error { return f() }
