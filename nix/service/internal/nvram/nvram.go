// Package nvram makes the sector that a Plan 9 cpu server reads its
// machine key from at boot (readnvram(2)), so that a QEMU guest can boot
// as a cpu server without prompting: the CI attaches one as a disk and
// passes nvram=/dev/sdF0/data.  It is what 9front's auth/wrkey writes,
// byte for byte, without the legacy p9sk1 DES key.
package nvram

import (
	"crypto/pbkdf2"
	"crypto/sha1"
	"fmt"
)

// Field sizes from 9front's authsrv.h.
const (
	desKeyLen = 7
	configLen = 14
	anameLen  = 28
	domLen    = 48
	aesKeyLen = 16
	passwdLen = 28

	// Size is the size of the Nvrsafe record at the start of the sector.
	Size = desKeyLen + 1 + desKeyLen + 1 + configLen + 1 + anameLen + 1 + domLen + 1 + aesKeyLen + 1
	// SectorSize is the size of what Sector returns.
	SectorSize = 512
)

// Safe is the contents of the record, Nvrsafe in authsrv.h.
type Safe struct {
	AuthID      string // e.g. glenda
	AuthDom     string // e.g. front
	Password    string // the AES machine key is derived from it
	SecstoreKey string // optional
}

// CI is the CI's public test identity; not for production.  authid
// glenda, authdom front, dp9ik password glen||glenda; no secstore or
// p9sk1 key.
var CI = Safe{AuthID: "glenda", AuthDom: "front", Password: "glen||glenda"}

// Sector returns the record padded with zeros to a 512-byte sector.
func (s Safe) Sector() ([]byte, error) {
	switch {
	case s.AuthID == "" || len(s.AuthID) >= anameLen:
		return nil, fmt.Errorf("nvram: authid must have 1 to %d bytes", anameLen-1)
	case s.AuthDom == "" || len(s.AuthDom) >= domLen:
		return nil, fmt.Errorf("nvram: authdom must have 1 to %d bytes", domLen-1)
	case len(s.SecstoreKey) >= configLen:
		return nil, fmt.Errorf("nvram: the secstore key must have fewer than %d bytes", configLen)
	case len(s.Password) >= passwdLen:
		return nil, fmt.Errorf("nvram: the password must have fewer than %d bytes", passwdLen)
	}
	b := make([]byte, SectorSize)
	off := 0
	// put writes a field and its sum, as readnvram does when writing.
	put := func(n int, data []byte, sum bool) {
		copy(b[off:off+n], data)
		if sum {
			b[off+n] = csum(b[off : off+n])
		}
		off += n + 1
	}
	key, err := pbkdf2.Key(sha1.New, s.Password, []byte("Plan 9 key derivation"), 9001, aesKeyLen)
	if err != nil {
		return nil, err
	}
	put(desKeyLen, nil, true)  // machkey: no p9sk1
	put(desKeyLen, nil, false) // authkey: its sum is not written
	put(configLen, []byte(s.SecstoreKey), true)
	put(anameLen, []byte(s.AuthID), true)
	put(domLen, []byte(s.AuthDom), true)
	put(aesKeyLen, key, true)
	return b, nil
}

// csum is nvcsum: 9 plus the bytes, modulo 256.
func csum(b []byte) byte {
	sum := byte(9)
	for _, c := range b {
		sum += c
	}
	return sum
}
