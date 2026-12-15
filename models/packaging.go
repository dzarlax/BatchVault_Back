package models

// Costs are decimal strings. A nil cost means no price has been recorded.
type PackagingMaterial struct {
	ID          uint    `json:"id" gorm:"primaryKey"`
	WorkspaceID uint    `json:"-" gorm:"not null;index"`
	Name        string  `json:"name" gorm:"not null"`
	UnitCost    *string `json:"unit_cost" gorm:"type:numeric(16,4);check:packaging_cost_valid,unit_cost IS NULL OR unit_cost >= 0"`
	Currency    string  `json:"currency" gorm:"not null"`
	Archived    bool    `json:"archived" gorm:"not null"`
}
type PackagingDefault struct {
	WorkspaceID uint `json:"-" gorm:"primaryKey;autoIncrement:false"`
	ProductID   uint `json:"product_id" gorm:"primaryKey;autoIncrement:false"`
	MaterialID  uint `json:"material_id" gorm:"primaryKey;autoIncrement:false"`
	Half        bool `json:"half" gorm:"primaryKey"`
	Count       int  `json:"count" gorm:"not null;check:count > 0"`
}
type PackagingCatalog struct {
	Currency  string              `json:"currency"`
	Materials []PackagingMaterial `json:"materials"`
	Defaults  []PackagingDefault  `json:"defaults"`
}
type PackagingRow struct {
	ProductID  uint `json:"product_id"`
	MaterialID uint `json:"material_id"`
	Half       bool `json:"half"`
	Filled     int  `json:"filled"`
	Spoiled    int  `json:"spoiled"`
}
type PackagingInput struct {
	Rows       []PackagingRow `json:"rows"`
	Unrecorded []uint         `json:"unrecorded"`
	Quote      string         `json:"quote,omitempty"`
}
type PackagingDetail struct {
	PackagingRow
	Name        string  `json:"name"`
	UnitCost    *string `json:"unit_cost"`
	Cost        *string `json:"cost"`
	Equivalents string  `json:"equivalents"`
}
type PackagingSummary struct {
	Rows        []PackagingDetail `json:"rows"`
	Unrecorded  []uint            `json:"unrecorded"`
	Filled      int               `json:"filled"`
	Spoiled     int               `json:"spoiled"`
	Currency    string            `json:"currency"`
	Total       *string           `json:"total"`
	Complete    bool              `json:"complete"`
	Quote       string            `json:"quote,omitempty"`
	OperationID string            `json:"operation_id,omitempty"`
}
type PackagingHistory struct {
	Sessions []PackagingSummary `json:"sessions"`
	Totals   map[string]string  `json:"totals"`
	Complete bool               `json:"complete"`
	Filled   int                `json:"filled"`
	Spoiled  int                `json:"spoiled"`
}

// Store raw material details and the rounded operation total for historical reads.
type PackagingUsage struct {
	WorkspaceID    uint   `gorm:"primaryKey;autoIncrement:false"`
	OperationID    string `gorm:"primaryKey"`
	ProductID      uint   `gorm:"primaryKey;autoIncrement:false"`
	RunID          uint   `gorm:"not null;index"`
	Currency       string `gorm:"not null"`
	OperationTotal *string
	Rows           []PackagingDetail `gorm:"serializer:json;type:jsonb"`
}
