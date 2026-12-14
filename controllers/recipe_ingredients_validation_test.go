package controllers

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"mobile-backend-go/database"
	"mobile-backend-go/models"
)

func addRecipeLine(f workspaceIngredientFixture, quantity any, unit string) *httptest.ResponseRecorder {
	return runWorkspaceJSONRequest(f.User.ID, f.PersonalWorkspace.ID, AddIngredientToRecipe, "POST", "/recipes/:id/ingredients",
		fmt.Sprintf("/recipes/%d/ingredients", f.Recipe.ID), map[string]any{"ingredient_id": f.GlobalIngredient.ID, "quantity": quantity, "unit": unit})
}

func deleteRecipeLine(f workspaceIngredientFixture) *httptest.ResponseRecorder {
	return runWorkspaceRequest(f.User.ID, f.PersonalWorkspace.ID, DeleteIngredientFromRecipe, "DELETE", "/recipes/:id/ingredients/:ingredient_id",
		fmt.Sprintf("/recipes/%d/ingredients/%d", f.Recipe.ID, f.GlobalIngredient.ID))
}

func TestRecipeQuantityBeforeWorkspaceLink(t *testing.T) {
	t.Setenv("STRICT_WORKSPACE_INGREDIENTS", "false")
	f := setupWorkspaceIngredientTest(t)
	for _, v := range []any{nil, 1, "", " ", "0", "0.00", "-3", "+1", "1e2", "1,2.3", "1..2", "NaN", "1 kg", strings.Repeat("9", 310), "0." + strings.Repeat("0", 350) + "1"} {
		if r := addRecipeLine(f, v, "g"); r.Code != 400 {
			t.Errorf("invalid quantity %v returned %d", v, r.Code)
		}
	}
	assertWorkspaceIngredientCount(t, f.PersonalWorkspace.ID, f.GlobalIngredient.ID, 0)
	assertRecipeIngredientCount(t, f.Recipe.ID, f.GlobalIngredient.ID, 0)
}

func TestRecipeActiveIngredientPair(t *testing.T) {
	t.Setenv("STRICT_WORKSPACE_INGREDIENTS", "false")
	f := setupWorkspaceIngredientTest(t)
	r := addRecipeLine(f, " 1,50000000000000001 ", "g")
	var line models.RecipeIngredient
	if r.Code != 201 || json.Unmarshal(r.Body.Bytes(), &line) != nil || line.Quantity != "1.50000000000000001" {
		t.Fatalf("normalized row: %d %s", r.Code, r.Body)
	}
	for _, unit := range []string{"g", "kg"} {
		r = addRecipeLine(f, "2", unit)
		var conflict struct {
			Code string `json:"code"`
		}
		if r.Code != 409 || json.Unmarshal(r.Body.Bytes(), &conflict) != nil || conflict.Code != "duplicate_recipe_ingredient" {
			t.Fatalf("duplicate: %d %s", r.Code, r.Body)
		}
	}
	assertRecipeIngredientCount(t, f.Recipe.ID, f.GlobalIngredient.ID, 1)
	if r = deleteRecipeLine(f); r.Code != 200 {
		t.Fatal(r.Body)
	}
	if r = addRecipeLine(f, "1.5", "kg"); r.Code != 201 {
		t.Fatal(r.Body)
	}
	var current models.RecipeIngredient
	if err := database.DB.Where("recipe_id = ?", f.Recipe.ID).First(&current).Error; err != nil || current.ID == line.ID || current.Quantity != "1.5" {
		t.Fatal("re-add failed")
	}
	extra := models.RecipeIngredient{RecipeID: f.Recipe.ID, IngredientID: f.GlobalIngredient.ID, Quantity: "3", Unit: "kg"}
	if err := database.DB.Create(&extra).Error; err != nil {
		t.Fatal(err)
	}
	if r = deleteRecipeLine(f); r.Code != 409 {
		t.Fatalf("ambiguous delete returned %d", r.Code)
	}
	assertRecipeIngredientCount(t, f.Recipe.ID, f.GlobalIngredient.ID, 2)
}

func TestRecipeIngredientInsertRollsBackMembership(t *testing.T) {
	t.Setenv("STRICT_WORKSPACE_INGREDIENTS", "false")
	f := setupWorkspaceIngredientTest(t)
	if err := database.DB.Exec("CREATE TRIGGER fail_line BEFORE INSERT ON recipe_ingredients BEGIN SELECT RAISE(ABORT, 'test failure'); END").Error; err != nil {
		t.Fatal(err)
	}
	if r := addRecipeLine(f, "1", "g"); r.Code != 500 {
		t.Fatal(r.Code)
	}
	assertWorkspaceIngredientCount(t, f.PersonalWorkspace.ID, f.GlobalIngredient.ID, 0)
	assertRecipeIngredientCount(t, f.Recipe.ID, f.GlobalIngredient.ID, 0)
}
