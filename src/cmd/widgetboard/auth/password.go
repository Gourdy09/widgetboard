package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"strconv"
	"strings"
)

// Passwords are stored as PBKDF2-HMAC-SHA256 records ("pbkdf2-sha256$<iterations>$<salt>$<hash>").
// It is implemented here because the module deliberately has no dependencies (x/crypto is not
// available and crypto/pbkdf2 needs Go 1.24). The iteration count is stored in the record, so it can
// be raised later without invalidating existing passwords.
const (
	recordPrefix     = "pbkdf2-sha256"
	defaultIter      = 600_000 // OWASP's figure for PBKDF2-HMAC-SHA256
	minIter, maxIter = 1_000, 5_000_000
	saltLen, keyLen  = 16, 32
)

func pbkdf2SHA256(password, salt []byte, iter, length int) []byte {
	prf := hmac.New(sha256.New, password)
	hLen := prf.Size()
	blocks := (length + hLen - 1) / hLen
	out := make([]byte, 0, blocks*hLen)
	u := make([]byte, hLen)
	var counter [4]byte
	for b := 1; b <= blocks; b++ {
		prf.Reset()
		prf.Write(salt)
		binary.BigEndian.PutUint32(counter[:], uint32(b))
		prf.Write(counter[:])
		u = prf.Sum(u[:0])
		t := append([]byte(nil), u...)
		for i := 1; i < iter; i++ {
			prf.Reset()
			prf.Write(u)
			u = prf.Sum(u[:0])
			for j := range t {
				t[j] ^= u[j]
			}
		}
		out = append(out, t...)
	}
	return out[:length]
}

// HashPassword returns a new storable record for password.
func HashPassword(password string) (string, error) { return hashWithIter(password, defaultIter) }

func hashWithIter(password string, iter int) (string, error) {
	salt := make([]byte, saltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	dk := pbkdf2SHA256([]byte(password), salt, iter, keyLen)
	enc := base64.RawStdEncoding
	return fmt.Sprintf("%s$%d$%s$%s", recordPrefix, iter, enc.EncodeToString(salt), enc.EncodeToString(dk)), nil
}

// VerifyPassword reports whether password matches record. A malformed record never matches.
func VerifyPassword(record, password string) bool {
	parts := strings.Split(record, "$")
	if len(parts) != 4 || parts[0] != recordPrefix {
		return false
	}
	iter, err := strconv.Atoi(parts[1])
	if err != nil || iter < minIter || iter > maxIter {
		return false
	}
	enc := base64.RawStdEncoding
	salt, err1 := enc.DecodeString(parts[2])
	want, err2 := enc.DecodeString(parts[3])
	if err1 != nil || err2 != nil || len(salt) == 0 || len(want) == 0 {
		return false
	}
	got := pbkdf2SHA256([]byte(password), salt, iter, len(want))
	return subtle.ConstantTimeCompare(got, want) == 1
}
