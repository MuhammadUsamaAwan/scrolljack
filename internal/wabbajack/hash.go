package wabbajack

import (
	"encoding/base64"
	"encoding/binary"
	"hash"
	"io"

	"github.com/cespare/xxhash/v2"
)

// Hasher returns a hash.Hash computing Wabbajack's file hash (xxHash64).
// Use EncodeHash on its Sum64 to get the string form found in modlists.
func Hasher() *xxhash.Digest { return xxhash.New() }

// EncodeHash formats an xxHash64 value the way Wabbajack does: base64 of the
// little endian bytes.
func EncodeHash(sum uint64) string {
	var buf [8]byte
	binary.LittleEndian.PutUint64(buf[:], sum)
	return base64.StdEncoding.EncodeToString(buf[:])
}

// HashReader hashes everything read from r.
func HashReader(r io.Reader) (string, error) {
	h := Hasher()
	if _, err := io.Copy(h, r); err != nil {
		return "", err
	}
	return EncodeHash(h.Sum64()), nil
}

var _ hash.Hash64 = (*xxhash.Digest)(nil)
