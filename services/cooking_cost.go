package services

import (
	"fmt"
	"math"
	"math/big"
	"os"
	"sort"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"mobile-backend-go/database"
	"mobile-backend-go/models"
)

func ProductionProfitEnabled() bool {
	return strings.EqualFold(strings.TrimSpace(os.Getenv("COOKING_ENABLED")), "true") && strings.EqualFold(strings.TrimSpace(os.Getenv("PRODUCTION_PROFIT_ENABLED")), "true")
}

func expenseError() error {
	return cookingError("invalid_cost", "cost", "Review amounts, ingredient overrides and minutes")
}

func validExpense(v *string) bool {
	return v == nil || ValidateCostDecimal((*models.Decimal)(v), 4, true) == nil
}

func validRates(v models.CostRates) bool {
	return validExpense(v.HourlyRate) && validExpense(v.Energy) && validExpense(v.KWh) && validExpense(v.Tariff) && (v.Energy == nil || v.KWh == nil && v.Tariff == nil)
}

func (s CookingService) costRates(tx *gorm.DB) (models.CookingCostSettings, error) {
	cur, e := s.packagingCurrency(tx, false)
	v := models.CookingCostSettings{WorkspaceID: s.WorkspaceID, Currency: cur}
	if e != nil {
		return v, e
	}
	e = tx.Where("workspace_id = ? AND currency = ?", s.WorkspaceID, cur).Limit(1).Find(&v).Error
	return v, e
}

func (s CookingService) CostSettings(in *models.CookingCostSettings) (out models.CookingCostSettings, err error) {
	if in == nil {
		err = database.CostingTransaction(s.DB, true, func(tx *gorm.DB) error { var e error; out, e = s.costRates(tx); return e })
		return
	}
	if len(in.Devices) > 0 {
		if in.Energy != nil || in.KWh != nil {
			return out, expenseError()
		}
		usage := ratN(0)
		for _, device := range in.Devices {
			if strings.TrimSpace(device.Name) == "" || device.Count <= 0 || !validExpense(&device.Watts) || !validExpense(&device.Hours) || expense(device.Watts).Sign() == 0 {
				return out, expenseError()
			}
			usage.Add(usage, times(ratN(device.Count), times(expense(device.Watts), expense(device.Hours))))
		}
		copy := *in
		copy.KWh = amountString(ratio(usage, ratN(1000)), 4)
		in = &copy
	}
	if !validRates(in.CostRates) {
		return out, expenseError()
	}
	err = database.CookingTransaction(s.DB, s.WorkspaceID, func(tx *gorm.DB, _ *models.CookingWorkspaceState) error {
		currency, e := s.packagingCurrency(tx, true)
		if e != nil {
			return e
		}
		if currency != in.Currency {
			return cookingConflict("currency_mismatch", "Workspace currency changed")
		}
		out = *in
		out.WorkspaceID = s.WorkspaceID
		return tx.Clauses(clause.OnConflict{UpdateAll: true}).Create(&out).Error
	})
	return
}

func ratN(n int) *big.Rat          { return big.NewRat(int64(n), 1) }
func times(a, b *big.Rat) *big.Rat { return new(big.Rat).Mul(a, b) }
func ratio(a, b *big.Rat) *big.Rat { return new(big.Rat).Quo(a, b) }

// Internal decimals have already passed validation or come from frozen records.
func expense(s string) *big.Rat {
	if s == "" {
		return ratN(0)
	}
	n, e := ParseCostDecimal(s)
	if e != nil {
		panic("corrupt internal amount")
	}
	return n
}

func amountString(n *big.Rat, scale int) *string {
	if n == nil {
		return nil
	}
	v := n.FloatString(scale)
	return &v
}

func labor(rate, minutes *string) *big.Rat {
	if rate == nil || minutes == nil {
		return nil
	}
	return ratio(times(expense(*rate), expense(*minutes)), ratN(60))
}

func issueOnce(list []string, code string) []string {
	for _, v := range list {
		if v == code {
			return list
		}
	}
	return append(list, code)
}

// Round the pool once, then distribute minor units by fractional remainder.
func apportion(values map[uint]*big.Rat, scale int) map[uint]string {
	total := ratN(0)
	unit := ratN(int(math.Pow10(scale)))
	ids := []uint{}
	floor := map[uint]*big.Rat{}
	frac := map[uint]*big.Rat{}
	whole := ratN(0)
	for id, v := range values {
		if v == nil {
			continue
		}
		ids = append(ids, id)
		total.Add(total, v)
		n := times(v, unit)
		base := new(big.Rat).SetInt(new(big.Int).Quo(n.Num(), n.Denom()))
		floor[id] = base
		whole.Add(whole, base)
		frac[id] = new(big.Rat).Sub(n, base)
	}
	sort.Slice(ids, func(i, j int) bool {
		a, b := ids[i], ids[j]
		cmp := frac[a].Cmp(frac[b])
		return cmp > 0 || cmp == 0 && a < b
	})
	left := new(big.Rat).Sub(times(expense(total.FloatString(scale)), unit), whole)
	out := map[uint]string{}
	for i, id := range ids {
		if int64(i) < left.Num().Int64() {
			floor[id].Add(floor[id], ratN(1))
		}
		out[id] = ratio(floor[id], unit).FloatString(scale)
	}
	return out
}

func spread(value *big.Rat, weights map[uint]*big.Rat, scale int) map[uint]string {
	sum := ratN(0)
	for _, q := range weights {
		sum.Add(sum, q)
	}
	exact := map[uint]*big.Rat{}
	if sum.Sign() > 0 && value != nil {
		for id, q := range weights {
			exact[id] = times(value, ratio(q, sum))
		}
	}
	return apportion(exact, scale)
}

type expensePlan struct {
	operation    string
	defaultPower bool
	models.CookingCostPreview
	bulk, packed map[uint]models.CostSlice
	input        models.CookingCostInput
	scale        int
}

func (p *expensePlan) missing(c *models.CostSlice, code string) {
	c.Issues = issueOnce(c.Issues, code)
	p.Issues = issueOnce(p.Issues, code)
	p.Coverage = "incomplete"
}

func (p *expensePlan) addRate(c *models.CostSlice) {
	c.RateBased = true
	if p.Coverage != "incomplete" {
		p.Coverage = "rate_based"
	}
}

func (p *expensePlan) food(tx *gorm.DB, run models.CookingRun, output []models.CookingComponent) error {
	if run.Preparation == nil {
		return cookingConflict("state_conflict", "Save preparation first")
	}
	in := p.input
	amounts := map[uint]*big.Rat{}
	weights := map[uint]*big.Rat{}
	yield := map[uint]*big.Rat{}
	for _, o := range output {
		yield[o.RecipeID] = expense(o.QuantityG)
	}
	overrides := map[string]models.IngredientOverride{}
	for _, v := range in.Overrides {
		if !validExpense(v.Amount) || !validExpense(v.Quantity) || v.Key == "" || overrides[v.Key].Key != "" {
			return expenseError()
		}
		overrides[v.Key] = v
	}
	ids := []uint{}
	for _, f := range run.Preparation.Flavors {
		for _, row := range f.RecipeSnapshot.Ingredients {
			ids = append(ids, row.IngredientID)
		}
	}
	var prices []models.Price
	y, m, d := run.Date.Date()
	cutoff := time.Date(y, m, d+1, 0, 0, 0, 0, run.Date.Location())
	if err := tx.Where("workspace_id = ? AND ingredient_id IN ? AND date < ?", run.WorkspaceID, ids, cutoff).Order("date DESC, created_at DESC, id DESC").Find(&prices).Error; err != nil {
		return err
	}
	byUnit := map[string]models.Price{}
	for _, v := range prices {
		u, _, _ := normalizedUnit(v.Unit)
		k := fmt.Sprint(v.IngredientID, "/", u)
		if _, exists := byUnit[k]; !exists && v.Quantity > 0 && v.Price >= 0 {
			byUnit[k] = v
		}
	}
	for _, f := range run.Preparation.Flavors {
		id := f.RecipeID
		weights[id] = expense(f.ActualMeatG)
		amounts[id] = ratN(0)
		var c models.CostSlice
		if !in.Confirmed || p.defaultPower || run.OutputSources[fmt.Sprint(id)] == "packed" {
			p.addRate(&c)
		}
		var gross *big.Rat
		var estimated bool
		rows := []models.CookingIngredientAmount{}
		for _, base := range f.RecipeSnapshot.Ingredients {
			if base.RecipeIngredientID == f.RecipeSnapshot.BaseRecipeIngredientID {
				gross, estimated = purchaseCostWeight(run, base.IngredientID, weights[id])
				quantity, err := cookingString(gross)
				if err != nil {
					return err
				}
				base.Quantity = quantity
				base.Unit = "g"
				rows = append(rows, base)
				break
			}
		}
		if len(rows) == 0 {
			p.missing(&c, "missing_source")
		}
		rows = append(rows, f.Ingredients...)
		for i, row := range rows {
			key := fmt.Sprintf("%d/%d/%d", id, row.IngredientID, i)
			v := models.CostIngredient{Key: key, RecipeID: id, IngredientID: row.IngredientID, Name: row.Name, Unit: row.Unit, Quantity: row.Quantity}
			o := overrides[key]
			delete(overrides, key)
			if o.Quantity != nil {
				if i == 0 && !run.Preparation.ByFlavor {
					// Legacy overrides also supplied the processed weight for overhead.
					// Per-flavor measurements already record the actual net weight.
					weights[id] = expense(*o.Quantity)
				}
				v.Quantity = *o.Quantity
			}
			u, factor, _ := normalizedUnit(row.Unit)
			q := expense(v.Quantity)
			if i == 0 && gross != nil && o.Quantity == nil {
				q = gross
				if estimated && o.Amount == nil {
					p.addRate(&c)
				}
			}
			var n *big.Rat
			if o.Amount != nil {
				n = expense(*o.Amount)
			} else if q.Sign() == 0 {
				n = ratN(0)
			} else if price, ok := byUnit[fmt.Sprint(row.IngredientID, "/", u)]; ok {
				_, purchaseFactor, _ := normalizedUnit(price.Unit)
				value, err := costFloat(price.Price)
				if err != nil {
					return expenseError()
				}
				qty, err := costFloat(price.Quantity)
				if err != nil {
					return expenseError()
				}
				rate := ratio(times(value, factor), times(qty, purchaseFactor))
				n = times(q, rate)
				v.Rate = rate.RatString()
				v.PriceID = price.ID
				v.Date = price.Date.Format("2006-01-02")
			}
			if n == nil {
				p.missing(&c, "missing_price")
			} else {
				amounts[id].Add(amounts[id], n)
				v.Amount = amountString(n, p.scale)
			}
			p.Ingredients = append(p.Ingredients, v)
		}
		if weights[id].Sign() == 0 && yield[id] != nil && yield[id].Sign() > 0 {
			return expenseError()
		}
		p.bulk[id] = c
	}
	if len(overrides) > 0 {
		return expenseError()
	}
	var energy *big.Rat
	if in.Energy != nil {
		energy = expense(*in.Energy)
	} else if in.KWh != nil && in.Tariff != nil {
		energy = times(expense(*in.KWh), expense(*in.Tariff))
	}
	work := labor(in.HourlyRate, in.ProductionMinutes)
	p.Energy = amountString(energy, p.scale)
	p.ProductionLabor = amountString(work, p.scale)
	food := apportion(amounts, p.scale)
	power := spread(energy, weights, p.scale)
	minutes := spread(work, weights, p.scale)
	for _, f := range run.Preparation.Flavors {
		id := f.RecipeID
		c := p.bulk[id]
		c.Amounts[0] = food[id]
		c.Amounts[1] = power[id]
		c.Amounts[2] = minutes[id]
		if power[id] == "" {
			p.missing(&c, "missing_energy")
		}
		if minutes[id] == "" {
			p.missing(&c, "missing_time")
		}
		p.bulk[id] = c
		row := models.FlavorExpense{RecipeID: id}
		if len(c.Issues) == 0 {
			total := sliceTotal(c)
			row.Cost = amountString(total, p.scale)
			if g := yield[id]; g != nil && g.Sign() > 0 {
				row.Per100G = amountString(ratio(times(total, ratN(100)), g), p.scale)
			}
		}
		p.Flavors = append(p.Flavors, row)
	}
	return nil
}

func (p *expensePlan) packaging(s CookingService, tx *gorm.DB, id uint, pack models.CookingPackingInput) error {
	in := p.input
	q, err := s.packagingQuote(tx, id, pack.Lines, pack.Packaging)
	if err != nil {
		return err
	}
	if pack.Packaging != nil && q.Quote != pack.Packaging.Quote && pack.Packaging.Quote != "" {
		return cookingConflict("stale_packaging", "Review packaging again")
	}
	if pack.Packaging == nil {
		q.Rows = nil
	}
	weights := map[uint]*big.Rat{}
	amounts := map[uint]*big.Rat{}
	missing := map[uint]bool{}
	for _, r := range q.Rows {
		addRat(weights, r.ProductID, ratN(r.Filled))
		if r.Cost == nil {
			missing[r.ProductID] = true
		} else {
			addRat(amounts, r.ProductID, expense(*r.Cost))
		}
	}
	work := labor(in.HourlyRate, in.PackingMinutes)
	p.PackingLabor = amountString(work, p.scale)
	costs := apportion(amounts, p.scale)
	n := 0
	assigned := ratN(0)
	automatic := len(in.ProductMinutes) == 0
	unknownWeights := false
	for _, l := range pack.Lines {
		if l.Quantity == 0 {
			continue
		}
		n++
		if automatic {
			if weights[l.ProductID] == nil {
				unknownWeights = true
			}
		} else {
			v, ok := in.ProductMinutes[l.ProductID]
			if !ok || !validExpense(&v) {
				return expenseError()
			}
			weights[l.ProductID] = expense(v)
			assigned.Add(assigned, weights[l.ProductID])
		}
	}
	if !automatic && (n != len(in.ProductMinutes) || in.PackingMinutes == nil || assigned.Cmp(expense(*in.PackingMinutes)) != 0) {
		return expenseError()
	}
	shares := spread(work, weights, p.scale)
	for _, l := range pack.Lines {
		if l.Quantity == 0 {
			continue
		}
		id := l.ProductID
		var c models.CostSlice
		if !in.Confirmed || automatic && n > 1 && work != nil && work.Sign() > 0 {
			p.addRate(&c)
		}
		row := models.ProductExpense{ProductID: id}
		c.Amounts[3] = costs[id]
		if missing[id] || costs[id] == "" {
			p.missing(&c, "missing_packaging")
		} else {
			row.Packaging = &c.Amounts[3]
		}
		if work != nil && work.Sign() == 0 {
			shares[id] = work.FloatString(p.scale)
		}
		if shares[id] == "" || unknownWeights && work != nil && work.Sign() != 0 {
			p.missing(&c, "missing_time")
		} else {
			c.Amounts[4] = shares[id]
			row.PackingLabor = &c.Amounts[4]
		}
		p.packed[id] = c
		p.Products = append(p.Products, row)
	}
	return nil
}

func (s CookingService) costPlan(tx *gorm.DB, run models.CookingRun, in *models.CookingCostInput, out []models.CookingComponent, packing *models.CookingPackingInput, save bool) (*expensePlan, error) {
	if save && in == nil {
		return nil, nil
	}
	if !ProductionProfitEnabled() {
		return nil, cookingConflict("cost_disabled", "Production profit is disabled")
	}
	if in == nil {
		in = &models.CookingCostInput{}
	}
	if !validRates(in.CostRates) || !validExpense(in.PackingMinutes) || !validExpense(in.ProductionMinutes) {
		return nil, expenseError()
	}
	if save {
		if _, e := s.packagingCurrency(tx, true); e != nil {
			return nil, e
		}
	}
	rates, e := s.costRates(tx)
	if e != nil {
		return nil, e
	}
	p := &expensePlan{input: *in, scale: moneyScale(rates.Currency), bulk: map[uint]models.CostSlice{}, packed: map[uint]models.CostSlice{}}
	p.CookingCostPreview = models.CookingCostPreview{Currency: rates.Currency, Coverage: "measured", Issues: []string{}, Ingredients: []models.CostIngredient{}, Products: []models.ProductExpense{}, Flavors: []models.FlavorExpense{}}
	p.input.Quote = ""
	if in.HourlyRate == nil {
		p.input.HourlyRate = rates.HourlyRate
	}
	if in.Energy == nil && in.KWh == nil {
		if in.Tariff == nil {
			p.input.Energy = rates.Energy
			p.input.Tariff = rates.Tariff
		}
		p.input.KWh = rates.KWh
		p.Devices = rates.Devices
	} else if in.KWh != nil && in.Tariff == nil {
		p.input.Tariff = rates.Tariff
	}
	if len(out) > 0 || packing == nil {
		if len(out) > 0 {
			if _, e := validateCookingOutput(run, out); e != nil {
				return nil, e
			}
		}
		p.defaultPower = in.Energy == nil && in.KWh == nil
		if e := p.food(tx, run, out); e != nil {
			return nil, e
		}
	}
	var lines []models.CookingPackingLineInput
	var sources []models.CookingStockUse
	var packaging *models.PackagingInput
	if packing != nil {
		lines, sources, packaging = packing.Lines, packing.Sources, packing.Packaging
		if e := p.packaging(s, tx, run.ID, *packing); e != nil {
			return nil, e
		}
	}
	p.Quote = hashCooking([]any{"cost-v1", s.WorkspaceID, run.ID, run.Version, p.input, p.CookingCostPreview, lines, sources, packaging, out})
	if save {
		if in.Quote != p.Quote {
			return nil, cookingConflict("stale_cost", "Review the updated production cost before saving")
		}
	}
	return p, nil
}

func (s CookingService) CostPreview(id uint, req models.CostPreviewRequest) (v models.CookingCostPreview, err error) {
	err = database.CostingTransaction(s.DB, true, func(tx *gorm.DB) error {
		var run models.CookingRun
		if e := tx.Where("workspace_id = ? AND id = ?", s.WorkspaceID, id).First(&run).Error; e != nil {
			return e
		}
		if run.State == "prepared" {
			run.OutputSources = req.OutputSources
		}
		pack := req.Packing
		if len(req.Lines) > 0 {
			pack = &req.CookingPackingInput
		}
		p, e := s.costPlan(tx, run, req.Cost, req.ActualUsableG, pack, false)
		if e != nil {
			return e
		}
		v = p.CookingCostPreview
		return nil
	})
	return
}
