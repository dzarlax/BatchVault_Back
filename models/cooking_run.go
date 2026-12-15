package models

import (
	"encoding/json"
	"time"
)

type CookingRun struct {
	PrepackedUnits  map[string]int      `json:"prepacked_units,omitempty" gorm:"-"`
	HeldBulkG       map[string]string   `json:"held_bulk_g,omitempty" gorm:"-"`
	OutputSources   map[string]string   `json:"output_sources,omitempty" gorm:"serializer:json;type:jsonb"`
	RemainderG      map[string]string   `json:"remainder_g,omitempty" gorm:"serializer:json;type:jsonb"`
	Packaging       *PackagingHistory   `json:"packaging,omitempty" gorm:"-"`
	ID              uint                `json:"id" gorm:"primaryKey"`
	WorkspaceID     uint                `json:"-" gorm:"not null;index"`
	UserID          uint                `json:"-" gorm:"not null"`
	CreatedAt       time.Time           `json:"created_at"`
	UpdatedAt       time.Time           `json:"updated_at"`
	Date            time.Time           `json:"date"`
	Title           string              `json:"title"`
	State           string              `json:"state" gorm:"not null;default:draft"`
	Version         uint                `json:"version" gorm:"not null;default:1"`
	SourceSignature string              `json:"source_signature"`
	Plan            CookingPlan         `json:"plan" gorm:"serializer:json;type:jsonb"`
	Preparation     *CookingPreparation `json:"preparation" gorm:"serializer:json;type:jsonb"`
	ActualOutput    []CookingComponent  `json:"actual_output" gorm:"serializer:json;type:jsonb"`
	PlanInput       CookingPlanInput    `json:"plan_input" gorm:"serializer:json;type:jsonb"`
	Events          []CookingEvent      `json:"events" gorm:"-"`
	Lots            []CookingStockLot   `json:"lots" gorm:"-"`
	StockVersion    uint                `json:"stock_version" gorm:"-"`
	OrderChanges    []CookingIssue      `json:"order_changes,omitempty" gorm:"-"`
}

type CookingRunFlavor struct {
	ID             uint                  `gorm:"primaryKey"`
	WorkspaceID    uint                  `gorm:"not null;index"`
	RunID          uint                  `gorm:"not null;uniqueIndex:cooking_run_recipe"`
	RecipeID       uint                  `gorm:"not null;uniqueIndex:cooking_run_recipe"`
	ActualMeatG    string                `gorm:"type:numeric(14,3);not null;default:0"`
	RecipeSnapshot CookingRecipeSnapshot `gorm:"serializer:json;type:jsonb"`
}
type CookingRunOrder struct {
	ID          uint `gorm:"primaryKey"`
	WorkspaceID uint `gorm:"not null;index"`
	RunID       uint `gorm:"not null;uniqueIndex:cooking_run_order_item"`
	OrderID     uint `gorm:"not null;index"`
	OrderItemID uint `gorm:"not null;uniqueIndex:cooking_run_order_item"`
	Quantity    int  `gorm:"not null"`
}
type CookingEvent struct {
	ID          uint            `json:"id" gorm:"primaryKey"`
	WorkspaceID uint            `json:"-" gorm:"not null;uniqueIndex:cooking_operation"`
	RunID       uint            `json:"run_id" gorm:"not null;index"`
	UserID      uint            `json:"-" gorm:"not null"`
	OperationID string          `json:"operation_id" gorm:"not null;uniqueIndex:cooking_operation"`
	RequestHash string          `json:"-"`
	Kind        string          `json:"kind"`
	CreatedAt   time.Time       `json:"created_at"`
	Payload     json.RawMessage `json:"payload" gorm:"type:jsonb" swaggertype:"object"`
	Result      json.RawMessage `json:"-" gorm:"type:jsonb"`
}
type CookingPlanInput struct {
	IncludeReady       bool                `json:"include_ready,omitempty"`
	RunID              *uint               `json:"run_id,omitempty"`
	OrderIDs           []uint              `json:"order_ids"`
	Extras             []CookingExtraInput `json:"extras"`
	BaseSelections     map[uint]uint       `json:"base_selections,omitempty"`
	StockUses          []CookingStockUse   `json:"stock_uses,omitempty"`
	AcknowledgedRunIDs []uint              `json:"acknowledged_run_ids,omitempty"`
}
type CookingStockUse struct {
	LotID    uint   `json:"lot_id"`
	Quantity string `json:"quantity"`
}
type CookingStockOption struct {
	LotID       uint   `json:"lot_id"`
	MaxQuantity string `json:"max_quantity"`
	Reason      string `json:"reason,omitempty"`
}

type CookingPlanPreview struct {
	StockOptions    []CookingStockOption `json:"stock_options"`
	Plan            CookingPlan          `json:"plan"`
	SourceSignature string               `json:"source_signature"`
	StockVersion    uint                 `json:"stock_version"`
	ActiveRuns      []CookingActiveRun   `json:"active_runs"`
	Stock           CookingStock         `json:"stock"`
}
type CookingActiveRun struct {
	ID    uint   `json:"id"`
	Title string `json:"title"`
}
type CookingCreateInput struct {
	Version uint `json:"version,omitempty"`
	CookingPlanInput
	Title           string `json:"title"`
	Date            string `json:"date"`
	SourceSignature string `json:"source_signature"`
	StockVersion    uint   `json:"stock_version"`
	OperationID     string `json:"operation_id"`
}
type CookingPackingInput struct {
	Cost          *CookingCostInput         `json:"cost,omitempty"`
	Packaging     *PackagingInput           `json:"packaging,omitempty"`
	Version       uint                      `json:"version"`
	StockVersion  uint                      `json:"stock_version"`
	OperationID   string                    `json:"operation_id"`
	Lines         []CookingPackingLineInput `json:"lines"`
	Sources       []CookingStockUse         `json:"sources,omitempty"`
	ActualUsableG []CookingComponent        `json:"actual_usable_g,omitempty"`
}
type CookingResultInput struct {
	ConfirmedCounts  map[string]int       `json:"confirmed_counts,omitempty"`
	OutputSources    map[string]string    `json:"output_sources,omitempty"`
	RemainderG       map[string]string    `json:"remainder_g,omitempty"`
	ProgressRevision *uint                `json:"progress_revision,omitempty"`
	Cost             *CookingCostInput    `json:"cost,omitempty"`
	Version          uint                 `json:"version"`
	StockVersion     uint                 `json:"stock_version"`
	OperationID      string               `json:"operation_id"`
	ActualUsableG    []CookingComponent   `json:"actual_usable_g"`
	Packing          *CookingPackingInput `json:"packing,omitempty"`
}
type CookingArchiveInput struct {
	Version     uint   `json:"version"`
	OperationID string `json:"operation_id"`
}
