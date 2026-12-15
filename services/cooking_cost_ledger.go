package services

import (
	"fmt"
	"math"
	"math/big"
	"sort"

	"gorm.io/gorm"

	"mobile-backend-go/models"
)

func sliceTotal(c models.CostSlice) *big.Rat {
	total := ratN(0)
	for _, v := range c.Amounts {
		total.Add(total, expense(v))
	}
	return total
}

func combine(c *models.CostSlice, other models.CostSlice, scale int, subtract bool) {
	for i, v := range other.Amounts {
		n := expense(v)
		if subtract {
			n.Neg(n)
		}
		c.Amounts[i] = n.Add(n, expense(c.Amounts[i])).FloatString(scale)
	}
	if !subtract {
		for _, code := range other.Issues {
			c.Issues = issueOnce(c.Issues, code)
		}
		c.RateBased = c.RateBased || other.RateBased
	}
}

func splitCost(c models.CostSlice, weights map[uint]*big.Rat, scale int) map[uint]models.CostSlice {
	out := map[uint]models.CostSlice{}
	for id := range weights {
		out[id] = models.CostSlice{Issues: append([]string(nil), c.Issues...), RateBased: c.RateBased}
	}
	for k, v := range c.Amounts {
		for id, amount := range spread(expense(v), weights, scale) {
			part := out[id]
			part.Amounts[k] = amount
			out[id] = part
		}
	}
	// A component tie can award the same extra cent to one product several
	// times. Preserve both the component totals and each product's share
	// of the complete cost by moving only excess minor units.
	target := spread(sliceTotal(c), weights, scale)
	delta := map[uint]*big.Rat{}
	ids := []uint{}
	totalWeight := ratN(0)
	for id, v := range target {
		ids = append(ids, id)
		delta[id] = new(big.Rat).Sub(sliceTotal(out[id]), expense(v))
		totalWeight.Add(totalWeight, weights[id])
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	unit := big.NewRat(1, int64(math.Pow10(scale)))
	next := 0
	for _, from := range ids {
		for delta[from].Sign() > 0 {
			for delta[ids[next]].Sign() >= 0 {
				next++
			}
			to := ids[next]
			a, b := out[from], out[to]
			best := -1
			var score *big.Rat
			for i, v := range a.Amounts {
				if expense(v).Cmp(unit) < 0 {
					continue
				}
				difference := new(big.Rat).Sub(expense(v), expense(b.Amounts[i]))
				ideal := times(expense(c.Amounts[i]), ratio(new(big.Rat).Sub(weights[from], weights[to]), totalWeight))
				gain := difference.Sub(difference, ideal)
				if best < 0 || gain.Cmp(score) > 0 {
					best, score = i, gain
				}
			}
			a.Amounts[best] = new(big.Rat).Sub(expense(a.Amounts[best]), unit).FloatString(scale)
			b.Amounts[best] = new(big.Rat).Add(expense(b.Amounts[best]), unit).FloatString(scale)
			out[from], out[to] = a, b
			delta[from].Sub(delta[from], unit)
			delta[to].Add(delta[to], unit)
		}
	}
	return out
}

func (p *expensePlan) record(tx *gorm.DB, run models.CookingRun, op string) error {
	if p == nil {
		return nil
	}
	p.operation = op
	return tx.Create(&models.CookingCostEntry{OperationID: op, WorkspaceID: run.WorkspaceID, RunID: run.ID, Version: 1, EventKey: "quote/" + op, Kind: "quote", Currency: p.Currency, Preview: &p.CookingCostPreview, Input: &p.input}).Error
}

func (p *expensePlan) source(tx *gorm.DB, lot models.CookingStockLot) error {
	if p == nil {
		return nil
	}
	kind := "origin"
	if expense(lot.Quantity).Sign() == 0 {
		kind = "loss"
	}
	return tx.Create(&models.CookingCostEntry{OperationID: p.operation, WorkspaceID: lot.WorkspaceID, RunID: lot.RunID, LotID: lot.ID, Version: 1, EventKey: fmt.Sprint("origin/", lot.ID), Kind: kind, Currency: p.Currency, Quantity: lot.Quantity, Cost: p.bulk[lot.RecipeID]}).Error
}

// A debit is written before the stock transaction commits, including when
// older clients use an existing lot. A later issue receives any residual.
func takeCost(tx *gorm.DB, lot models.CookingStockLot, qty, kind, key string, allocation, order uint, products map[uint]*big.Rat) (models.CookingCostEntry, map[uint]models.CostSlice, error) {
	var entries []models.CookingCostEntry
	found := models.CookingCostEntry{Cost: models.CostSlice{Issues: []string{"missing_source"}}}
	if !tx.Migrator().HasTable(&models.CookingCostEntry{}) {
		return found, nil, nil
	}
	if e := tx.Where("workspace_id = ? AND lot_id = ?", lot.WorkspaceID, lot.ID).Order("id").Find(&entries).Error; e != nil {
		return found, nil, e
	}
	if len(entries) == 0 || entries[0].Kind != "origin" {
		if kind == "loss" && ProductionProfitEnabled() {
			found.WorkspaceID = lot.WorkspaceID
			found.Version = 1
			found.Kind = kind
			found.EventKey = key
			found.RunID = lot.RunID
			found.LotID = lot.ID
			found.Quantity = qty
			return found, nil, tx.Create(&found).Error
		}
		return found, nil, nil
	}
	origin := entries[0]
	scale := moneyScale(origin.Currency)
	balance := origin.Cost
	for _, entry := range entries[1:] {
		if entry.Kind == "unknown" {
			balance.Issues = issueOnce(balance.Issues, "missing_source")
			continue
		}
		combine(&balance, entry.Cost, scale, true)
	}
	n := expense(qty)
	remaining := expense(lot.Quantity)
	if remaining.Sign() < 0 || n.Sign() <= 0 {
		return found, nil, expenseError()
	}
	// Include the unsold balance in the same rounding pass as every product.
	weights := map[uint]*big.Rat{0: remaining}
	if len(products) == 0 {
		weights[1] = n
	} else {
		total := ratN(0)
		for _, weight := range products {
			total.Add(total, weight)
		}
		if total.Sign() <= 0 {
			return found, nil, expenseError()
		}
		for id, weight := range products {
			weights[id] = times(n, ratio(weight, total))
		}
	}
	parts := splitCost(balance, weights, scale)
	delete(parts, 0)
	var piece models.CostSlice
	for _, v := range parts {
		combine(&piece, v, scale, false)
	}
	debit := models.CookingCostEntry{WorkspaceID: lot.WorkspaceID, RunID: lot.RunID, Version: 1, LotID: lot.ID, Kind: kind, EventKey: key, AllocationID: allocation, OrderID: order, Quantity: qty, Currency: origin.Currency, Cost: piece}
	err := tx.Create(&debit).Error
	return debit, parts, err
}

type costLinks struct {
	weights map[uint]map[uint]*big.Rat
	rows    map[uint]models.CookingCostEntry
	scale   int
}

func (p *expensePlan) links(run models.CookingRun, preview models.CookingPackingPreview) *costLinks {
	if p == nil {
		return nil
	}
	links := &costLinks{weights: map[uint]map[uint]*big.Rat{}, rows: map[uint]models.CookingCostEntry{}, scale: p.scale}
	for _, l := range preview.Lines {
		if l.Quantity == 0 {
			continue
		}
		id := l.ProductID
		links.rows[id] = models.CookingCostEntry{OperationID: p.operation, WorkspaceID: run.WorkspaceID, RunID: run.ID, Version: 1, Currency: p.Currency, Kind: "origin", Cost: p.packed[id], Sources: map[uint]models.CostSlice{}, SourceGrams: map[uint]string{}}
		for _, spec := range run.Plan.Products {
			if spec.ID != id {
				continue
			}
			for _, v := range spec.Components {
				if links.weights[v.RecipeID] == nil {
					links.weights[v.RecipeID] = map[uint]*big.Rat{}
				}
				addRat(links.weights[v.RecipeID], id, times(expense(v.QuantityG), ratN(l.Quantity)))
			}
		}
	}
	return links
}

func (l *costLinks) consume(tx *gorm.DB, lot models.CookingStockLot, a models.CookingStockAllocation) error {
	var weights map[uint]*big.Rat
	if l != nil {
		weights = l.weights[lot.RecipeID]
	}
	debit, parts, e := takeCost(tx, lot, a.Quantity, "bulk", fmt.Sprint("bulk/", a.ID), a.ID, 0, weights)
	if e != nil || l == nil {
		return e
	}

	if len(weights) == 0 {
		return expenseError()
	}
	grams := spread(expense(a.Quantity), weights, 3)
	if parts == nil {
		parts = splitCost(debit.Cost, weights, l.scale)
	}
	for id, part := range parts {
		row := l.rows[id]
		if debit.Currency != "" && debit.Currency != row.Currency {
			part = models.CostSlice{Issues: []string{"currency_mismatch"}}
		}
		row.Sources[lot.ID] = part
		row.SourceGrams[lot.ID] = grams[id]
		combine(&row.Cost, part, l.scale, false)
		l.rows[id] = row
	}
	return nil
}

func (l *costLinks) store(tx *gorm.DB, lot models.CookingStockLot) error {
	if l == nil {
		return nil
	}
	row := l.rows[lotKey(lot)]
	if len(row.Sources) == 0 {
		return expenseError()
	}
	row.LotID = lot.ID
	row.Quantity = lot.Quantity
	row.EventKey = fmt.Sprint("origin/", lot.ID)
	return tx.Create(&row).Error
}
