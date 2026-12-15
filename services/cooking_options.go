package services

import (
	"math/big"

	"mobile-backend-go/models"
)

func compositionTotals(parts []models.CookingComponent) map[uint]*big.Rat {
	totals := make(map[uint]*big.Rat)
	for _, part := range parts {
		grams, err := cookingRat(part.QuantityG, "composition", false)
		if err != nil || part.RecipeID == 0 {
			return nil
		}
		addRat(totals, part.RecipeID, grams)
	}
	return totals
}

// A price edit increments ConfigurationVersion without changing a physical pack.
func matchesPack(lot models.CookingStockLot, spec models.CookingProductSnapshot) bool {
	if lot.Kind != "packaged" || lot.Unit != "pcs" || lotKey(lot) != spec.ID || lot.PhysicalKey != spec.PhysicalKey || (spec.CatalogProductID != 0 && spec.CatalogProductID != lot.ProductID) || spec.ID == 0 {
		return false
	}
	have, want := compositionTotals(lot.Composition), compositionTotals(spec.Components)
	if len(have) == 0 || len(have) != len(want) {
		return false
	}
	// Legacy assortments may carry a package weight that disagrees with their recipe rows.
	net, err := cookingRat(spec.NetWeightG, "net_weight_g", false)
	if err != nil {
		return false
	}
	for id, grams := range want {
		net.Sub(net, grams)
		if have[id] == nil || have[id].Cmp(grams) != 0 {
			return false
		}
	}
	return net.Sign() == 0
}

// Demand is net of all selected lots. Add back only this lot's selection to
// compute its absolute ceiling while leaving all other choices in place.
func planStockOption(lot models.CookingStockLot, specs map[uint]models.CookingProductSnapshot, remaining map[uint]int, needs map[uint]*big.Rat, selected *big.Rat) (models.CookingStockOption, bool) {
	opt := models.CookingStockOption{LotID: lot.ID, MaxQuantity: "0.000"}
	free, err := stockNumber(lot.Available)
	if err != nil || free.Sign() == 0 {
		return opt, false
	}
	var extra *big.Rat
	switch lot.Kind {
	case "bulk":
		if needs[lot.RecipeID] == nil || lot.Unit != "g" {
			return opt, false
		}
		extra = new(big.Rat).Set(needs[lot.RecipeID])
	case "packaged":
		if _, ordered := remaining[lotKey(lot)]; !ordered {
			return opt, false
		}
		spec, ok := specs[lotKey(lot)]
		if !ok {
			return opt, false
		}
		if !matchesPack(lot, spec) {
			opt.Reason = "incompatible_composition"
			return opt, true
		}
		extra = big.NewRat(int64(remaining[lotKey(lot)]), 1)
		for id, grams := range compositionTotals(spec.Components) {
			if needs[id] == nil {
				return opt, false
			}
			fit := new(big.Rat).Quo(needs[id], grams)
			if fit.Cmp(extra) < 0 {
				extra = fit
			}
		}
	default:
		return opt, false
	}
	if selected != nil {
		extra.Add(extra, selected)
	}
	if free.Cmp(extra) < 0 {
		extra = free
	}
	if lot.Kind == "packaged" {
		extra.SetInt(new(big.Int).Quo(extra.Num(), extra.Denom()))
	}
	if extra.Sign() <= 0 {
		opt.Reason = "no_remaining_demand"
	} else {
		opt.MaxQuantity = stockText(extra)
	}
	return opt, true
}
