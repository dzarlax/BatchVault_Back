package controllers

import (
	"github.com/gin-gonic/gin"
	"mobile-backend-go/models"
)

// GetCookingProgress returns the last committed snapshot.
// @Summary Read cooking progress
// @Tags Cooking
// @Security BearerAuth
// @Produce json
// @Param id path int true "Run ID"
// @Success 200 {object} models.CookingProgress
// @Failure 400,401,403,404,500 {object} CookingErrorResponse
// @Router /api/cooking-runs/{id}/progress [get]
func GetCookingProgress(c *gin.Context) {
	id, ok := cookingID(c)
	if !ok {
		return
	}
	p, e := cookingService(c).Progress(id)
	if e != nil {
		cookingFailure(c, e)
		return
	}
	c.Header("Cache-Control", "private, no-store")
	if p.Revision == 0 {
		c.JSON(200, gin.H{"revision": 0})
		return
	}
	c.JSON(200, p)
}

// ListCookingProgress returns active journals in the current workspace.
// @Summary Resume active cooking runs
// @Tags Cooking
// @Security BearerAuth
// @Produce json
// @Success 200 {object} CookingProgressList
// @Failure 401,403,500 {object} CookingErrorResponse
// @Router /api/cooking-progress [get]
func ListCookingProgress(c *gin.Context) {
	items, e := cookingService(c).ActiveProgress()
	if e != nil {
		cookingFailure(c, e)
		return
	}
	c.Header("Cache-Control", "private, no-store")
	c.JSON(200, CookingProgressList{items})
}

type CookingProgressList struct {
	Items []models.CookingProgress `json:"items"`
}

// PutCookingProgress stores a draft without consuming stock.
// @Summary Synchronize cooking progress
// @Tags Cooking
// @Security BearerAuth
// @Accept json
// @Produce json
// @Param id path int true "Run ID"
// @Param request body models.ProgressInput true "Versioned snapshot"
// @Success 200 {object} models.CookingProgress
// @Failure 400,401,403,404,409,500 {object} CookingErrorResponse
// @Router /api/cooking-runs/{id}/progress [put]
func PutCookingProgress(c *gin.Context) {
	if !cookingWriteAllowed(c) {
		return
	}
	id, ok := cookingID(c)
	if !ok {
		return
	}
	var input models.ProgressInput
	if !cookingBind(c, &input) {
		return
	}
	c.Header("Cache-Control", "private, no-store")
	result, e := cookingService(c).SaveProgress(id, input)
	cookingResult(c, result, e)
}
