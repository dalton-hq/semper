package engine

import (
	"crypto/sha256"
	"encoding/base32"
	"strings"

	"github.com/dalton-hq/semper/internal/provider"
)

// ID derives a stable id from its parts (ARCHITECTURE 6.4):
// kind + "_" + the first 20 characters of base32(sha256(parts joined by NUL)), lower case.
// The same input always gives the same id, so a replay rebuilds the same rows.
func ID(kind string, parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return kind + "_" + strings.ToLower(base32.StdEncoding.EncodeToString(sum[:]))[:20]
}

// AskInterruptID is the id of the interrupt an ask raises: one per entry.
func AskInterruptID(p provider.ID, botID, entryID string) string {
	return ID("int", "ask", string(p), botID, entryID)
}
