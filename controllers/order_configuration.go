package controllers

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math/big"
	"sort"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"mobile-backend-go/database"
	"mobile-backend-go/models"
	"mobile-backend-go/services"
)

type lineQuote struct {
	ReferencePrice float64                    `json:"reference_price"`
	CostPrice      float64                    `json:"cost_price"`
	Configuration  *models.OrderConfiguration `json:"configuration"`
	QuoteToken     string                     `json:"quote_token"`
}

func defaultPortions(p models.Product) ([]models.OrderPortion, error) {
	if p.Package.NetWeightG == nil {
		return nil, badCostInput("Set a package weight before configuring portions")
	}
	if p.ProductType != "assortment" && p.CostRecipeID != nil {
		return []models.OrderPortion{{RecipeID: *p.CostRecipeID, Grams: string(*p.Package.NetWeightG), Count: 1}}, nil
	}
	var rows []models.OrderPortion
	if p.ProductType == "assortment" && p.CostEstimate != nil {
		for _, d := range p.CostEstimate.CompositionDetails {
			if d.RecipeID == nil {
				return nil, badCostInput("Every component must have a recipe")
			}
			rows = append(rows, models.OrderPortion{RecipeID: *d.RecipeID, Grams: string(d.QuantityG), Count: 1})
		}
	}
	if len(rows) < 2 {
		return nil, badCostInput("This product has no configurable recipe")
	}
	return rows, nil
}

func configureProduct(tx *gorm.DB, ws uint, p models.Product, config *models.OrderConfiguration) (models.Product, lineQuote, error) {
	var q lineQuote
	if p.CompositionBasis != nil && *p.CompositionBasis == "products" {
		var count int64
		ids := make([]uint, 0, len(p.AssortmentComponents))
		for _, d := range p.AssortmentComponents {
			ids = append(ids, d.ComponentProductID)
		}
		if e := tx.Model(&models.Product{}).Where("workspace_id = ? AND id IN ? AND product_type = ?", ws, ids, "standard").Count(&count).Error; e != nil {
			return p, lineQuote{}, e
		}
		if int(count) != len(ids) {
			return p, lineQuote{}, badCostInput("Nested or unavailable products cannot be used in sets")
		}
	}
	defaults, err := defaultPortions(p)
	if err != nil {
		return p, q, err
	}
	if config == nil {
		config = &models.OrderConfiguration{Version: 1, Portions: defaults}
	}
	if config.Version != 1 || len(config.Portions) == 0 || len(config.Portions) > 100 || utf8.RuneCountInString(config.Note) > 500 {
		return p, q, badCostInput("Use configuration version 1, 1 to 100 portion rows and a note up to 500 characters")
	}
	slots := map[string]int{}
	for _, d := range defaults {
		g, e := services.ParseCostDecimal(d.Grams)
		if e != nil {
			return p, q, badCostInput("Invalid default portion")
		}
		slots[g.RatString()]++
	}
	total := new(big.Rat)
	weights := map[uint]*big.Rat{}
	var ids []uint
	for _, r := range config.Portions {
		g, e := services.ParseCostDecimal(r.Grams)
		if e != nil || g.Sign() <= 0 || !new(big.Rat).Mul(g, big.NewRat(1000, 1)).IsInt() || r.Count < 1 || r.Count > 10000 || r.RecipeID == 0 {
			return p, q, badCostInput("Invalid portion size, recipe or count")
		}
		if p.ProductType == "assortment" {
			slots[g.RatString()] -= r.Count
			if slots[g.RatString()] < 0 {
				return p, q, badCostInput("Keep the original set portion sizes")
			}
		} else if r.RecipeID != defaults[0].RecipeID {
			return p, q, badCostInput("Only sets allow flavour replacement")
		}
		g.Mul(g, big.NewRat(int64(r.Count), 1))
		total.Add(total, g)
		if weights[r.RecipeID] == nil {
			weights[r.RecipeID] = new(big.Rat)
			ids = append(ids, r.RecipeID)
		}
		weights[r.RecipeID].Add(weights[r.RecipeID], g)
	}
	net, e := services.ParseCostDecimal(string(*p.Package.NetWeightG))
	if e != nil || total.Cmp(net) != 0 {
		return p, q, badCostInput("Portions must equal the package weight")
	}
	var recipes []models.Recipe
	if err := tx.Select("id", "name").Where("workspace_id = ? AND id IN ?", ws, ids).Find(&recipes).Error; err != nil {
		return p, q, err
	}
	for _, r := range recipes {
		for i := range config.Portions {
			if config.Portions[i].RecipeID == r.ID {
				config.Portions[i].RecipeName = r.Name
			}
		}
	}
	if len(recipes) != len(ids) {
		return p, q, badCostInput("Recipe is unavailable")
	}
	if p.ProductType == "assortment" {
		// Cost the selected recipes with the original package, without changing the catalogue.
		copy := p
		copy.ID = 0
		basis := "legacy_recipes"
		copy.CompositionBasis = &basis
		copy.CostComponents = nil
		sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
		for _, id := range ids {
			copy.CostComponents = append(copy.CostComponents, models.ProductCostComponent{RecipeID: id, QuantityG: models.Decimal(weights[id].FloatString(3))})
		}
		if len(ids) == 1 && p.CostMode == models.CostModeAssortment {
			copy.ProductType = "standard"
			copy.CostMode = models.CostModeRecipe
			copy.CostRecipeID = &ids[0]
			copy.CostComponents = nil
		}
		rows := []models.Product{copy}
		if e := services.NewCosting(tx, ws).AttachProducts(rows); e != nil {
			return p, q, e
		}
		p.CostEstimate = rows[0].CostEstimate
	}
	amount, _, e := resolveNewOrderCost(p, nil, false)
	if e != nil {
		return p, q, e
	}
	q = lineQuote{ReferencePrice: p.Price, CostPrice: amount, Configuration: config}
	payload, e := json.Marshal([]any{ws, p.ID, p.ConfigurationVersion, p.PackageID, p.Package.NetWeightG, p.CostMode, q})
	if e != nil {
		return p, q, e
	}
	q.QuoteToken = fmt.Sprintf("%x", sha256.Sum256(payload))
	return p, q, nil
}

type linePreviewRequest struct {
	ProductID     uint                       `json:"product_id" binding:"required"`
	Configuration *models.OrderConfiguration `json:"configuration"`
}

// PreviewOrderLine validates portions and prices a sale unit.
// @Summary Preview a configured order line
// @Tags Orders
// @Security BearerAuth
// @Accept json
// @Produce json
// @Param input body linePreviewRequest true "Product ID and optional configuration"
// @Success 200 {object} lineQuote
// @Failure 400 {object} map[string]string
// @Failure 409 {object} map[string]string
// @Router /api/orders/line-preview [post]
func PreviewOrderLine(c *gin.Context) {
	var input linePreviewRequest
	if c.ShouldBindJSON(&input) != nil {
		c.JSON(400, gin.H{"error": "Invalid line preview"})
		return
	}
	ws := c.MustGet("workspaceID").(uint)
	var q lineQuote
	err := database.CostingTransaction(database.DB, true, func(tx *gorm.DB) error {
		ps, e := loadOrderProducts(tx, ws, []uint{input.ProductID}, map[uint]bool{input.ProductID: true})
		if e != nil {
			return e
		}
		_, q, e = configureProduct(tx, ws, ps[input.ProductID], input.Configuration)
		return e
	})
	if err != nil {
		writeCostingError(c, err, "Failed to preview order line")
		return
	}
	c.JSON(200, q)
}

func quotedProduct(tx *gorm.DB, ws uint, p models.Product, row orderItemInput) (models.Product, error) {
	if row.Configuration == nil && !row.ResetConfiguration {
		return p, nil
	}
	if row.ResetConfiguration && (row.Configuration != nil || row.ID == 0) {
		return p, badCostInput("Reset requires an existing line without a replacement configuration")
	}
	configured, q, e := configureProduct(tx, ws, p, row.Configuration)
	if e != nil {
		return p, e
	}
	if row.QuoteToken != q.QuoteToken {
		return p, costConflict("configuration_changed", "Review the latest portion and cost preview")
	}
	return configured, nil
}

// The order transaction holds the workspace ledger lock throughout this check.
func allowConfigurationChange(tx *gorm.DB, ws, item uint) error {
	if !tx.Migrator().HasTable(&models.CookingStockAllocation{}) {
		return nil
	}
	var n int64
	if e := tx.Model(&models.CookingStockAllocation{}).Where("workspace_id = ? AND order_item_id = ? AND state IN ?", ws, item, []string{"held", "consumed"}).Count(&n).Error; e != nil {
		return e
	}
	if n == 0 {
		if e := tx.Table("cooking_run_orders AS link").Joins("JOIN cooking_runs AS r ON r.id = link.run_id AND r.workspace_id = link.workspace_id").Where("link.workspace_id = ? AND link.order_item_id = ? AND r.state <> ?", ws, item, "archived").Count(&n).Error; e != nil {
			return e
		}
	}
	if n != 0 {
		return costConflict("configuration_locked", "Release the reservation or archive the active plan before changing portions")
	}
	return nil
}
