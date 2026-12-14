package models

import (
	"time"

	"gorm.io/gorm"
)

// Order represents order model
type Order struct {
	ID          uint           `json:"id" gorm:"primaryKey"`
	CreatedAt   time.Time      `json:"created_at"`
	UpdatedAt   time.Time      `json:"updated_at"`
	DeletedAt   gorm.DeletedAt `json:"deleted_at,omitempty" gorm:"index" swaggerignore:"true"`
	ClientID    uint           `json:"client_id"`
	Date        time.Time      `json:"date"`
	Status      string         `json:"status" gorm:"not null"`
	Comment     string         `json:"comment" gorm:"type:text"`
	UserID      uint           `json:"user_id"`
	WorkspaceID *uint          `json:"workspace_id,omitempty"`
	Client      Client         `json:"client" gorm:"foreignKey:ClientID"`
	User        User           `json:"user" gorm:"foreignKey:UserID"`
	Workspace   Workspace      `json:"workspace" gorm:"foreignKey:WorkspaceID"`
	Items       []OrderItem    `json:"items" gorm:"foreignKey:OrderID"`

	// Computed by order list and detail queries only.
	ClientArchived bool `json:"client_archived" gorm:"->;-:migration"`
}
