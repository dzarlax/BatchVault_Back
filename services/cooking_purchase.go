package services

import (
	"math"
	"math/big"
	"strconv"

	"gorm.io/gorm"
	"mobile-backend-go/models"
)

// Include alternative base selections, even when stock covers all planned demand.
func loadUsableYields(tx *gorm.DB, workspaceID uint, flavors []models.CookingFlavorPlan) (map[uint]float64, error) {
	seen := map[uint]bool{}
	ids := []uint{}
	for _, f := range flavors {
		for _, row := range recipeBaseRows(f.RecipeSnapshot) {
			if !seen[row.IngredientID] {
				seen[row.IngredientID] = true
				ids = append(ids, row.IngredientID)
			}
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	var rows []models.WorkspaceIngredient
	if err := tx.Select("ingredient_id", "usable_yield_percent").Where("workspace_id = ? AND ingredient_id IN ?", workspaceID, ids).Find(&rows).Error; err != nil {
		return nil, err
	}
	// The default is implicit to preserve the original catalog fingerprint.
	yields := map[uint]float64{}
	for _, row := range rows {
		if row.UsableYieldPercent != 100 {
			yields[row.IngredientID] = row.UsableYieldPercent
		}
	}
	return yields, nil
}

func yieldPercent(yields map[uint]float64, id uint) float64 {
	if p := yields[id]; p >= 0.01 && p <= 100 {
		return p
	}
	return 100
}

func purchaseWeight(net *big.Rat, percent float64) *big.Rat {
	return times(net, big.NewRat(10000, int64(math.Round(percent*100))))
}

func savePurchaseWeights(out *models.CookingPreparation, plan models.CookingPlan, nets map[uint]*big.Rat, measured models.PurchaseWeights) error {
	const field = "purchased_g_by_ingredient"
	out.CleanGByIngredient = map[string]string{}
	out.EstimatedPurchaseGByIngredient = map[string]string{}
	out.PurchasedGByIngredient = map[string]string{}
	for id, net := range nets {
		key := strconv.FormatUint(uint64(id), 10)
		clean, err := cookingString(net)
		if err != nil {
			return err
		}
		out.CleanGByIngredient[key] = clean
		if raw, ok := measured[key]; ok {
			gross, err := cookingRat(raw, field, false)
			if err != nil {
				return err
			}
			if net.Sign() == 0 || gross.Cmp(net) < 0 {
				return cookingError("invalid_purchase_weight", field, "Purchase must cover the positive clean weight of the selected ingredient")
			}
			out.PurchasedGByIngredient[key] = raw
			continue
		}
		estimate, err := cookingString(purchaseWeight(net, yieldPercent(plan.UsableYieldByIngredient, id)))
		if err != nil {
			return err
		}
		out.EstimatedPurchaseGByIngredient[key] = estimate
	}
	if len(measured) != len(out.PurchasedGByIngredient) {
		return cookingError("unknown_purchase_ingredient", field, "Only selected base ingredients may have purchase weights")
	}
	return nil
}

// Keep full precision until cost allocation. Old preparations without measurements
// or yield snapshots retain their original net cost basis.
func purchaseCostWeight(run models.CookingRun, id uint, net *big.Rat) (*big.Rat, bool) {
	key := strconv.FormatUint(uint64(id), 10)
	prep := run.Preparation
	if measured, ok := prep.PurchasedGByIngredient[key]; ok {
		if total := expense(prep.CleanGByIngredient[key]); total.Sign() > 0 {
			return times(net, ratio(expense(measured), total)), false
		}
	}
	percent := yieldPercent(run.Plan.UsableYieldByIngredient, id)
	return purchaseWeight(net, percent), net.Sign() > 0 && (percent != 100 || prep.ByFlavor)
}
