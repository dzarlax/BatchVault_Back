package services

import (
	"mobile-backend-go/models"
	"testing"
)

func TestRecipeYieldBySource(t *testing.T) {
	s, _ := cookingStoreFixture(t, false)
	var r models.Recipe
	if err := s.DB.Preload("RecipeIngredients.Ingredient").First(&r, 1).Error; err != nil {
		t.Fatal(err)
	}
	snap := recipeSnapshot(r)
	snap.BaseRecipeIngredientID = 11
	for i := 0; i < 10; i++ {
		meat, output, src, state := "1000", "300", "measured", "cooked"
		left := map[string]string{}
		switch i {
		case 0:
			meat, output, state = "2000", "800", "archived"
		case 1:
			output = "0"
		case 5:
			src = "packed"
			left["1"] = "0"
		case 6:
			src = "packed"
		case 7:
			src = ""
		case 8:
			state = "prepared"
		case 9:
			snap.BaseRecipeIngredientID = 999
		}
		run := models.CookingRun{WorkspaceID: s.WorkspaceID, UserID: s.UserID, State: state, Preparation: &models.CookingPreparation{ByFlavor: true, Flavors: []models.CookingPreparedFlavor{{RecipeID: 1, ActualMeatG: meat, RecipeSnapshot: snap}}}, ActualOutput: []models.CookingComponent{{RecipeID: 1, QuantityG: output}}, OutputSources: map[string]string{"1": src}, RemainderG: left}
		if err := s.DB.Create(&run).Error; err != nil {
			t.Fatal(err)
		}
		if err := s.DB.Create(&models.CookingRunFlavor{WorkspaceID: s.WorkspaceID, RunID: run.ID, RecipeID: 1, RecipeSnapshot: snap, ActualMeatG: meat}).Error; err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.RecipeYield(1)
	if err != nil || len(got.Sources) != 2 || got.Sources[0].Count != 5 || got.Sources[0].SuggestedG != "283.333" || got.Sources[1].Count != 1 || got.Sources[1].SuggestedG != "" {
		t.Fatalf("%+v %v", got, err)
	}
	if s.AcceptYield(1, got.Signature, "packed", dec("283.333")) == nil {
		t.Fatal("wrong source accepted")
	}
	if err := s.AcceptYield(1, got.Signature, "measured", dec("283.333")); err != nil {
		t.Fatal(err)
	}
	if s.AcceptYield(1, got.Signature, "measured", dec("283.333")) == nil {
		t.Fatal("stale accepted")
	}
	after, err := s.RecipeYield(1)
	if err != nil || after.Sources[0].Count != 5 || after.Sources[0].SuggestedG != "" {
		t.Fatalf("lost history %+v", after)
	}
	s.WorkspaceID++
	if _, err := s.RecipeYield(1); err == nil {
		t.Fatal("other workspace")
	}
}
