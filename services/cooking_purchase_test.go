package services

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"mobile-backend-go/models"
)

func TestPurchaseWeightSnapshotAndCorrection(t *testing.T) {
	s, _ := cookingStoreFixture(t, false)
	in := models.CookingPlanInput{Extras: []models.CookingExtraInput{{RecipeID: 1, FinishedG: "1000"}}}
	stale := quotedDraft(t, s, in)
	setYield := func(p float64) {
		if err := s.DB.Model(&models.WorkspaceIngredient{}).Where("workspace_id = ? AND ingredient_id = ?", s.WorkspaceID, 1).Update("usable_yield_percent", p).Error; err != nil {
			t.Fatal(err)
		}
	}
	setYield(80)
	if _, err := s.Create(stale); err == nil {
		t.Fatal("accepted stale yield")
	}
	body, err := s.Create(quotedDraft(t, s, in))
	run := cookingRunFromResult(t, body, err)
	item := run.Plan.ShoppingList[0]
	if item.QuantityG != "2000.000" || item.PurchaseG != "2500.000" || item.UsableYieldPercent != 80 {
		t.Fatalf("shopping: %+v", item)
	}
	setYield(90)
	input := models.CookingPreparationInput{ByFlavor: true, RunID: &run.ID, Version: run.Version, OperationID: uuid.NewString(), SourceSignature: run.SourceSignature, Flavors: []models.CookingPreparationFlavorInput{{RecipeID: 1, ActualMeatG: "3200"}}}
	prep, err := s.PreparationPreview(input)
	if err != nil || prep.PreparedMeatG != "3200.000" || prep.EstimatedPurchaseGByIngredient["1"] != "4000.000" || len(prep.PurchasedGByIngredient) > 0 {
		t.Fatalf("preview: %+v %v", prep, err)
	}
	input.PurchasedGByIngredient = models.PurchaseWeights{"1": "4100"}
	body, err = s.Prepare(run.ID, input)
	if err != nil {
		t.Fatal(err)
	}
	again, err := s.Prepare(run.ID, input)
	if err != nil || !equalCookingJSON(again, body) {
		t.Fatalf("replay: %v", err)
	}
	saved, err := s.Run(run.ID)
	if err != nil || !saved.Preparation.ByFlavor || saved.Preparation.PurchasedGByIngredient["1"] != "4100" || len(saved.Preparation.EstimatedPurchaseGByIngredient) != 0 {
		t.Fatalf("saved purchase: %+v %v", saved.Preparation, err)
	}
	input.PurchasedGByIngredient = nil
	input.OperationID = uuid.NewString()
	input.Version = saved.Version
	body, err = s.Prepare(run.ID, input)
	reset := cookingRunFromResult(t, body, err)
	if len(reset.Preparation.PurchasedGByIngredient) != 0 || reset.Preparation.EstimatedPurchaseGByIngredient["1"] != "4000.000" {
		t.Fatalf("reset: %+v", reset.Preparation)
	}
}

func TestMixedFlavorPurchaseValidationAndAllocation(t *testing.T) {
	orders, products, recipes := cookingFixture()
	recipes[1].RecipeIngredients[0].IngredientID = 1
	plan, err := BuildCookingPlan(orders, products, recipes, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	plan.UsableYieldByIngredient = map[uint]float64{1: 80, 7: 75}
	in := models.CookingPreparationInput{Flavors: []models.CookingPreparationFlavorInput{{RecipeID: 1, ActualMeatG: "800"}, {RecipeID: 2, ActualMeatG: "2400"}, {RecipeID: 3, ActualMeatG: "100"}}}
	for _, bad := range []models.PurchaseWeights{{"1": "3199.999"}, {"1": "abc"}, {"7": "0"}, {"9": "900"}, {"01": "4000"}} {
		in.PurchasedGByIngredient = bad
		if _, err = CalculateCookingPreparation(plan, in); err == nil {
			t.Fatalf("accepted %v", bad)
		}
	}
	in.PurchasedGByIngredient = models.PurchaseWeights{"1": "4100"}
	prep, err := CalculateCookingPreparation(plan, in)
	if err != nil || !prep.ByFlavor || prep.PreparedMeatG != "3300.000" || prep.CleanGByIngredient["1"] != "3200.000" || prep.EstimatedPurchaseGByIngredient["7"] != "133.333" {
		t.Fatalf("mixed: %+v %v", prep, err)
	}
	run := models.CookingRun{Plan: plan, Preparation: &prep}
	for net, gross := range map[int]int{800: 1025, 2400: 3075} {
		got, estimated := purchaseCostWeight(run, 1, ratN(net))
		if got.Cmp(ratN(gross)) != 0 || estimated {
			t.Fatalf("gross %v, estimated %v", got, estimated)
		}
	}
	in.PreparedMeatG = "3301"
	if _, err = CalculateCookingPreparation(plan, in); err == nil {
		t.Fatal("accepted incompatible mixed total")
	}
	if json.Unmarshal([]byte(`{"purchased_g_by_ingredient":{"1":"100","1":"200"}}`), &in) == nil {
		t.Fatal("accepted repeated purchase")
	}
}

func TestPurchaseCostUsesGrossOnceAndNetForOverhead(t *testing.T) {
	s, run := costFixture(t)
	run.WorkspaceID = s.WorkspaceID
	price := models.Price{WorkspaceID: &s.WorkspaceID, UserID: s.UserID, IngredientID: 1, Unit: "kg", Price: 1000, Quantity: 1, Date: run.Date}
	if err := s.DB.Create(&price).Error; err != nil {
		t.Fatal(err)
	}
	run.Plan.UsableYieldByIngredient = map[uint]float64{1: 80}
	input := models.CookingPreparationInput{ByFlavor: true, Flavors: []models.CookingPreparationFlavorInput{{RecipeID: 1, ActualMeatG: "800"}, {RecipeID: 2, ActualMeatG: "2400"}, {RecipeID: 3, ActualMeatG: "800"}}}
	run.Plan.Flavors[1].RecipeSnapshot.Ingredients[0].IngredientID = 1
	for _, tc := range []struct {
		measured      models.PurchaseWeights
		override      *string
		first, second string
		estimated     bool
	}{
		{nil, nil, "1000.00", "3000.00", true},
		{models.PurchaseWeights{"1": "4100"}, nil, "1025.00", "3075.00", false},
		{models.PurchaseWeights{"1": "4100"}, stringPtr("900"), "900.00", "3075.00", false},
	} {
		input.PurchasedGByIngredient = tc.measured
		prep, err := CalculateCookingPreparation(run.Plan, input)
		if err != nil {
			t.Fatal(err)
		}
		run.Preparation = &prep
		p := expensePlan{scale: 2, bulk: map[uint]models.CostSlice{}, input: models.CookingCostInput{Confirmed: true, CostRates: models.CostRates{Energy: stringPtr("100"), HourlyRate: stringPtr("0")}, ProductionMinutes: stringPtr("0")}}
		if tc.override != nil {
			p.input.Overrides = []models.IngredientOverride{{Key: "1/1/0", Quantity: tc.override}}
		}
		if err = p.food(s.DB, run, nil); err != nil {
			t.Fatal(err)
		}
		if p.bulk[1].Amounts[0] != tc.first || p.bulk[2].Amounts[0] != tc.second || p.bulk[1].Amounts[1] != "20.00" || p.bulk[1].RateBased != tc.estimated {
			t.Fatalf("expected %+v, got %+v", tc, p.bulk)
		}
	}
}
