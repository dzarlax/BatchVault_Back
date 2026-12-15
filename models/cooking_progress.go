package models

import (
	"encoding/json"
	"time"
)

type ProgressTimer struct {
	Start   time.Time `json:"start"`
	Minutes int       `json:"minutes"`
}

type ProgressLoad struct {
	ID     string        `json:"id"`
	Recipe uint          `json:"recipe"`
	Grams  string        `json:"grams"`
	Dryer  string        `json:"dryer"`
	Timer  ProgressTimer `json:"timer"`
	Output *string       `json:"output,omitempty"`
	Ended  *time.Time    `json:"ended,omitempty"`
}

type ProgressJournal struct {
	Version   uint                   `json:"version"`
	Signature string                 `json:"signature"`
	Marinade  map[uint]ProgressTimer `json:"marinade"`
	Loads     []ProgressLoad         `json:"loads"`
	Counts    map[string]int         `json:"counts"`
	FirstPack *time.Time             `json:"firstPack,omitempty"`
	Released  bool                   `json:"released"`
}

type CookingProgress struct {
	WorkspaceID uint            `gorm:"primaryKey;autoIncrement:false" json:"-"`
	RunID       uint            `gorm:"primaryKey;autoIncrement:false" json:"run_id"`
	Revision    uint            `json:"revision"`
	UpdatedAt   time.Time       `json:"updated_at"`
	Closed      bool            `json:"closed"`
	Journal     ProgressJournal `gorm:"serializer:json;type:jsonb" json:"journal"`
}

type ProgressReceipt struct {
	WorkspaceID uint   `gorm:"primaryKey;autoIncrement:false"`
	OperationID string `gorm:"primaryKey"`
	UserID      uint
	RunID       uint
	RequestHash string
	Result      json.RawMessage `gorm:"type:jsonb"`
	CreatedAt   time.Time
}

type ProgressInput struct {
	OperationID      string          `json:"operation_id" binding:"required"`
	ExpectedRevision *uint           `json:"expected_revision" binding:"required"`
	Journal          ProgressJournal `json:"journal" binding:"required"`
}
