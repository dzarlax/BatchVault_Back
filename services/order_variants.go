package services

import (
	"fmt"
	"math/big"
	"sort"
	"strconv"

	"mobile-backend-go/models"
)

// The compact packing ID is only a lookup handle. Always compare full keys
// at stock boundaries and fail closed on a collision within the plan.
func physicalVariant(product, pack uint, cfg *models.OrderConfiguration) (uint, string) {
	if cfg == nil {
		return product, ""
	}
	counts := map[string]int{}
	for _, v := range cfg.Portions {
		g, err := ParseCostDecimal(v.Grams)
		if err != nil {
			return 0, "invalid"
		}
		counts[fmt.Sprintf("%d/%s", v.RecipeID, g.RatString())] += v.Count
	}
	key := hashCooking([]any{product, pack, counts})
	n, _ := strconv.ParseUint(key[:8], 16, 32)
	return uint(n&0x3fffffff) | 0x40000000, key
}

func lotKey(l models.CookingStockLot) uint {
	if l.VariantID != 0 {
		return l.VariantID
	}
	return l.ProductID
}

func itemMatchesLot(item models.OrderItem, lot models.CookingStockLot) bool {
	if item.ProductID != lot.ProductID {
		return false
	}
	if item.Configuration == nil {
		return lot.PhysicalKey == ""
	}
	if item.CostSnapshot == nil || item.CostSnapshot.Provenance == nil {
		return false
	}
	_, key := physicalVariant(item.ProductID, item.CostSnapshot.Provenance.Package.ID, item.Configuration)
	return key == lot.PhysicalKey
}

func variantWeights(p models.Product, c *models.OrderConfiguration, recipes map[uint]models.Recipe) (map[uint]*big.Rat, error) {
	weights := map[uint]*big.Rat{}
	total := new(big.Rat)
	for _, v := range c.Portions {
		if _, ok := recipes[v.RecipeID]; !ok || v.Count <= 0 {
			return nil, cookingError("invalid_configuration", "configuration", "Review the selected recipes and portions")
		}
		g, e := cookingRat(v.Grams, "grams", false)
		if e != nil {
			return nil, e
		}
		g.Mul(g, ratN(v.Count))
		total.Add(total, g)
		addRat(weights, v.RecipeID, g)
	}
	net, e := cookingRat(derefDecimal(p.Package.NetWeightG), "net_weight_g", false)
	if e != nil || net.Cmp(total) != 0 {
		return nil, cookingError("invalid_configuration", "configuration", "Package weight has changed")
	}
	return weights, nil
}

func shoppingList(flavors []models.CookingFlavorPlan) ([]models.ShoppingItem, error) {
	return shoppingListWithYield(flavors, nil)
}

func shoppingListWithYield(flavors []models.CookingFlavorPlan, yields map[uint]float64) ([]models.ShoppingItem, error) {
	names := map[uint]string{}
	totals := map[uint]*big.Rat{}
	for _, f := range flavors {
		if f.SuggestedMeatG == nil {
			continue
		}
		target, e := cookingRat(f.TargetFinishedG, "target_finished_g", true)
		if e != nil {
			return nil, e
		}
		if target.Sign() == 0 {
			continue
		}
		amount, e := exactBaseGrams(f, target)
		if e != nil {
			return nil, e
		}
		for _, r := range f.RecipeSnapshot.Ingredients {
			if r.RecipeIngredientID == f.BaseRecipeIngredientID {
				names[r.IngredientID] = r.Name
				addRat(totals, r.IngredientID, amount)
				break
			}
		}
	}
	result := []models.ShoppingItem{}
	for id, n := range totals {
		g, e := cookingString(n)
		if e != nil {
			return nil, e
		}
		percent := yieldPercent(yields, id)
		gross, e := cookingString(purchaseWeight(n, percent))
		if e != nil {
			return nil, e
		}
		result = append(result, models.ShoppingItem{IngredientID: id, Name: names[id], QuantityG: g, PurchaseG: gross, UsableYieldPercent: percent})
	}
	sort.Slice(result, func(i, j int) bool { return result[i].IngredientID < result[j].IngredientID })
	return result, nil
}
func currentVariantID(i models.OrderItem) uint {
	if i.Configuration == nil {
		return i.ProductID
	}
	if i.CostSnapshot == nil || i.CostSnapshot.Provenance == nil {
		return 0
	}
	id, _ := physicalVariant(i.ProductID, i.CostSnapshot.Provenance.Package.ID, i.Configuration)
	return id
}
