package controllers_test

import (
	"errors"
	"testing"
	"time"

	"mobile-backend-go/database"
	"mobile-backend-go/models"
)

func TestWorkspaceIngredientRestartPostgres(t *testing.T) {
	db, _, _ := packageRaceDatabase(t)
	if err := db.AutoMigrate(&models.WorkspaceIngredient{}, &models.CookingSession{}, &models.CookingSessionIngredient{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("CREATE UNIQUE INDEX test_workspace_pair ON workspace_ingredients(workspace_id,ingredient_id) WHERE deleted_at IS NULL").Error; err != nil {
		t.Fatal(err)
	}
	user := models.User{Username: "fixture", Password: "unused"}
	ingredient := models.Ingredient{Name: "Salt", Type: "spice"}
	a := models.Workspace{Name: "A", Slug: "a"}
	b := models.Workspace{Name: "B", Slug: "b"}
	for _, row := range []any{&user, &ingredient, &a, &b} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []uint{a.ID, b.ID} {
		price := models.Price{WorkspaceID: &id, UserID: user.ID, IngredientID: ingredient.ID, Price: 10, Quantity: 1, Unit: "kg", Date: time.Now()}
		if err := db.Create(&price).Error; err != nil {
			t.Fatal(err)
		}
	}
	link := models.WorkspaceIngredient{WorkspaceID: a.ID, IngredientID: ingredient.ID, Alias: "Local"}
	if err := db.Create(&link).Error; err != nil {
		t.Fatal(err)
	}
	stamp := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := db.Model(&link).Updates(map[string]any{"active": false, "updated_at": stamp}).Error; err != nil {
		t.Fatal(err)
	}
	var first models.WorkspaceIngredient
	for run := 0; run < 2; run++ {
		if err := database.BackfillWorkspaceIngredients(db); err != nil {
			t.Fatal(err)
		}
		var saved, added models.WorkspaceIngredient
		if err := db.First(&saved, link.ID).Error; err != nil {
			t.Fatal(err)
		}
		if saved.Active || !saved.UpdatedAt.Equal(stamp) || saved.Alias != link.Alias {
			t.Fatal("restart changed an inactive membership")
		}
		if err := database.RequireWorkspaceIngredient(db, a.ID, ingredient.ID); !errors.Is(err, database.ErrWorkspaceIngredientNotActive) {
			t.Fatalf("strict check: %v", err)
		}
		if err := db.Where("workspace_id = ? AND ingredient_id = ?", b.ID, ingredient.ID).First(&added).Error; err != nil {
			t.Fatal(err)
		}
		if !added.Active || run > 0 && (added.ID != first.ID || !added.UpdatedAt.Equal(first.UpdatedAt)) {
			t.Fatal("missing or rewritten active membership")
		}
		first = added
	}
	if _, err := database.EnsureWorkspaceIngredient(db, a.ID, ingredient.ID); err != nil {
		t.Fatal(err)
	}
	if err := database.RequireWorkspaceIngredient(db, a.ID, ingredient.ID); err != nil {
		t.Fatal(err)
	}
}
