package inflate

import (
	"bytes"
	"compress/flate"
	"io"
	"math/rand"
	"strings"
	"testing"
)

func samples() map[string][]byte {
	rng := rand.New(rand.NewSource(1))
	random := make([]byte, 300<<10)
	rng.Read(random)
	var text strings.Builder
	for i := 0; text.Len() < 1<<20; i++ {
		text.WriteString("[Display]\nfShadowDistance=")
		text.WriteString(strings.Repeat("8", i%17))
		text.WriteString("\nbFull Screen=1\n")
	}
	mixed := append(append([]byte{}, random[:70<<10]...), []byte(text.String()[:200<<10])...)
	return map[string][]byte{
		"empty":  {},
		"byte":   {42},
		"runs":   bytes.Repeat([]byte("ab"), 100<<10),
		"random": random,
		"text":   []byte(text.String()),
		"mixed":  mixed,
	}
}

func TestDeflateMatchesStdlib(t *testing.T) {
	for name, data := range samples() {
		for _, level := range []int{flate.NoCompression, flate.BestSpeed, flate.DefaultCompression, flate.BestCompression, flate.HuffmanOnly} {
			var buf bytes.Buffer
			w, _ := flate.NewWriter(&buf, level)
			w.Write(data)
			w.Close()
			got, err := io.ReadAll(NewReader(bytes.NewReader(buf.Bytes())))
			if err != nil || !bytes.Equal(got, data) {
				t.Errorf("%s level %d: err %v, %d bytes (want %d)", name, level, err, len(got), len(data))
			}
		}
	}
}

func TestTruncated(t *testing.T) {
	var buf bytes.Buffer
	w, _ := flate.NewWriter(&buf, flate.DefaultCompression)
	w.Write(samples()["text"])
	w.Close()
	_, err := io.ReadAll(NewReader(bytes.NewReader(buf.Bytes()[:buf.Len()/2])))
	if err != io.ErrUnexpectedEOF {
		t.Errorf("err = %v, want unexpected EOF", err)
	}
}

// bitWriter emits a Deflate bit stream for hand-built test blocks.
type bitWriter struct {
	out []byte
	acc uint64
	n   uint
}

func (w *bitWriter) bits(v uint64, n uint) {
	w.acc |= v << w.n
	w.n += n
	for w.n >= 8 {
		w.out = append(w.out, byte(w.acc))
		w.acc >>= 8
		w.n -= 8
	}
}

// code writes a Huffman code MSB first.
func (w *bitWriter) code(c uint64, n uint) {
	for i := int(n) - 1; i >= 0; i-- {
		w.bits(c>>uint(i)&1, 1)
	}
}

func (w *bitWriter) bytes() []byte {
	if w.n > 0 {
		w.out = append(w.out, byte(w.acc))
	}
	return w.out
}

// fixedLit writes a literal/length symbol with the fixed Huffman code.
func (w *bitWriter) fixedLit(sym int) {
	switch {
	case sym < 144:
		w.code(uint64(0x30+sym), 8)
	case sym < 256:
		w.code(uint64(0x190+sym-144), 9)
	case sym < 280:
		w.code(uint64(sym-256), 7)
	default:
		w.code(uint64(0xc0+sym-280), 8)
	}
}

// TestDeflate64Codes builds a fixed-Huffman block that uses what only
// Deflate64 has: a distance beyond 32 KiB (code 30) and length code 285
// with a 16-bit extra field.
func TestDeflate64Codes(t *testing.T) {
	rng := rand.New(rand.NewSource(2))
	prefix := make([]byte, 40000)
	rng.Read(prefix)

	w := &bitWriter{}
	// Block 1: stored, holds the prefix (two stored blocks of <= 65535).
	w.bits(0, 1)
	w.bits(0, 2)
	w.bits(0, 8-3) // align to byte (stream starts byte-aligned, 3 bits used)
	w.bits(uint64(len(prefix)), 16)
	w.bits(uint64(^uint16(len(prefix))), 16)
	for _, b := range prefix {
		w.bits(uint64(b), 8)
	}
	// Block 2: final, fixed Huffman: copy 1000 bytes from distance 40000.
	w.bits(1, 1)
	w.bits(1, 2)
	w.fixedLit(285)
	w.bits(1000-3, 16) // length = 3 + extra
	w.code(30, 5)      // distance code 30: base 32769, 14 extra bits
	w.bits(40000-32769, 14)
	w.fixedLit(256)

	got, err := io.ReadAll(NewReader64(bytes.NewReader(w.bytes())))
	if err != nil {
		t.Fatal(err)
	}
	want := append(append([]byte{}, prefix...), prefix[:1000]...)
	if !bytes.Equal(got, want) {
		t.Fatalf("got %d bytes, want %d (mismatch)", len(got), len(want))
	}

	// Read as plain Deflate the same bits mean something else (code 285 has
	// no extra bits there), so the output must not come out right.
	if plain, _ := io.ReadAll(NewReader(bytes.NewReader(w.bytes()))); bytes.Equal(plain, want) {
		t.Error("plain Deflate decoded Deflate64-only codes")
	}
}

func BenchmarkInflate(b *testing.B) {
	data := samples()["mixed"]
	var buf bytes.Buffer
	fw, _ := flate.NewWriter(&buf, flate.DefaultCompression)
	fw.Write(data)
	fw.Close()
	b.SetBytes(int64(len(data)))
	for i := 0; i < b.N; i++ {
		io.Copy(io.Discard, NewReader(bytes.NewReader(buf.Bytes())))
	}
}
