// Package mcpserver exposes a small set of client and order tools over the
// Model Context Protocol (Streamable HTTP).
package mcpserver

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strconv"
)

const defaultListenAddr = ":8081"

// Config is the identity and token of the single MCP user.
type Config struct {
	TokenHash   [sha256.Size]byte
	UserID      uint
	WorkspaceID uint
	ListenAddr  string
}

// LoadConfig reads the MCP_* variables. It returns nil without an error when
// none of them is set, which keeps MCP disabled. Errors never include values.
func LoadConfig(getenv func(string) string) (*Config, error) {
	hash, user, workspace, addr := getenv("MCP_TOKEN_SHA256"), getenv("MCP_USER_ID"), getenv("MCP_WORKSPACE_ID"), getenv("MCP_LISTEN_ADDR")
	if hash == "" && user == "" && workspace == "" && addr == "" {
		return nil, nil
	}
	cfg := &Config{ListenAddr: addr}
	if cfg.ListenAddr == "" {
		cfg.ListenAddr = defaultListenAddr
	}
	decoded, err := hex.DecodeString(hash)
	if err != nil || len(decoded) != sha256.Size {
		return nil, errors.New("MCP_TOKEN_SHA256 must be set to 64 hexadecimal characters")
	}
	copy(cfg.TokenHash[:], decoded)
	if cfg.UserID, err = positiveID(user); err != nil {
		return nil, errors.New("MCP_USER_ID must be set to a positive integer")
	}
	if cfg.WorkspaceID, err = positiveID(workspace); err != nil {
		return nil, errors.New("MCP_WORKSPACE_ID must be set to a positive integer")
	}
	return cfg, nil
}

func positiveID(value string) (uint, error) {
	id, err := strconv.ParseUint(value, 10, 32)
	if err == nil && id == 0 {
		err = errors.New("zero ID")
	}
	return uint(id), err
}
