package models

import "time"

// MCPRequest records a completed create call so a retry returns the first result.
// It is written in the same transaction as the created row.
type MCPRequest struct {
	ID          uint      `gorm:"primaryKey"`
	CreatedAt   time.Time `gorm:"not null"`
	WorkspaceID uint      `gorm:"not null;uniqueIndex:idx_mcp_request_key,priority:1"`
	Tool        string    `gorm:"not null;size:64;uniqueIndex:idx_mcp_request_key,priority:2"`
	RequestID   string    `gorm:"not null;size:128;uniqueIndex:idx_mcp_request_key,priority:3"`
	PayloadHash string    `gorm:"not null;size:64"`
	ResultID    uint      `gorm:"not null;default:0"`
}
