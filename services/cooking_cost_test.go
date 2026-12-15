package services

import (
	"fmt"
	"math/big"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"mobile-backend-go/models"
)

func costFixture(t *testing.T) (CookingService, models.CookingRun) {
	t.Helper()
	t.Setenv("COOKING_ENABLED", "true")
	t.Setenv("PRODUCTION_PROFIT_ENABLED", "true")
	s, _ := cookingStoreFixture(t, false)
	r := storeRun(t, s)
	_, e := s.CostSettings(&models.CookingCostSettings{Currency: "RSD", CostRates: models.CostRates{HourlyRate: stringPtr("600"), Energy: stringPtr("120")}})
	if e != nil {
		t.Fatal(e)
	}
	return s, r
}

func pricedResult(t *testing.T, s CookingService, r models.CookingRun) models.CookingResultInput {
	t.Helper()
	costs := &models.CookingCostInput{CostRates: models.CostRates{Energy: stringPtr("0"), HourlyRate: stringPtr("600")}, ProductionMinutes: stringPtr("0"), Confirmed: true}
	req := models.CostPreviewRequest{CookingPackingInput: models.CookingPackingInput{Cost: costs, ActualUsableG: outputFixture()}}
	v, e := s.CostPreview(r.ID, req)
	if e != nil {
		t.Fatal(e)
	}
	seen := map[uint]bool{}
	for _, x := range v.Ingredients {
		price := "0"
		if !seen[x.RecipeID] {
			price = map[uint]string{1: "2190", 2: "660", 3: "340"}[x.RecipeID]
		}
		seen[x.RecipeID] = true
		costs.Overrides = append(costs.Overrides, models.IngredientOverride{Key: x.Key, Amount: &price})
	}
	v, e = s.CostPreview(r.ID, req)
	if e != nil || v.Coverage != "measured" {
		t.Fatal(v, e)
	}
	costs.Quote = v.Quote
	return models.CookingResultInput{Cost: costs, ActualUsableG: outputFixture(), Version: r.Version, StockVersion: r.StockVersion, OperationID: uuid.NewString()}
}

func issueOrder(t *testing.T, s CookingService, id uint, status string) {
	t.Helper()
	err := CookingOrderTransaction(s.DB, s.WorkspaceID, func(tx *gorm.DB) error {
		if e := tx.Model(&models.Order{}).Where("workspace_id = ? AND id = ?", s.WorkspaceID, id).Update("status", status).Error; e != nil {
			return e
		}
		return SyncCookingOrder(tx, s.WorkspaceID, s.UserID, id, status, false)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestProductionCostMixedLotsIssueAndReopen(t *testing.T) {
	s, r := costFixture(t)
	input := pricedResult(t, s, r)
	body, e := s.Results(r.ID, input)
	r = decodeStoreRun(t, body, e)
	// Add 120 g of an earlier batch at 2 per gram to the 3 per gram batch.
	prior := models.CookingStockLot{WorkspaceID: s.WorkspaceID, RunID: r.ID, Kind: "bulk", RecipeID: 1, Unit: "g", Quantity: "120", Reserved: "0"}
	if e = s.DB.Create(&prior).Error; e != nil {
		t.Fatal(e)
	}
	old := models.CookingCostEntry{WorkspaceID: s.WorkspaceID, Version: 1, EventKey: "prior", Kind: "origin", LotID: prior.ID, Currency: "RSD", Quantity: "120", Cost: models.CostSlice{Amounts: [5]string{"240"}}}
	if e = s.DB.Create(&old).Error; e != nil {
		t.Fatal(e)
	}
	var bulk []models.CookingStockLot
	if e = s.DB.Where("kind = ?", "bulk").Order("id").Find(&bulk).Error; e != nil {
		t.Fatal(e)
	}
	m, e := s.SaveMaterial(models.PackagingMaterial{Name: "Small", UnitCost: stringPtr("10"), Currency: "RSD"})
	if e != nil {
		t.Fatal(e)
	}
	p := models.CookingPackingInput{Version: r.Version, StockVersion: r.StockVersion, OperationID: uuid.NewString(),
		Lines:     []models.CookingPackingLineInput{{ProductID: 101, Quantity: 4}, {ProductID: 102, Quantity: 2}, {ProductID: 104, Quantity: 2}},
		Packaging: &models.PackagingInput{Rows: []models.PackagingRow{{ProductID: 101, MaterialID: m.ID, Filled: 4}, {ProductID: 102, MaterialID: m.ID, Filled: 2}, {ProductID: 104, MaterialID: m.ID, Filled: 6, Half: true}}},
		Cost:      &models.CookingCostInput{Confirmed: true, PackingMinutes: stringPtr("12"), ProductMinutes: map[uint]string{101: "4", 102: "2", 104: "6"}}}
	for _, lot := range bulk {
		grams := map[uint]string{1: "380", 2: "300", 3: "100"}[lot.RecipeID]
		if lot.ID == prior.ID {
			grams = "120"
		}
		p.Sources = append(p.Sources, models.CookingStockUse{LotID: lot.ID, Quantity: grams})
	}
	q, e := s.PackingPreview(r.ID, p)
	if e != nil {
		t.Fatal(e)
	}
	p.Packaging.Quote = q.Packaging.Quote
	preview, e := s.CostPreview(r.ID, models.CostPreviewRequest{CookingPackingInput: p})
	if e != nil {
		t.Fatal(e)
	}
	p.Cost.Quote = preview.Quote
	body, e = s.Pack(r.ID, p)
	if e != nil {
		t.Fatal(e)
	}
	if again, e := s.Pack(r.ID, p); e != nil || !equalCookingJSON(again, body) {
		t.Fatal("replay changed", e)
	}
	// Weighted recipe 1 is 1380/500. Recipe 2 costs 2/g and recipe 3 costs 1/g.
	for id, want := range map[uint]string{104: "1624.00", 106: "666.00"} {
		v, e := s.OrderProfit(id)
		if e != nil || v.Earned || v.Cost == nil || *v.Cost != want {
			t.Fatalf("preview %+v known=%s err=%v", v, v.KnownCost, e)
		}
		for _, status := range []string{"finished", "finished", "ready", "finished"} {
			issueOrder(t, s, id, status)
			v, e = s.OrderProfit(id)
			if e != nil || v.Earned != (status == "finished") || v.Cost == nil || *v.Cost != want {
				t.Fatal(v, e)
			}
		}
	}
	report, e := s.ProfitReport()
	if e != nil || report.Measured.Count != 2 || *report.Combined.Cost != "2290.00" {
		t.Fatal(report, e)
	}
	m.UnitCost = stringPtr("30")
	if _, e = s.SaveMaterial(m); e != nil {
		t.Fatal(e)
	}
	report, e = s.ProfitReport()
	if e != nil || *report.Combined.Cost != "2290.00" {
		t.Fatal(report, e)
	}
	issueOrder(t, s, 105, "finished")
	report, e = s.ProfitReport()
	if e != nil || report.Incomplete.Count != 1 || report.Incomplete.Profit != nil || report.Combined.Count != 2 {
		t.Fatal(report, e)
	}
	if _, e = s.Adjust(models.CookingAdjustmentInput{Kind: "waste", Reason: "QA", OperationID: uuid.NewString(), StockVersion: currentStock(t, s), LotID: bulk[0].ID, Quantity: "10"}); e != nil {
		t.Fatal(e)
	}
	report, e = s.ProfitReport()
	if e != nil || report.Losses != "30.00" {
		t.Fatal(report, e)
	}
	other := s
	other.WorkspaceID = 42
	if _, e = other.OrderProfit(104); e == nil {
		t.Fatal("foreign read")
	}
}

func currentStock(t *testing.T, s CookingService) uint {
	t.Helper()
	v, e := s.Stock()
	if e != nil {
		t.Fatal(e)
	}
	return v.Version
}

func TestProductionCostMissingZeroStaleAndCurrency(t *testing.T) {
	s, r := costFixture(t)
	pre, e := s.CostPreview(r.ID, models.CostPreviewRequest{})
	if e != nil || pre.Coverage != "incomplete" || pre.Ingredients[0].Amount != nil {
		t.Fatal(pre, e)
	}
	for i, d := range []int{-1, 1} {
		p := models.Price{WorkspaceID: &s.WorkspaceID, UserID: s.UserID, IngredientID: pre.Ingredients[0].IngredientID, Unit: "kg", Price: float64(600 + i), Quantity: 1, Date: r.Date.Add(time.Duration(d) * 24 * time.Hour)}
		if e = s.DB.Create(&p).Error; e != nil {
			t.Fatal(e)
		}
	}
	pre, e = s.CostPreview(r.ID, models.CostPreviewRequest{})
	if e != nil || pre.Ingredients[0].Amount == nil || *pre.Ingredients[0].Amount != "900.00" {
		t.Fatal(pre, e)
	}
	in := pricedResult(t, s, r)
	in.Cost.ProductionMinutes = stringPtr("1")
	if _, e = s.Results(r.ID, in); e == nil {
		t.Fatal("stale cost accepted")
	}
	var count int64
	for _, model := range []any{&models.CookingCostEntry{}, &models.CookingStockLot{}} {
		if err := s.DB.Model(model).Count(&count).Error; err != nil || count != 0 {
			t.Fatal("failed quote left records", err)
		}
	}
	if _, e = s.CostSettings(&models.CookingCostSettings{Currency: "EUR"}); e == nil {
		t.Fatal("stale currency accepted")
	}
	if _, e = s.CostSettings(&models.CookingCostSettings{Currency: "RSD", CostRates: models.CostRates{Energy: stringPtr("-1")}}); e == nil {
		t.Fatal("negative accepted")
	}
	if err := s.DB.Model(&models.Workspace{}).Where("id = ?", s.WorkspaceID).Update("currency", "EUR").Error; err != nil {
		t.Fatal(err)
	}
	settings, e := s.CostSettings(nil)
	if e != nil || settings.Energy != nil || settings.Currency != "EUR" {
		t.Fatal(settings, e)
	}
}

func TestProductionCostLargestRemainder(t *testing.T) {
	for _, n := range []int{1, 2, 3, 17, 100} {
		parts := spread(ratN(n), map[uint]*big.Rat{2: ratN(1), 1: ratN(1), 3: ratN(1)}, 2)
		sum := ratN(0)
		for _, v := range parts {
			sum.Add(sum, expense(v))
		}
		if sum.Cmp(ratN(n)) != 0 || parts[1] < parts[3] {
			t.Fatal(fmt.Sprint(parts))
		}
	}
}

func TestProductionCostTwoCustomersAndStock(t *testing.T) {
	for _, spoiled := range []int{0, 1} {
		t.Run(fmt.Sprint("spoiled_", spoiled), func(t *testing.T) {
			s, r := costFixture(t)
			// A controlled frozen plan. One flavour supplies 650 g, four more make 50 g each,
			// and 50 g extra from the first flavour stays in stock.
			must := func(e error) {
				t.Helper()
				if e != nil {
					t.Fatal(e)
				}
			}
			r.Plan.OrderLines = []models.CookingOrderLine{{OrderID: 104, OrderItemID: 1, ProductID: 101, Quantity: 6}, {OrderID: 106, OrderItemID: 5, ProductID: 104, Quantity: 1}}
			must(s.DB.Delete(&models.OrderItem{}, 2).Error)
			reference := 400.0
			snap := NewCostSnapshot("manual", 275, nil)
			snap.ReferencePrice = &reference
			snap.ReferenceCurrency = "RSD"
			must(s.DB.Model(&models.OrderItem{}).Where("id = ?", 1).Select("Quantity", "Price", "Cost_price", "CostSnapshot").Updates(&models.OrderItem{Quantity: 6, Price: 350, Cost_price: 275, CostSnapshot: snap}).Error)
			must(s.DB.Model(&models.OrderItem{}).Where("id = ?", 5).Updates(map[string]any{"quantity": 1, "price": 1000}).Error)
			prep := models.CookingPreparation{PreparedMeatG: "3000", AllocatedMeatG: "3000"}
			outputs := []models.CookingComponent{}
			set := models.CookingProductSnapshot{ID: 104, Name: "Tasting", NetWeightG: "250"}
			costs := &models.CookingCostInput{Confirmed: true, ProductionMinutes: stringPtr("60"), PackingMinutes: stringPtr("11"), ProductMinutes: map[uint]string{101: "6", 104: "5"}, CostRates: models.CostRates{KWh: stringPtr("6"), Tariff: stringPtr("20")}}
			for id := uint(1); id <= 5; id++ {
				meat, grams, amount := "166.667", "50", "110"
				if id == 1 {
					meat, grams, amount = "2333.332", "700", "1540"
				}
				row := models.CookingIngredientAmount{IngredientID: 1, RecipeIngredientID: 1, Unit: "g", Name: "Main", Type: "base"}
				prep.Flavors = append(prep.Flavors, models.CookingPreparedFlavor{RecipeID: id, ActualMeatG: meat, RecipeSnapshot: models.CookingRecipeSnapshot{ID: id, BaseRecipeIngredientID: 1, Ingredients: []models.CookingIngredientAmount{row}}})
				outputs = append(outputs, models.CookingComponent{RecipeID: id, QuantityG: grams})
				set.Components = append(set.Components, models.CookingComponent{RecipeID: id, QuantityG: "50"})
				costs.Overrides = append(costs.Overrides, models.IngredientOverride{Key: fmt.Sprintf("%d/1/0", id), Amount: stringPtr(amount)})
			}
			r.Preparation = &prep
			r.Plan.Products = []models.CookingProductSnapshot{{ID: 101, Name: "Classic", NetWeightG: "100", Components: []models.CookingComponent{{RecipeID: 1, QuantityG: "100"}}}, set}
			must(s.DB.Model(&r).Select("Preparation", "Plan").Updates(&r).Error)
			a, e := s.SaveMaterial(models.PackagingMaterial{Name: "Small", Currency: "RSD", UnitCost: stringPtr("10")})
			must(e)
			b, e := s.SaveMaterial(models.PackagingMaterial{Name: "Large", Currency: "RSD", UnitCost: stringPtr("12")})
			must(e)
			pack := &models.CookingPackingInput{Lines: []models.CookingPackingLineInput{{ProductID: 101, Quantity: 6}, {ProductID: 104, Quantity: 1}}, Packaging: &models.PackagingInput{Rows: []models.PackagingRow{{ProductID: 101, MaterialID: a.ID, Filled: 6}, {ProductID: 104, MaterialID: b.ID, Filled: 5, Half: true, Spoiled: spoiled}}}}
			q, e := s.packagingQuote(s.DB, r.ID, pack.Lines, pack.Packaging)
			must(e)
			pack.Packaging.Quote = q.Quote
			v, e := s.CostPreview(r.ID, models.CostPreviewRequest{CookingPackingInput: models.CookingPackingInput{ActualUsableG: outputs, Cost: costs}, Packing: pack})
			must(e)
			costs.Quote = v.Quote
			in := models.CookingResultInput{Cost: costs, OperationID: uuid.NewString(), Version: r.Version, StockVersion: r.StockVersion, ActualUsableG: outputs, Packing: pack}
			_, e = s.Results(r.ID, in)
			must(e)
			_, e = s.Results(r.ID, in)
			must(e)
			order, e := s.OrderProfit(104)
			must(e)
			if order.Earned || order.Profit == nil || *order.Profit != "180.00" || *order.Discount != "300.00" || *order.Variance != "-270.00" || *order.BeforeLabor != "640.00" {
				t.Fatal(order)
			}
			issueOrder(t, s, 104, "finished")
			issueOrder(t, s, 106, "finished")
			report, e := s.ProfitReport()
			must(e)
			want := fmt.Sprintf("%d.00", 350-6*spoiled)
			if report.Measured.Count != 2 || *report.Combined.Profit != want || report.Combined.Revenue != "3100.00" {
				t.Fatalf("got %s, want %s, %+v", *report.Combined.Profit, want, report)
			}
			var lot models.CookingStockLot
			must(s.DB.Where("kind = ? AND recipe_id = ?", "bulk", 1).First(&lot).Error)
			if expense(lot.Quantity).Cmp(ratN(50)) != 0 {
				t.Fatal(lot)
			}
			_, e = s.Adjust(models.CookingAdjustmentInput{Kind: "waste", Reason: "Measure carried cost", OperationID: uuid.NewString(), StockVersion: currentStock(t, s), LotID: lot.ID, Quantity: "50"})
			must(e)
			report, e = s.ProfitReport()
			must(e)
			if report.Losses != "150.00" || *report.Combined.Profit != want {
				t.Fatal(report.Losses, *report.Combined.Profit)
			}
		})
	}
}

func TestProductionCostRateAndZeroYield(t *testing.T) {
	s, r := costFixture(t)
	v := pricedResult(t, s, r)
	v.Cost.Energy = nil
	v.ActualUsableG[0].QuantityG = "0"
	q, e := s.CostPreview(r.ID, models.CostPreviewRequest{CookingPackingInput: models.CookingPackingInput{Cost: v.Cost, ActualUsableG: v.ActualUsableG}})
	if e != nil || q.Coverage != "rate_based" || q.Flavors[0].Per100G != nil {
		t.Fatal(e, q)
	}
	v.Cost.Quote = q.Quote
	if _, e = s.Results(r.ID, v); e != nil {
		t.Fatal(e)
	}
	report, e := s.ProfitReport()
	if e != nil || report.Losses != "2252.07" {
		t.Fatal(report, e)
	}
}

func TestProductionCostConservation(t *testing.T) {
	for scale := 0; scale <= 4; scale++ {
		for n := 1; n < 40; n++ {
			var c models.CostSlice
			for k := range c.Amounts {
				c.Amounts[k] = ratio(ratN((k+n*3)%17), ratN(7)).FloatString(scale)
			}
			weights := map[uint]*big.Rat{0: ratN(n % 5), 1: ratN(1), 2: ratN(n), 3: ratN(n + 1), 4: ratN(7)}
			target := spread(sliceTotal(c), weights, scale)
			parts := splitCost(c, weights, scale)
			var check models.CostSlice
			for id, part := range parts {
				if sliceTotal(part).FloatString(scale) != target[id] {
					t.Fatalf("product %d lost value", id)
				}
				for _, v := range part.Amounts {
					if expense(v).Sign() < 0 {
						t.Fatal("negative share")
					}
				}
				combine(&check, part, scale, false)
			}
			if check.Amounts != c.Amounts {
				t.Fatal("component totals changed", check, c)
			}
		}
	}
}

func TestProductionCostUnpaidZeroAndUnknown(t *testing.T) {
	g := profitGraph{currency: "RSD", scale: 2, allocations: map[uint][]models.CookingStockAllocation{1: {{ID: 7, OrderID: 1, OrderItemID: 2, LotID: 3, Quantity: "1", State: "consumed"}}}, lots: map[uint]models.CookingStockLot{3: {ID: 3, ProductID: 4, Quantity: "0"}}, debits: map[uint]models.CookingCostEntry{7: {Version: 1, LotID: 3, Currency: "RSD", Cost: models.CostSlice{Amounts: [5]string{"12"}}}}}
	o := models.Order{ID: 1, Status: "finished", Items: []models.OrderItem{{ID: 2, ProductID: 4, Quantity: 1}}}
	v := g.order(o)
	if v.MarginPercent != nil || v.Discount != nil || v.Profit == nil || *v.Profit != "-12.00" || !v.Earned {
		t.Fatal(v)
	}
	o.Status = "ready"
	if g.order(o).Earned {
		t.Fatal("ready sale included")
	}
	o.Items[0].ProductID = 42
	if v = g.order(o); v.Coverage != "incomplete" || v.Profit != nil || v.UncoveredUnits != 1 {
		t.Fatal(v)
	}
	o.Items[0].ProductID = 4
	g.currency = "EUR"
	if v = g.order(o); v.Cost != nil || v.KnownCost != "0.00" {
		t.Fatal(v)
	}
}

func TestProductionDeviceRatesAndPreparationQuote(t *testing.T) {
	s, r := costFixture(t)
	defaults := models.CookingCostSettings{Currency: "RSD", CostRates: models.CostRates{HourlyRate: stringPtr("600"), Tariff: stringPtr("20")}, Devices: []models.EnergyDevice{{Name: "Dryer", Count: 2, Watts: "500", Hours: "5"}, {Name: "Freezer", Count: 1, Watts: "200", Hours: "5"}}}
	if _, e := s.CostSettings(&defaults); e != nil {
		t.Fatal(e)
	}
	read, e := s.CostSettings(nil)
	if e != nil || read.KWh == nil || *read.KWh != "6.0000" || len(read.Devices) != 2 {
		t.Fatal(read, e)
	}
	input := models.CookingPreparationInput{RunID: &r.ID, Version: r.Version, OperationID: uuid.NewString(), PreparedMeatG: r.Preparation.PreparedMeatG, SourceSignature: r.SourceSignature, Cost: &models.CookingCostInput{ProductionMinutes: stringPtr("60")}}
	for _, f := range r.Preparation.Flavors {
		input.Flavors = append(input.Flavors, models.CookingPreparationFlavorInput{RecipeID: f.RecipeID, ActualMeatG: f.ActualMeatG})
	}
	preview, e := s.PreparationPreview(input)
	if e != nil || preview.CostPreview == nil || *preview.CostPreview.Energy != "120.00" {
		t.Fatal(preview, e)
	}
	input.Cost.Quote = preview.CostPreview.Quote
	defaults.Devices[0].Count = 1
	if _, e = s.CostSettings(&defaults); e != nil {
		t.Fatal(e)
	}
	if _, e = s.Prepare(r.ID, input); e == nil {
		t.Fatal("stale equipment quote saved")
	}
	preview, e = s.PreparationPreview(input)
	if e != nil || *preview.CostPreview.Energy != "70.00" {
		t.Fatal(preview, e)
	}
	input.Cost.Quote = preview.CostPreview.Quote
	body, e := s.Prepare(r.ID, input)
	saved := decodeStoreRun(t, body, e)
	if saved.Preparation.CostPreview == nil || saved.Preparation.CostPreview.Quote != input.Cost.Quote {
		t.Fatal("missing preparation review")
	}
	defaults.Energy = stringPtr("70")
	if _, e = s.CostSettings(&defaults); e == nil {
		t.Fatal("duplicate energy modes accepted")
	}
	if _, e = s.CostSettings(&models.CookingCostSettings{Currency: "RSD", CostRates: models.CostRates{Energy: stringPtr("0")}}); e != nil {
		t.Fatal(e)
	}
	read, e = s.CostSettings(nil)
	if e != nil || len(read.Devices) > 0 || read.KWh != nil || *read.Energy != "0" {
		t.Fatal(read, e)
	}
}

func TestProductionYieldAndOverpackingRollback(t *testing.T) {
	s, r := costFixture(t)
	input := pricedResult(t, s, r)
	input.ActualUsableG[0].QuantityG = "750"
	input.Cost.Overrides[0].Amount = stringPtr("2700")
	pack := &models.CookingPackingInput{Lines: []models.CookingPackingLineInput{{ProductID: 101, Quantity: 9}}}
	input.Packing = pack
	review, e := s.CostPreview(r.ID, models.CostPreviewRequest{CookingPackingInput: models.CookingPackingInput{Cost: input.Cost, ActualUsableG: input.ActualUsableG}, Packing: pack})
	if e != nil || review.Flavors[0].Per100G == nil || *review.Flavors[0].Per100G != "360.00" {
		t.Fatal(review, e)
	}
	input.Cost.Quote = review.Quote
	if _, e = s.Results(r.ID, input); e == nil {
		t.Fatal("overpacking accepted")
	}
	var n int64
	if err := s.DB.Model(&models.CookingCostEntry{}).Count(&n).Error; err != nil || n != 0 {
		t.Fatal("failed output left expenses", err, n)
	}
}

func TestProductionConcurrentIssue(t *testing.T) {
	t.Setenv("COOKING_ENABLED", "true")
	t.Setenv("PRODUCTION_PROFIT_ENABLED", "true")
	s, _ := cookingStoreFixture(t, true)
	r := storeRun(t, s)
	in := pricedResult(t, s, r)
	m, e := s.SaveMaterial(models.PackagingMaterial{Name: "Bag", Currency: "RSD", UnitCost: stringPtr("10")})
	if e != nil {
		t.Fatal(e)
	}
	in.Cost.HourlyRate = stringPtr("600")
	in.Cost.PackingMinutes = stringPtr("0")
	in.Packing = &models.CookingPackingInput{Lines: []models.CookingPackingLineInput{{ProductID: 104, Quantity: 2}}, Packaging: &models.PackagingInput{Rows: []models.PackagingRow{{ProductID: 104, MaterialID: m.ID, Filled: 2}}}}
	q, e := s.packagingQuote(s.DB, r.ID, in.Packing.Lines, in.Packing.Packaging)
	if e != nil {
		t.Fatal(e)
	}
	in.Packing.Packaging.Quote = q.Quote
	v, e := s.CostPreview(r.ID, models.CostPreviewRequest{CookingPackingInput: models.CookingPackingInput{Cost: in.Cost, ActualUsableG: in.ActualUsableG}, Packing: in.Packing})
	if e != nil {
		t.Fatal(e)
	}
	in.Cost.Quote = v.Quote
	if _, e = s.Results(r.ID, in); e != nil {
		t.Fatal(e)
	}
	start := make(chan struct{})
	results := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() {
			<-start
			results <- CookingOrderTransaction(s.DB, s.WorkspaceID, func(tx *gorm.DB) error {
				if err := tx.Model(&models.Order{}).Where("workspace_id = ? AND id = ?", s.WorkspaceID, 106).Update("status", "finished").Error; err != nil {
					return err
				}
				return SyncCookingOrder(tx, s.WorkspaceID, s.UserID, 106, "finished", false)
			})
		}()
	}
	close(start)
	a, b := <-results, <-results
	if a != nil || b != nil {
		t.Fatal(a, b)
	}
	var count int64
	if e := s.DB.Model(&models.CookingCostEntry{}).Where("kind = ?", "issue").Count(&count).Error; e != nil || count != 1 {
		t.Fatal(count, e)
	}
	report, e := s.ProfitReport()
	if e != nil || report.Combined.Count != 1 || *report.Combined.Cost != "620.00" {
		t.Fatal(report, e)
	}
}
