package models

import "time"

// MCPRequest records a completed create call so a retry returns the first result.
// It is written in the same transaction as the created row.
type MCPRequest struct {
	ID          uint      `gorm:"primaryKey"`
	CreatedAt   time.Time `gorm:"not null"`
	WorkspaceID uint      `gorm:"not null;uniqueIndex:idx_mcp_request_user_key,priority:1"`
	UserID      uint      `gorm:"not null;default:0;uniqueIndex:idx_mcp_request_user_key,priority:2"`
	Tool        string    `gorm:"not null;size:64;uniqueIndex:idx_mcp_request_user_key,priority:3"`
	RequestID   string    `gorm:"not null;size:128;uniqueIndex:idx_mcp_request_user_key,priority:4"`
	PayloadHash string    `gorm:"not null;size:64"`
	ResultID    uint      `gorm:"not null;default:0"`
}
