package models

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"strings"
	"time"
)

const mcpTokenPrefix = "bvmcp_"

// MCPToken gives an MCP client one user's access to one workspace.
// Only the hash is stored; revoking a token deletes its row.
type MCPToken struct {
	ID          uint       `json:"id" gorm:"primaryKey"`
	CreatedAt   time.Time  `json:"created_at" gorm:"not null"`
	UserID      uint       `json:"-" gorm:"not null;index"`
	WorkspaceID uint       `json:"workspace_id" gorm:"not null"`
	Name        string     `json:"name" gorm:"not null;size:100"`
	TokenHash   string     `json:"-" gorm:"not null;size:64;uniqueIndex"`
	ExpiresAt   *time.Time `json:"expires_at"`
	LastUsedAt  *time.Time `json:"last_used_at"`
}

// NewMCPTokenSecret returns a random token to show once.
func NewMCPTokenSecret() string {
	raw := make([]byte, 32)
	_, _ = rand.Read(raw) // crypto/rand.Read never returns an error
	return mcpTokenPrefix + base64.RawURLEncoding.EncodeToString(raw)
}

// HashMCPToken returns the stored form of a token, or false if it cannot be one.
func HashMCPToken(secret string) (string, bool) {
	encoded, ok := strings.CutPrefix(secret, mcpTokenPrefix)
	if raw, err := base64.RawURLEncoding.DecodeString(encoded); !ok || err != nil || len(raw) != 32 {
		return "", false
	}
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:]), true
}
