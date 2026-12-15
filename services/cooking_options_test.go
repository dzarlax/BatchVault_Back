package services

import (
	"errors"
	"testing"

	"mobile-backend-go/models"
)

func TestCookingStockOptions(t *testing.T) {
	s, _ := cookingStoreFixture(t, false)
	pack := addCookingOpeningLot(t, s, 0, 101, "6")
	bulk := addCookingOpeningLot(t, s, 1, 0, "500")
	if err := s.DB.Model(&models.Product{}).Where("id = ?", 101).Updates(map[string]any{"configuration_version": pack.ConfigurationVersion + 1, "price": 123}).Error; err != nil {
		t.Fatal(err)
	}
	in := models.CookingPlanInput{OrderIDs: []uint{104}}
	check := func(a, b string) {
		t.Helper()
		p, err := s.Plan(in)
		if err != nil {
			t.Fatal(err)
		}
		m := map[uint]string{}
		for _, o := range p.StockOptions {
			m[o.LotID] = o.MaxQuantity
		}
		if m[pack.ID] != a || m[bulk.ID] != b {
			t.Fatalf("options %v, want %s and %s", m, a, b)
		}
	}
	check("4.000", "400.000")
	in.StockUses = []models.CookingStockUse{{LotID: bulk.ID, Quantity: "150.125"}, {LotID: pack.ID, Quantity: "2"}}
	check("2.000", "200.000")
	body, err := s.Create(quotedDraft(t, s, in))
	run := cookingRunFromResult(t, body, err)
	in.RunID = &run.ID
	check("2.000", "200.000")
	in.StockUses = nil
	check("4.000", "400.000")
	next := quotedDraft(t, s, in)
	next.Version = run.Version
	body, err = s.Replan(run.ID, next)
	saved := cookingRunFromResult(t, body, err)
	if cookingFlavorAmount(t, saved.Plan, 1) != "400.000" {
		t.Fatal("incorrect demand after removal")
	}
	stock, err := s.Stock()
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range stock.Lots {
		if l.Reserved != "0.000" && l.Reserved != "0" {
			t.Fatal(l)
		}
	}
}

func TestCookingPackComposition(t *testing.T) {
	spec := models.CookingProductSnapshot{ID: 7, NetWeightG: "100", ConfigurationVersion: 5, Components: []models.CookingComponent{
		{RecipeID: 1, QuantityG: "60"}, {RecipeID: 2, QuantityG: "40"},
	}}
	lot := models.CookingStockLot{ProductID: 7, Kind: "packaged", Unit: "pcs", ConfigurationVersion: 2,
		Composition: []models.CookingComponent{{RecipeID: 2, QuantityG: "40.000"}, {RecipeID: 1, QuantityG: "10.125"}, {RecipeID: 1, QuantityG: "49.875"}}}
	if !matchesPack(lot, spec) {
		t.Fatal("equivalent split weights rejected")
	}
	changed := spec
	changed.NetWeightG = "105"
	if matchesPack(lot, changed) {
		t.Fatal("inconsistent declared weight accepted")
	}
	other := lot
	other.ProductID++
	if matchesPack(other, spec) {
		t.Fatal("another product accepted")
	}
	for _, parts := range [][]models.CookingComponent{
		nil, {{RecipeID: 1, QuantityG: "100"}},
		{{RecipeID: 1, QuantityG: "50"}, {RecipeID: 2, QuantityG: "50"}},
		{{RecipeID: 3, QuantityG: "60"}, {RecipeID: 2, QuantityG: "40"}},
		{{RecipeID: 1, QuantityG: "60.001"}, {RecipeID: 2, QuantityG: "40"}},
		{{RecipeID: 1, QuantityG: "60"}, {RecipeID: 2, QuantityG: "invalid"}},
	} {
		lot.Composition = parts
		if matchesPack(lot, spec) {
			t.Fatalf("invalid composition accepted %v", parts)
		}
	}
}

func TestCookingStockOptionsRejectInvalidUse(t *testing.T) {
	s, _ := cookingStoreFixture(t, false)
	pack := addCookingOpeningLot(t, s, 0, 101, "5")
	in := models.CookingPlanInput{OrderIDs: []uint{104}, Extras: []models.CookingExtraInput{{RecipeID: 1, FinishedG: "100"}}}
	for _, qty := range []string{"0.5", "5", "0", "-1"} {
		in.StockUses = []models.CookingStockUse{{LotID: pack.ID, Quantity: qty}}
		if _, err := s.Plan(in); err == nil {
			t.Fatalf("accepted %s packs", qty)
		}
	}
	in.StockUses = []models.CookingStockUse{{LotID: pack.ID, Quantity: "1"}, {LotID: pack.ID, Quantity: "1"}}
	if _, err := s.Plan(in); err == nil {
		t.Fatal("duplicate lot accepted")
	}
	in.StockUses = in.StockUses[:1]
	old := quotedDraft(t, s, in)
	if err := s.DB.Model(&models.Package{}).Where("id = (?)", s.DB.Model(&models.Product{}).Select("package_id").Where("id = ?", 101)).Update("net_weight_g", "150").Error; err != nil {
		t.Fatal(err)
	}
	if _, err := s.Create(old); err == nil {
		t.Fatal("saved a package after a weight change")
	}
	in.StockUses = nil
	p, err := s.Plan(in)
	if err != nil || len(p.StockOptions) != 1 || p.StockOptions[0].Reason != "incompatible_composition" || p.StockOptions[0].MaxQuantity != "0.000" {
		t.Fatalf("unexpected options %+v %v", p.StockOptions, err)
	}
}

func TestCookingPostgresLastPackage(t *testing.T) {
	s, _ := cookingStoreFixture(t, true)
	pack := addCookingOpeningLot(t, s, 0, 101, "1")
	input := models.CookingPlanInput{StockUses: []models.CookingStockUse{{LotID: pack.ID, Quantity: "1"}}}
	type result struct {
		req models.CookingCreateInput
		err error
	}
	results := make(chan result, 2)
	start := make(chan struct{})
	for _, order := range []uint{104, 105} {
		input.OrderIDs = []uint{order}
		req := quotedDraft(t, s, input)
		go func() { <-start; _, err := s.Create(req); results <- result{req, err} }()
	}
	close(start)
	a, b := <-results, <-results
	if a.err != nil {
		a, b = b, a
	}
	var conflict *CookingConflict
	if a.err != nil || !errors.As(b.err, &conflict) || conflict.Code != "stale_version" {
		t.Fatalf("expected one success and one conflict, got %v and %v", a.err, b.err)
	}
	if _, err := s.Create(a.req); err != nil {
		t.Fatal(err)
	}
	other, err := s.Plan(models.CookingPlanInput{OrderIDs: b.req.OrderIDs})
	if err != nil || len(other.StockOptions) != 0 {
		t.Fatalf("package available twice %v %v", other.StockOptions, err)
	}
	var rows []models.CookingStockAllocation
	if err := s.DB.Where("lot_id = ? AND state = ?", pack.ID, "held").Find(&rows).Error; err != nil || len(rows) != 1 {
		t.Fatalf("expected one reservation, got %v %v", rows, err)
	}
}

func TestCookingStockOptionsRoundOnce(t *testing.T) {
	s, _ := cookingStoreFixture(t, false)
	if err := s.DB.Model(&models.Recipe{}).Where("id = ?", 1).Update("planned_yield_g", "300").Error; err != nil {
		t.Fatal(err)
	}
	lot := addCookingOpeningLot(t, s, 1, 0, "100")
	p, err := s.Plan(models.CookingPlanInput{Extras: []models.CookingExtraInput{{RecipeID: 1, FinishedG: "350"}}, StockUses: []models.CookingStockUse{{LotID: lot.ID, Quantity: "100"}}})
	if err != nil {
		t.Fatal(err)
	}
	f := p.Plan.Flavors[0]
	if f.RecipeID != 1 || f.SuggestedMeatG == nil || *f.SuggestedMeatG != "833.333" {
		t.Fatalf("unexpected suggestion %+v", f)
	}
}
