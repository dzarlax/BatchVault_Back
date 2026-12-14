package controllers

import (
	"errors"
	"log"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"mobile-backend-go/database"
	"mobile-backend-go/models"
	"mobile-backend-go/services"
)

var recipeQuantityPattern = regexp.MustCompile(`^[0-9]+([.,][0-9]+)?$`)

func normalizeRecipeQuantity(raw string) (string, bool) {
	text := strings.TrimSpace(raw)
	if !recipeQuantityPattern.MatchString(text) {
		return "", false
	}
	n, err := services.ParseCostDecimal(text)
	if err != nil || n.Sign() <= 0 {
		return "", false
	}
	// Check the range used by clients without rounding the stored decimal.
	value, _ := n.Float64()
	if value == 0 || math.IsInf(value, 0) {
		return "", false
	}
	return strings.Replace(text, ",", ".", 1), true
}

var errDuplicateRecipeIngredient = errors.New("ingredient already in recipe")
var errInvalidRecipeIngredient = errors.New("invalid ingredient")

func writeRecipeLineError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": "Recipe not found"})
	case errors.Is(err, errInvalidRecipeIngredient):
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid ingredient ID"})
	case errors.Is(err, database.ErrWorkspaceIngredientNotActive):
		c.JSON(http.StatusBadRequest, gin.H{"error": "Ingredient is not in workspace"})
	case errors.Is(err, errDuplicateRecipeIngredient):
		c.JSON(http.StatusConflict, gin.H{"code": "duplicate_recipe_ingredient", "error": "This ingredient already appears in the recipe. Refresh the recipe and review its composition."})
	default:
		log.Printf("Recipe ingredient mutation failed: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to update recipe ingredients"})
	}
}

// AddIngredientToRecipe adds ingredient to recipe
// @Summary Add an ingredient to a recipe
// @Description Add an ingredient to a recipe by recipe ID
// @Tags Recipe Ingredients
// @Security BearerAuth
// @Accept  json
// @Produce  json
// @Param recipe_id path int true "Recipe ID"
// @Param ingredient body models.RecipeIngredientCreateDTO true "Recipe Ingredient data"
// @Success 201 {object} models.RecipeIngredient
// @Failure 400 {object} map[string]string "Bad request"
// @Failure 401 {object} map[string]string "Unauthorized"
// @Failure 404 {object} map[string]string "Recipe not found"
// @Failure 409 {object} map[string]string "Duplicate recipe ingredient"
// @Router /api/recipes/{recipe_id}/ingredients [post]
func AddIngredientToRecipe(c *gin.Context) {
	workspaceID := c.MustGet("workspaceID").(uint)
	recipeID, err := strconv.Atoi(c.Param("id"))
	if err != nil || recipeID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid recipe ID"})
		return
	}

	// Use DTO to avoid nested struct validation
	var requestData models.RecipeIngredientCreateDTO
	if err := c.ShouldBindJSON(&requestData); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	quantity, ok := normalizeRecipeQuantity(requestData.Quantity)
	if !ok {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Quantity must be a positive decimal string"})
		return
	}
	newRecipeIngredient := models.RecipeIngredient{RecipeID: uint(recipeID), IngredientID: requestData.IngredientID, Quantity: quantity, Unit: requestData.Unit}
	err = database.RecipeCookingMutation(database.DB, workspaceID, uint(recipeID), func(tx *gorm.DB) error {
		// Check after locking the recipe so a concurrent writer cannot add the same pair.
		var count int64
		if err := tx.Model(&models.RecipeIngredient{}).Where("recipe_id = ? AND ingredient_id = ?", recipeID, requestData.IngredientID).Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return errDuplicateRecipeIngredient
		}
		var ingredient models.Ingredient
		if err := tx.First(&ingredient, requestData.IngredientID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errInvalidRecipeIngredient
			}
			return err
		}
		if err := prepareWorkspaceIngredientForWrite(tx, workspaceID, requestData.IngredientID); err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errInvalidRecipeIngredient
			}
			return err
		}
		if err := tx.Create(&newRecipeIngredient).Error; err != nil {
			return err
		}
		newRecipeIngredient.Ingredient = ingredient
		return nil
	})
	if err != nil {
		writeRecipeLineError(c, err)
		return
	}
	c.JSON(http.StatusCreated, newRecipeIngredient)
}

// DeleteIngredientFromRecipe deletes ingredient from recipe
// @Summary Delete an ingredient from a recipe
// @Description Delete an ingredient from a recipe by recipe ID and ingredient ID
// @Tags Recipe Ingredients
// @Security BearerAuth
// @Param recipe_id path int true "Recipe ID"
// @Param ingredient_id path int true "Ingredient ID"
// @Success 200 {object} map[string]string "Ingredient deleted from recipe successfully"
// @Failure 400 {object} map[string]string "Bad request"
// @Failure 401 {object} map[string]string "Unauthorized"
// @Failure 404 {object} map[string]string "Recipe or Ingredient not found"
// @Failure 409 {object} map[string]string "Duplicate recipe ingredient"
// @Router /api/recipes/{recipe_id}/ingredients/{ingredient_id} [delete]
func DeleteIngredientFromRecipe(c *gin.Context) {
	workspaceID := c.MustGet("workspaceID").(uint)
	recipeID, err := strconv.Atoi(c.Param("id"))
	if err != nil || recipeID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid recipe ID"})
		return
	}
	ingredientID, err := strconv.Atoi(c.Param("ingredient_id"))
	if err != nil || ingredientID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid ingredient ID"})
		return
	}

	err = database.RecipeCookingMutation(database.DB, workspaceID, uint(recipeID), func(tx *gorm.DB) error {
		// Roll back the entire soft delete if legacy data makes the pair ambiguous.
		result := tx.Where("recipe_id = ? AND ingredient_id = ?", recipeID, ingredientID).Delete(&models.RecipeIngredient{})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected > 1 {
			return errDuplicateRecipeIngredient
		}
		return nil
	})
	if err != nil {
		writeRecipeLineError(c, err)
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "Ingredient deleted from recipe successfully"})
}
