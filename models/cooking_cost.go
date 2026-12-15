package models

type CostRates struct {
	HourlyRate *string `json:"hourly_rate,omitempty"`
	Energy     *string `json:"energy,omitempty"`
	KWh        *string `json:"kwh,omitempty"`
	Tariff     *string `json:"tariff,omitempty"`
}

type EnergyDevice struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
	Watts string `json:"watts"`
	Hours string `json:"hours"`
}

type CookingCostSettings struct {
	Devices     []EnergyDevice `json:"devices,omitempty" gorm:"serializer:json;type:jsonb"`
	WorkspaceID uint           `json:"-" gorm:"primaryKey;autoIncrement:false"`
	Currency    string         `json:"currency"`
	CostRates   `gorm:"embedded"`
}

type IngredientOverride struct {
	Key      string  `json:"key"`
	Amount   *string `json:"amount,omitempty"`
	Quantity *string `json:"quantity,omitempty"`
}

type CookingCostInput struct {
	CostRates
	Quote             string               `json:"quote,omitempty"`
	ProductionMinutes *string              `json:"production_minutes,omitempty"`
	PackingMinutes    *string              `json:"packing_minutes,omitempty"`
	ProductMinutes    map[uint]string      `json:"product_minutes,omitempty"`
	Confirmed         bool                 `json:"confirmed,omitempty"`
	Overrides         []IngredientOverride `json:"overrides,omitempty"`
}

type CostIngredient struct {
	Key          string  `json:"key"`
	RecipeID     uint    `json:"recipe_id"`
	IngredientID uint    `json:"ingredient_id"`
	Name         string  `json:"name"`
	Unit         string  `json:"unit"`
	Quantity     string  `json:"quantity"`
	Amount       *string `json:"amount"`
	PriceID      uint    `json:"price_id,omitempty"`
	Date         string  `json:"date,omitempty"`
	Rate         string  `json:"rate,omitempty"`
}

type FlavorExpense struct {
	RecipeID uint    `json:"recipe_id"`
	Cost     *string `json:"cost"`
	Per100G  *string `json:"per_100g"`
}

type ProductExpense struct {
	ProductID    uint    `json:"product_id"`
	Packaging    *string `json:"packaging"`
	PackingLabor *string `json:"packing_labor"`
}

type CookingCostPreview struct {
	Devices         []EnergyDevice   `json:"devices,omitempty"`
	Currency        string           `json:"currency"`
	Quote           string           `json:"quote"`
	Coverage        string           `json:"coverage"`
	Ingredients     []CostIngredient `json:"ingredients"`
	Energy          *string          `json:"energy"`
	ProductionLabor *string          `json:"production_labor"`
	PackingLabor    *string          `json:"packing_labor"`
	Flavors         []FlavorExpense  `json:"flavors"`
	Products        []ProductExpense `json:"products"`
	Issues          []string         `json:"issues"`
}

type CostPreviewRequest struct {
	OutputSources map[string]string `json:"output_sources,omitempty"`
	CookingPackingInput
	Packing *CookingPackingInput `json:"packing,omitempty"`
}

type ProductionProfit struct {
	OrderID         uint     `json:"order_id"`
	Currency        string   `json:"currency"`
	Coverage        string   `json:"coverage"`
	Earned          bool     `json:"earned"`
	Revenue         string   `json:"revenue"`
	Estimate        string   `json:"estimate"`
	EstimatedProfit string   `json:"estimated_profit"`
	Discount        *string  `json:"discount"`
	KnownCost       string   `json:"known_cost"`
	Cost            *string  `json:"cost"`
	Profit          *string  `json:"profit"`
	BeforeLabor     *string  `json:"before_labor"`
	MarginPercent   *string  `json:"margin_percent"`
	Variance        *string  `json:"variance"`
	Ingredients     string   `json:"ingredients"`
	Energy          string   `json:"energy"`
	ProductionLabor string   `json:"production_labor"`
	Packaging       string   `json:"packaging"`
	PackingLabor    string   `json:"packing_labor"`
	Issues          []string `json:"issues"`
	UncoveredUnits  int      `json:"uncovered_units"`
}

type ProfitBucket struct {
	OrderIDs    []uint  `json:"order_ids"`
	Count       int     `json:"count"`
	Revenue     string  `json:"revenue"`
	Cost        *string `json:"cost"`
	Profit      *string `json:"profit"`
	BeforeLabor *string `json:"before_labor"`
}

type ProfitReport struct {
	Currency        string       `json:"currency"`
	Measured        ProfitBucket `json:"measured"`
	RateBased       ProfitBucket `json:"rate_based"`
	Incomplete      ProfitBucket `json:"incomplete"`
	Combined        ProfitBucket `json:"combined"`
	Losses          string       `json:"losses"`
	UnknownLosses   int          `json:"unknown_losses"`
	UnmatchedIssues int          `json:"unmatched_issues"`
}

// CostSlice stores amounts in workspace currency. Components are food,
// energy, production labour, materials and packing labour, respectively.
type CostSlice struct {
	Amounts   [5]string
	Issues    []string
	RateBased bool
}

type CookingCostEntry struct {
	OperationID  string `gorm:"index"`
	ID           uint   `gorm:"primaryKey"`
	WorkspaceID  uint   `gorm:"uniqueIndex:cost_event;index:cost_lot"`
	EventKey     string `gorm:"uniqueIndex:cost_event"`
	Version      int
	Currency     string
	Kind         string `gorm:"index"`
	RunID        uint
	LotID        uint `gorm:"index:cost_lot"`
	OrderID      uint `gorm:"index"`
	AllocationID uint
	Quantity     string
	Cost         CostSlice           `gorm:"serializer:json;type:jsonb"`
	Sources      map[uint]CostSlice  `gorm:"serializer:json;type:jsonb"`
	SourceGrams  map[uint]string     `gorm:"serializer:json;type:jsonb"`
	Preview      *CookingCostPreview `gorm:"serializer:json;type:jsonb"`
	Input        *CookingCostInput   `gorm:"serializer:json;type:jsonb"`
}
