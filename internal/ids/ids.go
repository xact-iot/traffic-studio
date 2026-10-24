// Package ids creates stable object IDs (STO-05) and XACT-safe device names (XI-05).
package ids

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"
	"unicode"

	"github.com/google/uuid"
	"golang.org/x/text/unicode/norm"
)

// New returns a time-ordered UUIDv7 string. IDs are globally unique so that
// configuration can later be promoted between installations (PRM).
func New() string {
	id, err := uuid.NewV7()
	if err != nil {
		return uuid.NewString()
	}
	return id.String()
}

// Valid reports whether s is a UUID in canonical form.
func Valid(s string) bool {
	_, err := uuid.Parse(s)
	return err == nil && len(s) == 36
}

// Secret returns n random bytes as hex, for tickets and keys.
func Secret(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic("crypto/rand unavailable: " + err.Error())
	}
	return hex.EncodeToString(b)
}

// Hash returns the hex SHA-256 of s. Secrets are only ever stored as hashes.
func Hash(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

var nonToken = regexp.MustCompile(`[^A-Z0-9]+`)

// MaxDeviceName is XACT's device token limit.
const MaxDeviceName = 64

// DeviceName converts a human label such as "Main Rd / 2nd Ave" into an XACT
// device token such as MAIN_RD__2ND_AVE. Parts are joined by a double
// underscore. Accents are folded and anything else becomes a single underscore.
func DeviceName(parts ...string) string {
	var cleaned []string
	for _, p := range parts {
		p = strings.ToUpper(fold(p))
		p = strings.Trim(nonToken.ReplaceAllString(p, "_"), "_")
		if p != "" {
			cleaned = append(cleaned, p)
		}
	}
	name := strings.Join(cleaned, "__")
	if name == "" {
		name = "UNNAMED"
	}
	if name[0] >= '0' && name[0] <= '9' {
		name = "N_" + name
	}
	if len(name) > MaxDeviceName {
		name = strings.TrimRight(name[:MaxDeviceName], "_")
	}
	return name
}

// UniqueDeviceName appends a stable short suffix derived from key when name is
// already taken, so repeated imports produce the same names.
func UniqueDeviceName(name, key string, taken map[string]bool) string {
	if !taken[name] {
		taken[name] = true
		return name
	}
	suffix := "_" + Hash(key)[:8]
	base := name
	if len(base)+len(suffix) > MaxDeviceName {
		base = strings.TrimRight(base[:MaxDeviceName-len(suffix)], "_")
	}
	out := base + suffix
	for i := 2; taken[out]; i++ {
		out = base + suffix[:len(suffix)-1] + string(rune('0'+i%10))
	}
	taken[out] = true
	return out
}

func fold(s string) string {
	var b strings.Builder
	for _, r := range norm.NFD.String(s) {
		if unicode.Is(unicode.Mn, r) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}
