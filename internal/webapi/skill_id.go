package webapi

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"
	"unicode/utf8"
)

const (
	skillIDPrefix       = "sid1"
	maxSkillRefBytes    = 256
	maxSkillIDBytes     = 384
	skillIDChecksumSize = 8
)

var ErrInvalidSkillID = errors.New("webapi: invalid skill_id")

// ValidSkillRef mirrors the portable skill package grammar without parsing a
// package document. A transport locator must never widen the domain key space.
func ValidSkillRef(value string) bool {
	if value == "" || len(value) > maxSkillRefBytes || !utf8.ValidString(value) || strings.Count(value, "@") != 1 {
		return false
	}
	parts := strings.SplitN(value, "@", 2)
	return validSkillRefPart(parts[0]) && validSkillRefPart(parts[1])
}

func validSkillRefPart(value string) bool {
	if value == "" {
		return false
	}
	for _, r := range value {
		if r <= ' ' || r == 0x7f {
			return false
		}
	}
	return true
}

// EncodeSkillID creates a versioned, URL-safe, integrity-checked transport
// locator. The checksum detects damage; it is deliberately not authentication.
func EncodeSkillID(skillRef string) (string, error) {
	if !ValidSkillRef(skillRef) {
		return "", ErrInvalidSkillID
	}
	payload := base64.RawURLEncoding.EncodeToString([]byte(skillRef))
	sum := sha256.Sum256([]byte(skillRef))
	return skillIDPrefix + "." + payload + "." + hex.EncodeToString(sum[:skillIDChecksumSize]), nil
}

// DecodeSkillID rejects malformed, overlong and double-encoded input before a
// Registry port is called.
func DecodeSkillID(value string) (string, error) {
	if value == "" || len(value) > maxSkillIDBytes || strings.ContainsAny(value, "%/\\\r\n") {
		return "", ErrInvalidSkillID
	}
	parts := strings.Split(value, ".")
	if len(parts) != 3 || parts[0] != skillIDPrefix || len(parts[2]) != skillIDChecksumSize*2 {
		return "", ErrInvalidSkillID
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || len(raw) > maxSkillRefBytes || base64.RawURLEncoding.EncodeToString(raw) != parts[1] {
		return "", ErrInvalidSkillID
	}
	provided, err := hex.DecodeString(parts[2])
	if err != nil {
		return "", ErrInvalidSkillID
	}
	sum := sha256.Sum256(raw)
	if subtle.ConstantTimeCompare(provided, sum[:skillIDChecksumSize]) != 1 {
		return "", ErrInvalidSkillID
	}
	ref := string(raw)
	if !ValidSkillRef(ref) {
		return "", ErrInvalidSkillID
	}
	return ref, nil
}
