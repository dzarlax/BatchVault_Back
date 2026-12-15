package controllers

import (
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"mobile-backend-go/models"
	"mobile-backend-go/services"
)

func referenceCurrency(tx *gorm.DB, ws uint) (string, error) {
	var w models.Workspace
	if err := tx.Select("currency").First(&w, ws).Error; err != nil {
		return "", err
	}
	return w.Currency, nil
}

func freezeReference(currency string, snap *models.CostSnapshot, p models.Product) {
	if snap == nil {
		return
	}
	snap.ReferencePrice = &p.Price
	snap.ReferenceCurrency = currency
}

func profitEnabled(c *gin.Context) bool {
	if services.ProductionProfitEnabled() {
		return true
	}
	c.JSON(503, gin.H{"code": "cost_disabled", "error": "Production profit is disabled"})
	return false
}

func costResponse(c *gin.Context, v any, e error) {
	if e != nil {
		cookingFailure(c, e)
		return
	}
	c.JSON(200, v)
}

// GetCostSettings returns workspace rates.
// @Summary Get production rates
// @Tags Cooking
// @Security BearerAuth
// @Success 200 {object} models.CookingCostSettings
// @Router /api/cooking/cost-settings [get]
func GetCostSettings(c *gin.Context) {
	if !profitEnabled(c) {
		return
	}
	v, e := cookingService(c).CostSettings(nil)
	costResponse(c, v, e)
}

// UpdateCostSettings saves workspace rates.
// @Summary Replace production rates
// @Tags Cooking
// @Security BearerAuth
// @Param input body models.CookingCostSettings true "Rates"
// @Success 200 {object} models.CookingCostSettings
// @Router /api/cooking/cost-settings [put]
func UpdateCostSettings(c *gin.Context) {
	var in models.CookingCostSettings
	if !profitEnabled(c) || !cookingWriteAllowed(c) || !cookingBind(c, &in) {
		return
	}
	v, e := cookingService(c).CostSettings(&in)
	costResponse(c, v, e)
}

// PreviewProductionCosts returns a read-only quote.
// @Summary Preview production expenses
// @Tags Cooking
// @Security BearerAuth
// @Param id path int true "Run ID"
// @Param input body models.CostPreviewRequest true "Production inputs"
// @Success 200 {object} models.CookingCostPreview
// @Router /api/cooking-runs/{id}/cost-preview [post]
func PreviewProductionCosts(c *gin.Context) {
	var in models.CostPreviewRequest
	if !profitEnabled(c) {
		return
	}
	id, ok := cookingID(c)
	if !ok || !cookingBind(c, &in) {
		return
	}
	v, e := cookingService(c).CostPreview(id, in)
	costResponse(c, v, e)
}

// GetProductionProfit returns a traced order result.
// @Summary Get order production profit
// @Tags Cooking
// @Security BearerAuth
// @Param id path int true "Order ID"
// @Success 200 {object} models.ProductionProfit
// @Router /api/orders/{id}/profit [get]
func GetProductionProfit(c *gin.Context) {
	if !profitEnabled(c) {
		return
	}
	id, ok := cookingID(c)
	if !ok {
		return
	}
	v, e := cookingService(c).OrderProfit(id)
	costResponse(c, v, e)
}

// ProductionReport separates completed orders by evidence.
// @Summary Get production profit by coverage
// @Tags Cooking
// @Security BearerAuth
// @Success 200 {object} models.ProfitReport
// @Router /api/dashboard/production-profit [get]
func ProductionReport(c *gin.Context) {
	if !profitEnabled(c) {
		return
	}
	v, e := cookingService(c).ProfitReport()
	costResponse(c, v, e)
}
