// Package inflate decodes raw Deflate (RFC 1951) and Deflate64 streams.
//
// Go's compress/flate has no Deflate64 support, yet 7-Zip and Windows use it
// for large zip files. Deflate64 is Deflate with a 64 KiB window, a 16-bit
// extra field on length code 285, and two more distance codes.
package inflate

import (
	"bufio"
	"errors"
	"io"
)

var ErrCorrupt = errors.New("inflate: corrupt input")

type format struct {
	window    int
	len285    int // base length of code 285
	len285Ext int // extra bits of code 285
	distCodes int
}

var (
	deflate   = format{window: 32 << 10, len285: 258, len285Ext: 0, distCodes: 30}
	deflate64 = format{window: 64 << 10, len285: 3, len285Ext: 16, distCodes: 32}
)

// NewReader decodes a raw Deflate stream.
func NewReader(r io.Reader) io.ReadCloser { return newDecoder(r, deflate) }

// NewReader64 decodes a raw Deflate64 stream.
func NewReader64(r io.Reader) io.ReadCloser { return newDecoder(r, deflate64) }

var (
	lenBase  = [29]int{3, 4, 5, 6, 7, 8, 9, 10, 11, 13, 15, 17, 19, 23, 27, 31, 35, 43, 51, 59, 67, 83, 99, 115, 131, 163, 195, 227, 258}
	lenExtra = [29]int{0, 0, 0, 0, 0, 0, 0, 0, 1, 1, 1, 1, 2, 2, 2, 2, 3, 3, 3, 3, 4, 4, 4, 4, 5, 5, 5, 5, 0}
	distBase = [32]int{1, 2, 3, 4, 5, 7, 9, 13, 17, 25, 33, 49, 65, 97, 129, 193, 257, 385, 513, 769, 1025, 1537,
		2049, 3073, 4097, 6145, 8193, 12289, 16385, 24577, 32769, 49153}
	distExtra = [32]int{0, 0, 0, 0, 1, 1, 2, 2, 3, 3, 4, 4, 5, 5, 6, 6, 7, 7, 8, 8, 9, 9, 10, 10, 11, 11, 12, 12, 13, 13, 14, 14}
	clOrder   = [19]int{16, 17, 18, 0, 8, 7, 9, 6, 10, 5, 11, 4, 12, 3, 13, 2, 14, 1, 15}
)

type decoder struct {
	f   format
	br  bitReader
	buf []byte // window history followed by decoded, not yet read bytes
	pos int    // read position in buf
	eof bool
	err error

	fixedLit, fixedDist *huffman
}

func newDecoder(r io.Reader, f format) *decoder {
	br, ok := r.(io.ByteReader)
	if !ok {
		br = bufio.NewReaderSize(r, 64<<10)
	}
	return &decoder{f: f, br: bitReader{r: br}}
}

func (d *decoder) Read(p []byte) (int, error) {
	for d.pos == len(d.buf) {
		if d.err != nil {
			return 0, d.err
		}
		if d.eof {
			return 0, io.EOF
		}
		// Keep one window of history for back-references.
		if keep := len(d.buf) - d.f.window; keep > 0 {
			d.buf = append(d.buf[:0], d.buf[keep:]...)
			d.pos = len(d.buf)
		}
		d.err = d.block()
		if d.err == io.EOF || d.err == io.ErrUnexpectedEOF {
			d.err = io.ErrUnexpectedEOF
		}
	}
	n := copy(p, d.buf[d.pos:])
	d.pos += n
	return n, nil
}

func (d *decoder) Close() error { return nil }

func (d *decoder) block() error {
	final, err := d.br.bits(1)
	if err != nil {
		return err
	}
	typ, err := d.br.bits(2)
	if err != nil {
		return err
	}
	d.eof = final == 1
	switch typ {
	case 0:
		return d.stored()
	case 1:
		if d.fixedLit == nil {
			d.fixedLit, d.fixedDist = d.fixed()
		}
		return d.codes(d.fixedLit, d.fixedDist)
	case 2:
		lit, dist, err := d.dynamic()
		if err != nil {
			return err
		}
		return d.codes(lit, dist)
	}
	return ErrCorrupt
}

func (d *decoder) stored() error {
	d.br.align()
	n, err := d.br.bits(16)
	if err != nil {
		return err
	}
	nn, err := d.br.bits(16)
	if err != nil {
		return err
	}
	if n != ^nn&0xffff {
		return ErrCorrupt
	}
	for i := 0; i < int(n); i++ {
		b, err := d.br.bits(8)
		if err != nil {
			return err
		}
		d.buf = append(d.buf, byte(b))
	}
	return nil
}

func (d *decoder) fixed() (*huffman, *huffman) {
	var lens [288]int
	for i := range lens {
		switch {
		case i < 144:
			lens[i] = 8
		case i < 256:
			lens[i] = 9
		case i < 280:
			lens[i] = 7
		default:
			lens[i] = 8
		}
	}
	dl := make([]int, d.f.distCodes)
	for i := range dl {
		dl[i] = 5
	}
	lit, _ := newHuffman(lens[:])
	dist, _ := newHuffman(dl)
	return lit, dist
}

func (d *decoder) dynamic() (*huffman, *huffman, error) {
	hlit, err := d.br.bits(5)
	if err != nil {
		return nil, nil, err
	}
	hdist, err := d.br.bits(5)
	if err != nil {
		return nil, nil, err
	}
	hclen, err := d.br.bits(4)
	if err != nil {
		return nil, nil, err
	}
	nlit, ndist := int(hlit)+257, int(hdist)+1
	if nlit > 286 && d.f.len285Ext == 0 || nlit > 288 || ndist > d.f.distCodes {
		return nil, nil, ErrCorrupt
	}
	var clLens [19]int
	for i := 0; i < int(hclen)+4; i++ {
		v, err := d.br.bits(3)
		if err != nil {
			return nil, nil, err
		}
		clLens[clOrder[i]] = int(v)
	}
	cl, err := newHuffman(clLens[:])
	if err != nil {
		return nil, nil, err
	}
	lens := make([]int, nlit+ndist)
	for i := 0; i < len(lens); {
		sym, err := cl.decode(&d.br)
		if err != nil {
			return nil, nil, err
		}
		if sym < 16 {
			lens[i] = sym
			i++
			continue
		}
		var rep, val int
		switch sym {
		case 16:
			if i == 0 {
				return nil, nil, ErrCorrupt
			}
			n, err := d.br.bits(2)
			if err != nil {
				return nil, nil, err
			}
			rep, val = 3+int(n), lens[i-1]
		case 17:
			n, err := d.br.bits(3)
			if err != nil {
				return nil, nil, err
			}
			rep = 3 + int(n)
		default:
			n, err := d.br.bits(7)
			if err != nil {
				return nil, nil, err
			}
			rep = 11 + int(n)
		}
		if i+rep > len(lens) {
			return nil, nil, ErrCorrupt
		}
		for ; rep > 0; rep-- {
			lens[i] = val
			i++
		}
	}
	if lens[256] == 0 {
		return nil, nil, ErrCorrupt
	}
	lit, err := newHuffman(lens[:nlit])
	if err != nil {
		return nil, nil, err
	}
	dist, err := newHuffman(lens[nlit:])
	if err != nil {
		return nil, nil, err
	}
	return lit, dist, nil
}

func (d *decoder) codes(lit, dist *huffman) error {
	for {
		sym, err := lit.decode(&d.br)
		if err != nil {
			return err
		}
		switch {
		case sym < 256:
			d.buf = append(d.buf, byte(sym))
			continue
		case sym == 256:
			return nil
		case sym > 285:
			return ErrCorrupt
		}
		i := sym - 257
		length, extra := lenBase[i], lenExtra[i]
		if sym == 285 {
			length, extra = d.f.len285, d.f.len285Ext
		}
		if extra > 0 {
			v, err := d.br.bits(uint(extra))
			if err != nil {
				return err
			}
			length += int(v)
		}
		ds, err := dist.decode(&d.br)
		if err != nil {
			return err
		}
		if ds >= d.f.distCodes {
			return ErrCorrupt
		}
		distance := distBase[ds]
		if e := distExtra[ds]; e > 0 {
			v, err := d.br.bits(uint(e))
			if err != nil {
				return err
			}
			distance += int(v)
		}
		start := len(d.buf) - distance
		if start < 0 || distance > d.f.window {
			return ErrCorrupt
		}
		// Byte by byte: the source may overlap what is being written.
		for j := 0; j < length; j++ {
			d.buf = append(d.buf, d.buf[start+j])
		}
	}
}

// bitReader reads bits LSB first.
type bitReader struct {
	r     io.ByteReader
	acc   uint64
	n     uint
	ended bool
}

func (b *bitReader) fill(need uint) {
	for b.n < need && !b.ended {
		c, err := b.r.ReadByte()
		if err != nil {
			b.ended = true
			return
		}
		b.acc |= uint64(c) << b.n
		b.n += 8
	}
}

func (b *bitReader) bits(n uint) (uint32, error) {
	b.fill(n)
	if b.n < n {
		return 0, io.ErrUnexpectedEOF
	}
	v := uint32(b.acc & (1<<n - 1))
	b.acc >>= n
	b.n -= n
	return v, nil
}

func (b *bitReader) align() {
	drop := b.n % 8
	b.acc >>= drop
	b.n -= drop
}

// huffman is a canonical Huffman code decoded with a single lookup table
// indexed by the next maxLen bits (reversed, as Deflate stores codes MSB
// first in an LSB-first stream).
type huffman struct {
	table  []uint32 // symbol<<4 | length; 0 marks an invalid code
	maxLen uint
}

func newHuffman(lens []int) (*huffman, error) {
	var count [16]int
	maxLen := 0
	for _, l := range lens {
		if l > 15 {
			return nil, ErrCorrupt
		}
		count[l]++
		maxLen = max(maxLen, l)
	}
	h := &huffman{maxLen: uint(maxLen)}
	if maxLen == 0 {
		return h, nil // no codes: any use is an error
	}
	count[0] = 0
	var next [16]int
	code := 0
	for l := 1; l <= 15; l++ {
		code = (code + count[l-1]) << 1
		next[l] = code
	}
	h.table = make([]uint32, 1<<maxLen)
	for sym, l := range lens {
		if l == 0 {
			continue
		}
		c := next[l]
		next[l]++
		if c >= 1<<l {
			return nil, ErrCorrupt // over-subscribed
		}
		rev := 0
		for i := 0; i < l; i++ {
			rev = rev<<1 | (c>>i)&1
		}
		for i := rev; i < len(h.table); i += 1 << l {
			h.table[i] = uint32(sym)<<4 | uint32(l)
		}
	}
	return h, nil
}

func (h *huffman) decode(b *bitReader) (int, error) {
	if h.maxLen == 0 {
		return 0, ErrCorrupt
	}
	b.fill(h.maxLen)
	// Near the end of the stream fewer than maxLen bits may remain; the
	// missing high bits read as zero and the code length check catches
	// codes that would need them.
	e := h.table[b.acc&(1<<h.maxLen-1)]
	l := uint(e & 15)
	if l == 0 {
		return 0, ErrCorrupt
	}
	if l > b.n {
		return 0, io.ErrUnexpectedEOF
	}
	b.acc >>= l
	b.n -= l
	return int(e >> 4), nil
}
