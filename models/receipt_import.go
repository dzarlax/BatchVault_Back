package models

import "time"

// ReceiptImport is an immutable confirmation. Only the selected share is retained.
type ReceiptImport struct {
	ID            uint `gorm:"primaryKey"`
	CreatedAt     time.Time
	WorkspaceID   uint   `gorm:"not null;uniqueIndex:receipt_invoice;uniqueIndex:receipt_request"`
	UserID        uint   `gorm:"not null;uniqueIndex:receipt_request"`
	InvoiceDigest string `gorm:"not null;uniqueIndex:receipt_invoice"`
	KeyDigest     string `gorm:"not null;uniqueIndex:receipt_request"`
	QuoteDigest   string `gorm:"not null"`
	Merchant      string
	FiscalTime    time.Time
	TotalMinor    int64
	PricesJSON    string
	Workspace     Workspace `gorm:"constraint:OnDelete:RESTRICT"`
	User          User      `gorm:"constraint:OnDelete:RESTRICT"`
}

type ReceiptImportLine struct {
	ID              uint          `gorm:"primaryKey"`
	ReceiptImportID uint          `gorm:"not null;index"`
	ReceiptImport   ReceiptImport `gorm:"constraint:OnDelete:RESTRICT"`
	PriceID         uint          `gorm:"not null;index"`
	Price           Price         `gorm:"constraint:OnDelete:RESTRICT"`
	ProductKey      string
	ProductName     string
	GroupID         string
	SourceIndex     int
	Selected        string
	SourceUnit      string
	PackSize        string
	PackUnit        string
	Quantity        string
	Unit            string
	TotalMinor      int64
}

type ReceiptMapping struct {
	ID           uint   `gorm:"primaryKey"`
	WorkspaceID  uint   `gorm:"not null;uniqueIndex:receipt_product"`
	ProductKey   string `gorm:"not null;uniqueIndex:receipt_product"`
	IngredientID uint   `gorm:"not null"`
	PackSize     string
	PackUnit     string
	Revision     uint
	Workspace    Workspace  `gorm:"constraint:OnDelete:RESTRICT"`
	Ingredient   Ingredient `gorm:"constraint:OnDelete:RESTRICT"`
}
