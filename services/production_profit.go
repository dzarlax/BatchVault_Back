package services

import (
	"math/big"

	"gorm.io/gorm"

	"mobile-backend-go/database"
	"mobile-backend-go/models"
)

type profitGraph struct {
	currency    string
	scale       int
	allocations map[uint][]models.CookingStockAllocation
	lots        map[uint]models.CookingStockLot
	origins     map[uint]models.CookingCostEntry
	debits      map[uint]models.CookingCostEntry
}

func (s CookingService) graph(tx *gorm.DB, id uint) (profitGraph, models.ProfitReport, error) {
	report := models.ProfitReport{}
	g := profitGraph{allocations: map[uint][]models.CookingStockAllocation{}, lots: map[uint]models.CookingStockLot{}, origins: map[uint]models.CookingCostEntry{}, debits: map[uint]models.CookingCostEntry{}}
	cur, e := s.packagingCurrency(tx, false)
	if e != nil {
		return g, report, e
	}
	g.currency = cur
	g.scale = moneyScale(cur)
	report.Currency = cur
	var as []models.CookingStockAllocation
	q := tx.Where("workspace_id = ? AND kind = ? AND state IN ?", s.WorkspaceID, "order", []string{"held", "consumed"})
	if id != 0 {
		q = q.Where("order_id = ?", id)
	}
	if e = q.Order("id").Find(&as).Error; e != nil {
		return g, report, e
	}
	lotIDs := []uint{}
	for _, a := range as {
		g.allocations[a.OrderID] = append(g.allocations[a.OrderID], a)
		lotIDs = append(lotIDs, a.LotID)
	}
	var lots []models.CookingStockLot
	if e = tx.Select("id", "quantity", "product_id", "physical_key").Where("workspace_id = ? AND id IN ?", s.WorkspaceID, lotIDs).Find(&lots).Error; e != nil {
		return g, report, e
	}
	for _, l := range lots {
		g.lots[l.ID] = l
	}
	var entries []models.CookingCostEntry
	query := tx.Where("workspace_id = ?", s.WorkspaceID).Where("lot_id IN ?", lotIDs)
	if id == 0 {
		query = tx.Where("workspace_id = ? AND (lot_id IN ? OR kind = ?)", s.WorkspaceID, lotIDs, "loss")
	}
	if e = query.Omit("Preview", "Input", "Sources", "SourceGrams").Order("id").Find(&entries).Error; e != nil {
		return g, report, e
	}
	losses := ratN(0)
	for _, v := range entries {
		if v.Kind == "loss" {
			if v.Currency != cur || len(v.Cost.Issues) > 0 {
				report.UnknownLosses++
			} else {
				losses.Add(losses, sliceTotal(v.Cost))
			}
		}
		if v.Kind == "origin" {
			g.origins[v.LotID] = v
			continue
		}
		if v.Kind == "issue" {
			g.debits[v.AllocationID] = v
		}
		if origin, ok := g.origins[v.LotID]; ok {
			if v.Kind == "unknown" {
				origin.Cost.Issues = issueOnce(origin.Cost.Issues, "missing_source")
			} else {
				combine(&origin.Cost, v.Cost, g.scale, true)
			}
			g.origins[v.LotID] = origin
		}
	}
	report.Losses = losses.FloatString(g.scale)
	return g, report, nil
}

func (g profitGraph) order(o models.Order) models.ProductionProfit {
	out := models.ProductionProfit{OrderID: o.ID, Currency: g.currency, Coverage: "measured", Issues: []string{}}
	scale := g.scale
	rev, est, list := ratN(0), ratN(0), ratN(0)
	reference := true
	need := map[uint]int{}
	products := map[uint]models.OrderItem{}
	var c models.CostSlice
	for _, i := range o.Items {
		n := ratN(i.Quantity)
		price, _ := costFloat(i.Price)
		cost, _ := costFloat(i.Cost_price)
		rev.Add(rev, times(price, n))
		est.Add(est, times(cost, n))
		need[i.ID] = i.Quantity
		products[i.ID] = i
		if snap := i.CostSnapshot; snap != nil && snap.ReferencePrice != nil {
			if snap.ReferenceCurrency != g.currency {
				reference = false
				c.Issues = issueOnce(c.Issues, "currency_mismatch")
			} else {
				v, _ := costFloat(*snap.ReferencePrice)
				list.Add(list, times(v, n))
			}
		} else {
			reference = false
		}
	}
	if len(need) == 0 {
		c.Issues = issueOnce(c.Issues, "uncovered_units")
	}
	for _, a := range g.allocations[o.ID] {
		lot := g.lots[a.LotID]
		qty := expense(a.Quantity)
		if lot.ID == 0 || !itemMatchesLot(products[a.OrderItemID], lot) || !qty.IsInt() || qty.Cmp(ratN(need[a.OrderItemID])) > 0 || o.Status == "canceled" || o.Status == "finished" && a.State != "consumed" {
			c.Issues = issueOnce(c.Issues, "unmatched_issue")
			continue
		}
		need[a.OrderItemID] -= int(qty.Num().Int64())
		v, ok := g.debits[a.ID]
		if a.State == "held" {
			v, ok = g.origins[a.LotID]
			if ok {
				v.Cost = splitCost(v.Cost, map[uint]*big.Rat{0: new(big.Rat).Sub(expense(lot.Quantity), qty), 1: qty}, scale)[1]
			}
		}
		if !ok || v.Version != 1 || v.LotID != lot.ID {
			c.Issues = issueOnce(c.Issues, "missing_source")
			continue
		}
		if v.Currency != g.currency {
			c.Issues = issueOnce(c.Issues, "currency_mismatch")
			continue
		}
		combine(&c, v.Cost, scale, false)
	}
	for _, n := range need {
		out.UncoveredUnits += n
	}
	if out.UncoveredUnits > 0 {
		c.Issues = issueOnce(c.Issues, "uncovered_units")
	}
	rev = expense(rev.FloatString(scale))
	est = expense(est.FloatString(scale))
	out.Revenue = rev.FloatString(scale)
	out.Estimate = est.FloatString(scale)
	out.EstimatedProfit = new(big.Rat).Sub(rev, est).FloatString(scale)
	if reference && len(o.Items) > 0 {
		out.Discount = amountString(new(big.Rat).Sub(list, rev), scale)
	}
	total := sliceTotal(c)
	out.KnownCost = total.FloatString(scale)
	out.Ingredients = expense(c.Amounts[0]).FloatString(scale)
	out.Energy = expense(c.Amounts[1]).FloatString(scale)
	out.ProductionLabor = expense(c.Amounts[2]).FloatString(scale)
	out.Packaging = expense(c.Amounts[3]).FloatString(scale)
	out.PackingLabor = expense(c.Amounts[4]).FloatString(scale)
	if len(c.Issues) > 0 {
		out.Coverage = "incomplete"
		out.Issues = c.Issues
		return out
	}
	if c.RateBased {
		out.Coverage = "rate_based"
	}
	out.Earned = o.Status == "finished"
	profit := new(big.Rat).Sub(rev, total)
	out.Cost = amountString(total, scale)
	out.Profit = amountString(profit, scale)
	out.BeforeLabor = amountString(new(big.Rat).Add(profit, new(big.Rat).Add(expense(out.ProductionLabor), expense(out.PackingLabor))), scale)
	out.Variance = amountString(new(big.Rat).Sub(est, total), scale)
	if rev.Sign() > 0 {
		out.MarginPercent = amountString(ratio(times(profit, ratN(100)), rev), 2)
	}
	return out
}

func (s CookingService) OrderProfit(id uint) (v models.ProductionProfit, err error) {
	err = database.CostingTransaction(s.DB, true, func(tx *gorm.DB) error {
		var o models.Order
		if e := tx.Where("workspace_id = ? AND id = ?", s.WorkspaceID, id).Preload("Items").First(&o).Error; e != nil {
			return e
		}
		g, _, e := s.graph(tx, id)
		if e != nil {
			return e
		}
		v = g.order(o)
		return nil
	})
	return
}

func bucketAdd(b *models.ProfitBucket, v models.ProductionProfit, scale int) {
	b.Count++
	b.OrderIDs = append(b.OrderIDs, v.OrderID)
	b.Revenue = new(big.Rat).Add(expense(b.Revenue), expense(v.Revenue)).FloatString(scale)
	if !v.Earned {
		return
	}
	add := func(a, b *string) *string { return amountString(new(big.Rat).Add(expense(*a), expense(*b)), scale) }
	b.Cost = add(b.Cost, v.Cost)
	b.Profit = add(b.Profit, v.Profit)
	b.BeforeLabor = add(b.BeforeLabor, v.BeforeLabor)
}

func (s CookingService) ProfitReport() (out models.ProfitReport, err error) {
	err = database.CostingTransaction(s.DB, true, func(tx *gorm.DB) error {
		g, r, e := s.graph(tx, 0)
		if e != nil {
			return e
		}
		zero := ratN(0).FloatString(g.scale)
		r.Measured = models.ProfitBucket{OrderIDs: []uint{}, Revenue: zero, Cost: &zero, Profit: &zero, BeforeLabor: &zero}
		r.RateBased = r.Measured
		r.Combined = r.Measured
		r.Incomplete.Revenue = zero
		r.Incomplete.OrderIDs = []uint{}
		var orders []models.Order
		if e = tx.Where("workspace_id = ? AND status IN ?", s.WorkspaceID, []string{"finished", "ready", "in_progress", "new"}).Preload("Items").Order("id DESC").Find(&orders).Error; e != nil {
			return e
		}
		for _, o := range orders {
			v := g.order(o)
			for _, code := range v.Issues {
				if code == "unmatched_issue" {
					r.UnmatchedIssues++
				}
			}
			delete(g.allocations, o.ID)
			if o.Status != "finished" {
				continue
			}
			switch v.Coverage {
			case "measured":
				bucketAdd(&r.Measured, v, g.scale)
			case "rate_based":
				bucketAdd(&r.RateBased, v, g.scale)
			default:
				bucketAdd(&r.Incomplete, v, g.scale)
			}
			if v.Earned {
				bucketAdd(&r.Combined, v, g.scale)
			}
		}
		for _, rows := range g.allocations {
			for _, a := range rows {
				if a.State == "consumed" {
					r.UnmatchedIssues++
				}
			}
		}
		out = r
		return nil
	})
	return
}
