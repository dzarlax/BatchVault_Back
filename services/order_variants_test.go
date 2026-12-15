package services

import (
	"github.com/google/uuid"
	"mobile-backend-go/models"
	"testing"
)

func TestVariantStockAndPacking(t *testing.T) {
	s, _ := cookingStoreFixture(t, false)
	var product models.Product
	if err := s.DB.First(&product, 104).Error; err != nil {
		t.Fatal(err)
	}
	cfg := &models.OrderConfiguration{Version: 1, Note: "Mild", Portions: []models.OrderPortion{{RecipeID: 1, Grams: "50", Count: 2}, {RecipeID: 3, Grams: "50", Count: 1}}}
	item := models.OrderItem{ID: 6, OrderID: 106, ProductID: 104, Quantity: 1, Price: 1000, Configuration: cfg, CostSnapshot: &models.CostSnapshot{Provenance: &models.CostProvenance{Package: models.CostProvenancePackage{ID: product.PackageID}}}}
	if e := s.DB.Omit("Order", "Product").Create(&item).Error; e != nil {
		t.Fatal(e)
	}
	run := storeRun(t, s)
	id, key := physicalVariant(product.ID, product.PackageID, cfg)
	var variant, standard models.CookingProductSnapshot
	for _, p := range run.Plan.Products {
		if p.ID == id {
			variant = p
		}
		if p.ID == 104 {
			standard = p
		}
	}
	if variant.PhysicalKey != key || len(variant.Components) != 2 || len(standard.Components) != 3 {
		t.Fatalf("lost variants %+v", run.Plan.Products)
	}
	if run.Plan.Flavors[1].TargetFinishedG != "300.000" {
		t.Fatal("extra hot flavour")
	}
	material, err := s.SaveMaterial(models.PackagingMaterial{Name: "Large", UnitCost: stringPtr("12"), Currency: "RSD"})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.SavePackagingDefaults(104, []models.PackagingDefault{{MaterialID: material.ID, Half: true, Count: 3}}); err != nil {
		t.Fatal(err)
	}
	lines := []models.CookingPackingLineInput{{ProductID: id, Quantity: 1}, {ProductID: 104, Quantity: 1}}
	quote, e := s.PackingPreview(run.ID, models.CookingPackingInput{Lines: lines, ActualUsableG: outputFixture()})
	if e != nil || quote.Packaging.Filled != 6 || *quote.Packaging.Total != "36.00" {
		t.Fatalf("quote %+v %v", quote.Packaging, e)
	}
	packing := &models.PackagingInput{Quote: quote.Packaging.Quote}
	for _, r := range quote.Packaging.Rows {
		packing.Rows = append(packing.Rows, r.PackagingRow)
	}
	body, e := s.Results(run.ID, models.CookingResultInput{Version: run.Version, StockVersion: run.StockVersion, OperationID: uuid.NewString(), ActualUsableG: outputFixture(), Packing: &models.CookingPackingInput{Lines: lines, Packaging: packing}})
	decodeStoreRun(t, body, e)
	var allocations []models.CookingStockAllocation
	if e := s.DB.Where("kind = ?", "order").Find(&allocations).Error; e != nil || len(allocations) != 2 {
		t.Fatalf("reservations %+v %v", allocations, e)
	}
	for _, a := range allocations {
		var l models.CookingStockLot
		if e := s.DB.First(&l, a.LotID).Error; e != nil {
			t.Fatal(e)
		}
		if matchesPack(l, variant) != (a.OrderItemID == item.ID) || matchesPack(l, standard) == (a.OrderItemID == item.ID) {
			t.Fatalf("wrong lot %+v for %+v", l, a)
		}
	}
}

func TestReadyAndShopping(t *testing.T) {
	s, _ := cookingStoreFixture(t, false)
	if err := s.DB.Model(&models.Order{}).Where("id = ?", 104).Update("status", "ready").Error; err != nil {
		t.Fatal(err)
	}
	req := models.CookingPlanInput{OrderIDs: []uint{104}}
	if _, e := s.Plan(req); e == nil {
		t.Fatal("ready order needs confirmation")
	}
	req.IncludeReady = true
	preview, e := s.Plan(req)
	if e != nil {
		t.Fatal(e)
	}
	fs := preview.Plan.Flavors
	if len(preview.Plan.ShoppingList) != 2 {
		t.Fatal(preview.Plan)
	}
	for i := range fs {
		fs[i].RecipeSnapshot.PlannedYieldG = stringPtr("300")
		fs[i].RecipeSnapshot.Ingredients[0].IngredientID = 1
	}
	fs[0].TargetFinishedG = "600"
	fs[1].TargetFinishedG = "300"
	list, e := shoppingList(fs)
	if e != nil || len(list) != 1 || list[0].QuantityG != "3000.000" {
		t.Fatalf("%+v %v", list, e)
	}
}

func TestVariantKilogramHandoverProfit(t *testing.T) {
	s, r := costFixture(t)
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	cfg := &models.OrderConfiguration{Version: 1, Portions: []models.OrderPortion{{RecipeID: 1, Grams: "200", Count: 5}}}
	id, key := physicalVariant(101, 1, cfg)
	snap := NewCostSnapshot("manual", 2750, nil)
	ref := 4000.0
	snap.ReferencePrice = &ref
	snap.ReferenceCurrency = "RSD"
	snap.Provenance = &models.CostProvenance{Package: models.CostProvenancePackage{ID: 1}}
	must(s.DB.Delete(&models.OrderItem{}, 2).Error)
	must(s.DB.Model(&models.OrderItem{}).Where("id = ?", 1).Select("Quantity", "Price", "Cost_price", "CostSnapshot", "Configuration").Updates(&models.OrderItem{Quantity: 1, Price: 3500, Cost_price: 2750, CostSnapshot: snap, Configuration: cfg}).Error)
	r.Plan.OrderLines = []models.CookingOrderLine{{OrderID: 104, OrderItemID: 1, ProductID: id, Quantity: 1, Configuration: cfg}}
	r.Plan.Products = []models.CookingProductSnapshot{{ID: id, CatalogProductID: 101, PhysicalKey: key, Configuration: cfg, Name: "Classic", NetWeightG: "1000", Components: []models.CookingComponent{{RecipeID: 1, QuantityG: "1000"}}}}
	row := models.CookingIngredientAmount{IngredientID: 1, RecipeIngredientID: 1, Unit: "g", Name: "Main", Type: "base"}
	r.Preparation = &models.CookingPreparation{PreparedMeatG: "3333", AllocatedMeatG: "3333", Flavors: []models.CookingPreparedFlavor{{RecipeID: 1, ActualMeatG: "3333", RecipeSnapshot: models.CookingRecipeSnapshot{ID: 1, BaseRecipeIngredientID: 1, Ingredients: []models.CookingIngredientAmount{row}}}}}
	must(s.DB.Model(&r).Select("Preparation", "Plan").Updates(&r).Error)
	m, e := s.SaveMaterial(models.PackagingMaterial{Name: "Large", UnitCost: stringPtr("12"), Currency: "RSD"})
	must(e)
	pack := &models.CookingPackingInput{Lines: []models.CookingPackingLineInput{{ProductID: id, Quantity: 1}}, Packaging: &models.PackagingInput{Rows: []models.PackagingRow{{ProductID: id, MaterialID: m.ID, Filled: 4}}}}
	if _, e := s.packagingQuote(s.DB, r.ID, pack.Lines, pack.Packaging); e == nil {
		t.Fatal("accepted wrong physical split")
	}
	pack.Packaging.Rows[0].Filled = 5
	q, e := s.packagingQuote(s.DB, r.ID, pack.Lines, pack.Packaging)
	must(e)
	pack.Packaging.Quote = q.Quote
	costs := &models.CookingCostInput{Confirmed: true, ProductionMinutes: stringPtr("60"), PackingMinutes: stringPtr("10"), ProductMinutes: map[uint]string{id: "10"}, CostRates: models.CostRates{Energy: stringPtr("140")}, Overrides: []models.IngredientOverride{{Key: "1/1/0", Amount: stringPtr("2200")}}}
	out := []models.CookingComponent{{RecipeID: 1, QuantityG: "1000"}}
	v, e := s.CostPreview(r.ID, models.CostPreviewRequest{CookingPackingInput: models.CookingPackingInput{ActualUsableG: out, Cost: costs}, Packing: pack})
	must(e)
	costs.Quote = v.Quote
	_, e = s.Results(r.ID, models.CookingResultInput{Cost: costs, OperationID: uuid.NewString(), Version: r.Version, StockVersion: r.StockVersion, ActualUsableG: out, Packing: pack})
	must(e)
	for _, status := range []string{"ready", "finished", "ready", "finished"} {
		issueOrder(t, s, 104, status)
		order, e := s.OrderProfit(104)
		must(e)
		if order.Profit == nil || *order.Profit != "400.00" || *order.Discount != "500.00" || order.Packaging != "60.00" || order.EstimatedProfit != "750.00" {
			t.Fatalf("bad totals %+v", order)
		}
		report, e := s.ProfitReport()
		must(e)
		if status == "finished" {
			if len(report.Combined.OrderIDs) != 1 || report.Combined.OrderIDs[0] != 104 || *report.Combined.Profit != "400.00" {
				t.Fatal(report)
			}
		} else if report.Combined.Count != 0 {
			t.Fatal("ready included")
		}
	}
}
