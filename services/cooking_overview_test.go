package services

import (
	"testing"

	"github.com/google/uuid"
	"mobile-backend-go/models"
)

func TestCookingOverview(t *testing.T) {
	s, _ := cookingStoreFixture(t, false)
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	add := func(input models.CookingAdjustmentInput) {
		t.Helper()
		stock, e := s.Stock()
		must(e)
		input.OperationID, input.StockVersion, input.Kind, input.Reason = uuid.NewString(), stock.Version, "initial", "test"
		_, e = s.Adjust(input)
		must(e)
	}
	targets := func(flavors []models.CookingFlavorPlan) map[uint]string {
		out := map[uint]string{}
		for _, f := range flavors {
			out[f.RecipeID] = f.TargetFinishedG
		}
		return out
	}
	add(models.CookingAdjustmentInput{RecipeID: 1, Quantity: "200"})
	add(models.CookingAdjustmentInput{ProductID: 101, Quantity: "3"})
	before, e := s.Stock()
	must(e)

	out, e := s.Overview(nil)
	must(e)
	if got := targets(out.Demand); got[1] != "700.000" || got[2] != "300.000" {
		t.Fatalf("demand = %v", got)
	}
	// 700 g needed, minus three 100 g packs and 200 g of loose product.
	if got := targets(out.Plan.Flavors); got[1] != "200.000" || got[2] != "300.000" || got[3] != "300.000" {
		t.Fatalf("to cook = %v", got)
	}
	if len(out.OrderIDs) != 3 || len(out.StockUses) != 2 || out.Lots[out.StockUses[0].LotID].Kind != "packaged" || len(out.Plan.ShoppingList) != 3 {
		t.Fatalf("overview = %+v", out)
	}
	after, e := s.Stock()
	must(e)
	if after.Version != before.Version {
		t.Fatal("overview changed stock")
	}

	// A ready order is skipped, and an order that cannot be planned does not hide the rest.
	must(s.DB.Model(&models.Order{}).Where("id = ?", 105).Update("status", "ready").Error)
	must(s.DB.Create(&models.Order{ID: 200, Status: "new", ClientID: 1, UserID: 1, WorkspaceID: &s.WorkspaceID}).Error)
	out, e = s.Overview(nil)
	must(e)
	if len(out.OrderIDs) != 2 || len(out.Blocked) != 1 || out.Blocked[0].OrderID != 200 || out.Blocked[0].Code != "empty_order" {
		t.Fatalf("orders = %v blocked = %+v", out.OrderIDs, out.Blocked)
	}
	out, e = s.Overview([]uint{105, 999})
	must(e)
	if len(out.OrderIDs) != 1 || len(out.Blocked) != 1 || out.Blocked[0].OrderID != 999 {
		t.Fatalf("explicit = %v blocked = %+v", out.OrderIDs, out.Blocked)
	}

	must(s.DB.Model(&models.Order{}).Where("1 = 1").Update("status", "finished").Error)
	out, e = s.Overview(nil)
	must(e)
	if len(out.OrderIDs) != 0 || len(out.Plan.Flavors) != 0 {
		t.Fatalf("empty = %+v", out)
	}
}

func TestCookingOverviewIsolatesBadConfiguration(t *testing.T) {
	s, _ := cookingStoreFixture(t, false)
	cfg := &models.OrderConfiguration{Version: 1, Portions: []models.OrderPortion{{RecipeID: 1, Grams: "50", Count: 3}}}
	item := models.OrderItem{ID: 6, OrderID: 106, ProductID: 104, Quantity: 1, Price: 10, Configuration: cfg,
		CostSnapshot: &models.CostSnapshot{Provenance: &models.CostProvenance{Package: models.CostProvenancePackage{ID: 99999}}}}
	if e := s.DB.Omit("Order", "Product").Create(&item).Error; e != nil {
		t.Fatal(e)
	}
	out, e := s.Overview(nil)
	if e != nil {
		t.Fatal(e)
	}
	if len(out.OrderIDs) != 2 || len(out.Blocked) != 1 || out.Blocked[0].OrderID != 106 || out.Blocked[0].Code != "package_changed" {
		t.Fatalf("orders = %v blocked = %+v", out.OrderIDs, out.Blocked)
	}
	if _, e = s.Overview([]uint{104, 104}); e == nil {
		t.Fatal("duplicate order IDs accepted")
	}
}

func TestCookingOverviewLimits(t *testing.T) {
	s, _ := cookingStoreFixture(t, false)
	for i := range overviewOrderLimit {
		if e := s.DB.Create(&models.Order{ID: uint(1000 + i), Status: "new", ClientID: 1, UserID: 1, WorkspaceID: &s.WorkspaceID}).Error; e != nil {
			t.Fatal(e)
		}
	}
	out, e := s.Overview(nil)
	if e != nil {
		t.Fatal(e)
	}
	if !out.More || len(out.OrderIDs)+len(out.Blocked) != overviewOrderLimit {
		t.Fatalf("more = %v planned = %d blocked = %d", out.More, len(out.OrderIDs), len(out.Blocked))
	}

	// Demand is 700 g, so 110 lots of 1 g are all usable.
	for range 110 {
		lot := models.CookingStockLot{WorkspaceID: s.WorkspaceID, Kind: "bulk", RecipeID: 1, Name: "Classic", Quantity: "1", Reserved: "0", Unit: "g"}
		if e := s.DB.Create(&lot).Error; e != nil {
			t.Fatal(e)
		}
	}
	out, e = s.Overview([]uint{104, 105, 106})
	if e != nil {
		t.Fatal(e)
	}
	if !out.StockLimited || len(out.StockUses) != 100 {
		t.Fatalf("limited = %v uses = %d", out.StockLimited, len(out.StockUses))
	}
}

func TestCookingOverviewReportsActiveRuns(t *testing.T) {
	s, _ := cookingStoreFixture(t, false)
	run := storeRun(t, s)
	out, e := s.Overview(nil)
	if e != nil {
		t.Fatal(e)
	}
	if len(out.ActiveRuns) != 1 || out.ActiveRuns[0].ID != run.ID || len(out.ActiveRuns[0].OrderIDs) != 3 {
		t.Fatalf("runs = %+v", out.ActiveRuns)
	}
}
