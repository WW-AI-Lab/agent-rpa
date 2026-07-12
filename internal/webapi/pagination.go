package webapi

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"
)

var ErrInvalidCursor = errors.New("webapi: invalid cursor")

type cursorPayload struct {
	Version    int    `json:"v"`
	At         string `json:"at"`
	ID         string `json:"id"`
	FilterHash string `json:"filter"`
}

type Cursor struct {
	At time.Time
	ID string
}

func NormalizeLimit(raw string) (int, error) {
	if raw == "" {
		return DefaultLimit, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > MaxLimit {
		return 0, fmt.Errorf("limit: %w", ErrInvalidCursor)
	}
	return n, nil
}

func EncodeCursor(c Cursor, filter any) (string, error) {
	if c.At.IsZero() || c.ID == "" {
		return "", fmt.Errorf("cursor anchor: %w", ErrInvalidCursor)
	}
	p := cursorPayload{Version: 1, At: c.At.UTC().Format(time.RFC3339Nano), ID: c.ID, FilterHash: filterFingerprint(filter)}
	raw, err := json.Marshal(p)
	if err != nil {
		return "", fmt.Errorf("encode cursor: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

func DecodeCursor(raw string, filter any) (Cursor, error) {
	decoded, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return Cursor{}, ErrInvalidCursor
	}
	var p cursorPayload
	if err := json.Unmarshal(decoded, &p); err != nil || p.Version != 1 || p.ID == "" || p.FilterHash != filterFingerprint(filter) {
		return Cursor{}, ErrInvalidCursor
	}
	at, err := time.Parse(time.RFC3339Nano, p.At)
	if err != nil {
		return Cursor{}, ErrInvalidCursor
	}
	return Cursor{At: at, ID: p.ID}, nil
}

func filterFingerprint(filter any) string {
	raw, _ := json.Marshal(filter)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func ETag(value any) (string, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return "", fmt.Errorf("etag: %w", err)
	}
	sum := sha256.Sum256(raw)
	return `"` + hex.EncodeToString(sum[:]) + `"`, nil
}
