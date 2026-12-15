package controllers

import (
	"github.com/gin-gonic/gin"
	"mobile-backend-go/models"
)

// GetPackaging returns active materials and per-unit defaults.
// @Summary List packaging settings
// @Tags Cooking
// @Security BearerAuth
// @Produce json
// @Success 200 {object} models.PackagingCatalog
// @Router /api/packaging [get]
func GetPackaging(c *gin.Context) {
	if !requireNewCooking(c) {
		return
	}
	v, err := cookingService(c).PackagingCatalog()
	if err != nil {
		cookingFailure(c, err)
		return
	}
	c.JSON(200, v)
}

type MaterialRequest struct {
	Name     string  `json:"name" binding:"required"`
	UnitCost *string `json:"unit_cost"`
	Currency string  `json:"currency" binding:"required"`
	Archived bool    `json:"archived"`
}

// AddMaterial creates a material.
// @Summary Create a packaging material
// @Tags Cooking
// @Security BearerAuth
// @Accept json
// @Produce json
// @Param input body MaterialRequest true "Material"
// @Success 200 {object} models.PackagingMaterial
// @Router /api/packaging/materials [post]
func AddMaterial(c *gin.Context) { saveMaterial(c, 0) }

// UpdateMaterial replaces a material or archives it.
// @Summary Update a packaging material
// @Tags Cooking
// @Security BearerAuth
// @Accept json
// @Produce json
// @Param id path int true "Material ID"
// @Param input body MaterialRequest true "Material"
// @Success 200 {object} models.PackagingMaterial
// @Router /api/packaging/materials/{id} [put]
func UpdateMaterial(c *gin.Context) {
	if id, ok := cookingID(c); ok {
		saveMaterial(c, id)
	}
}
func saveMaterial(c *gin.Context, id uint) {
	if !requireNewCooking(c) || !cookingWriteAllowed(c) {
		return
	}
	var r MaterialRequest
	if !cookingBind(c, &r) {
		return
	}
	v, err := cookingService(c).SaveMaterial(models.PackagingMaterial{ID: id, Name: r.Name, UnitCost: r.UnitCost, Currency: r.Currency, Archived: r.Archived})
	if err != nil {
		cookingFailure(c, err)
		return
	}
	c.JSON(200, v)
}

type PackagingDefaultsRequest struct {
	Rows []models.PackagingDefault `json:"rows" binding:"required"`
}

// SetPackagingDefaults replaces per-product settings.
// @Summary Save packaging defaults per sale unit
// @Tags Cooking
// @Security BearerAuth
// @Accept json
// @Produce json
// @Param id path int true "Product ID"
// @Param input body PackagingDefaultsRequest true "Material rows"
// @Success 200 {object} PackagingDefaultsRequest
// @Router /api/packaging/defaults/{id} [put]
func SetPackagingDefaults(c *gin.Context) {
	if !requireNewCooking(c) || !cookingWriteAllowed(c) {
		return
	}
	id, ok := cookingID(c)
	if !ok {
		return
	}
	var r PackagingDefaultsRequest
	if !cookingBind(c, &r) {
		return
	}
	if err := cookingService(c).SavePackagingDefaults(id, r.Rows); err != nil {
		cookingFailure(c, err)
		return
	}
	c.JSON(200, r)
}
