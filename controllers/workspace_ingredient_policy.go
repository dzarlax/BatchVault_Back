package controllers

import (
	"os"
	"strings"

	"mobile-backend-go/database"

	"gorm.io/gorm"
)

func strictWorkspaceIngredientsEnabled() bool {
	return strings.EqualFold(os.Getenv("STRICT_WORKSPACE_INGREDIENTS"), "true")
}

func prepareWorkspaceIngredientForWrite(db *gorm.DB, workspaceID uint, ingredientID uint) error {
	if strictWorkspaceIngredientsEnabled() {
		return database.RequireWorkspaceIngredient(db, workspaceID, ingredientID)
	}

	_, err := database.EnsureWorkspaceIngredient(db, workspaceID, ingredientID)
	return err
}
