// Package mcpserver exposes a small set of client, order and cooking plan tools
// over the Model Context Protocol (Streamable HTTP).
package mcpserver

import "errors"

const defaultListenAddr = ":8081"

// Config holds the MCP listener settings. Identity always comes from the token.
type Config struct {
	ListenAddr string
}

// LoadConfig returns nil without an error unless MCP_ENABLED is true.
func LoadConfig(getenv func(string) string) (*Config, error) {
	switch getenv("MCP_ENABLED") {
	case "", "false":
		return nil, nil
	case "true":
	default:
		return nil, errors.New("MCP_ENABLED must be true or false")
	}
	cfg := &Config{ListenAddr: getenv("MCP_LISTEN_ADDR")}
	if cfg.ListenAddr == "" {
		cfg.ListenAddr = defaultListenAddr
	}
	return cfg, nil
}
