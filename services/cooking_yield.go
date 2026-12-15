package services

import (
	"math/big"
	"reflect"
	"strconv"

	"gorm.io/gorm"
	"mobile-backend-go/database"
	"mobile-backend-go/models"
)

type RecipeYieldSummary struct {
	Signature string        `json:"signature,omitempty"`
	PlannedG  string        `json:"planned_g"`
	BaseG     string        `json:"base_g"`
	PurchaseG string        `json:"purchase_g"`
	Sources   []YieldSample `json:"sources"`
}

type YieldSample struct {
	Source     string `json:"source"`
	Count      int    `json:"count"`
	FinishedG  string `json:"finished_g"`
	CleanG     string `json:"clean_g"`
	SuggestedG string `json:"suggested_g,omitempty"`
}

type yieldTotals struct {
	count           int
	clean, finished big.Rat
}

func (s CookingService) RecipeYield(id uint) (RecipeYieldSummary, error) {
	out := RecipeYieldSummary{Sources: []YieldSample{}}
	var recipe models.Recipe
	if err := s.DB.Where("workspace_id = ?", s.WorkspaceID).Preload("RecipeIngredients.Ingredient").First(&recipe, id).Error; err != nil {
		return out, err
	}
	snapshot := recipeSnapshot(recipe)
	bases := recipeBaseRows(snapshot)
	if len(bases) != 1 {
		return out, nil
	}
	b := bases[0]
	base, err := amountInGrams(b.Quantity, b.Unit, "base")
	if err != nil || base.Sign() <= 0 {
		return out, nil
	}
	snapshot.BaseRecipeIngredientID = b.RecipeIngredientID
	yields, err := loadUsableYields(s.DB, s.WorkspaceID, []models.CookingFlavorPlan{{RecipeSnapshot: snapshot}})
	if err != nil {
		return out, err
	}
	out.BaseG = base.FloatString(3)
	out.PurchaseG = purchaseWeight(base, yieldPercent(yields, b.IngredientID)).FloatString(3)
	out.PlannedG = derefDecimal(recipe.PlannedYieldG)
	totals := map[string]*yieldTotals{"measured": {}, "packed": {}}
	ids := s.DB.Model(&models.CookingRunFlavor{}).Select("run_id").Where("workspace_id = ? AND recipe_id = ?", s.WorkspaceID, id)
	var runs []models.CookingRun
	q := s.DB.Select("id", "preparation", "actual_output", "output_sources", "remainder_g").Where("workspace_id = ? AND id IN (?) AND state IN ?", s.WorkspaceID, ids, []string{"cooked", "archived"})
	for {
		runs = nil
		if err := q.Order("id").Limit(100).Find(&runs).Error; err != nil {
			return out, err
		}
		for _, run := range runs {
			addYieldSample(totals, snapshot, run)
		}
		if len(runs) < 100 {
			break
		}
		q = q.Where("id > ?", runs[len(runs)-1].ID)
	}
	for _, source := range []string{"measured", "packed"} {
		t := totals[source]
		if t.count == 0 {
			continue
		}
		sample := YieldSample{Source: source, Count: t.count, CleanG: t.clean.FloatString(3), FinishedG: t.finished.FloatString(3)}
		if t.count >= 5 {
			proposed := new(big.Rat).Quo(new(big.Rat).Mul(base, &t.finished), &t.clean).FloatString(3)
			current, _ := ratString(out.PlannedG)
			if value, e := cookingRat(proposed, "yield", false); e == nil && (current == nil || current.Cmp(value) != 0) {
				sample.SuggestedG = proposed
			}
		}
		out.Sources = append(out.Sources, sample)
	}
	out.Signature = hashCooking([]any{s.WorkspaceID, snapshot, out})
	return out, nil
}

func addYieldSample(totals map[string]*yieldTotals, snapshot models.CookingRecipeSnapshot, run models.CookingRun) {
	if run.Preparation == nil || !run.Preparation.ByFlavor {
		return
	}
	key := strconv.FormatUint(uint64(snapshot.ID), 10)
	source := run.OutputSources[key]
	t := totals[source]
	if t == nil {
		return
	}
	if source == "packed" {
		if _, err := cookingRat(run.RemainderG[key], "remainder", true); err != nil {
			return
		}
	}
	var clean, finished *big.Rat
	for _, f := range run.Preparation.Flavors {
		if f.RecipeID != snapshot.ID {
			continue
		}
		if clean != nil || f.RecipeSnapshot.ID != snapshot.ID || f.RecipeSnapshot.BaseRecipeIngredientID != snapshot.BaseRecipeIngredientID || !reflect.DeepEqual(f.RecipeSnapshot.Ingredients, snapshot.Ingredients) {
			return
		}
		v, e := cookingRat(f.ActualMeatG, "meat", false)
		if e != nil {
			return
		}
		clean = v
	}
	for _, o := range run.ActualOutput {
		if o.RecipeID != snapshot.ID {
			continue
		}
		if finished != nil {
			return
		}
		v, e := cookingRat(o.QuantityG, "output", true)
		if e != nil {
			return
		}
		finished = v
	}
	if clean == nil || finished == nil {
		return
	}
	t.count++
	t.clean.Add(&t.clean, clean)
	t.finished.Add(&t.finished, finished)
}

// AcceptYield applies only an unchanged, server-calculated recommendation.
func (s CookingService) AcceptYield(id uint, signature, source string, grams *models.Decimal) error {
	return database.RecipeCookingMutation(s.DB, s.WorkspaceID, id, func(tx *gorm.DB) error {
		s.DB = tx
		current, err := s.RecipeYield(id)
		if err != nil {
			return err
		}
		stale := cookingConflict("yield_changed", "Refresh the recipe yield before applying a suggestion")
		if signature == "" || signature != current.Signature || grams == nil {
			return stale
		}
		target, err := ratString(string(*grams))
		if err != nil {
			return stale
		}
		for _, row := range current.Sources {
			if row.Source != source || row.SuggestedG == "" {
				continue
			}
			suggestion, e := ratString(row.SuggestedG)
			if e == nil && target.Cmp(suggestion) == 0 {
				return tx.Model(&models.Recipe{}).Where("workspace_id = ? AND id = ?", s.WorkspaceID, id).Update("planned_yield_g", grams).Error
			}
		}
		return stale
	})
}
