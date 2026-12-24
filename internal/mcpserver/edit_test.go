package mcpserver

import (
	"strings"
	"testing"

	"mobile-backend-go/database"
	"mobile-backend-go/models"
)

func TestUpdateOrder(t *testing.T) {
	f := newFixture(t)
	s := f.connect(t)
	ws := f.own.workspace.ID
	pork := models.Product{Name: "Pork jerky", Price: 20, Cost: 8, PackageID: f.own.product.PackageID, UserID: f.user.ID, WorkspaceID: &ws}
	create(t, &pork)
	var order createOrderOutput
	ok(t, s, "create_order", f.orderArgs("o", f.own.client.ID, f.own.product.ID), &order)

	var got orderView
	args := map[string]any{"order_id": order.ID, "expected_updated_at": order.UpdatedAt, "date": "2026-02-10",
		"change_lines": []map[string]any{{"line_id": order.Lines[0].LineID, "quantity": 5}},
		"add_lines":    []map[string]any{{"product_id": pork.ID, "quantity": 1}}}
	ok(t, s, "update_order", args, &got)
	if got.Date != "2026-02-10" || got.Comment != "note" || got.Status != "new" || got.Total != 82.5 || len(got.Lines) != 2 ||
		got.Lines[0].LineID != order.Lines[0].LineID || got.Lines[0].Price != 12.5 || got.Lines[1].Price != 20 {
		t.Fatalf("order = %+v", got)
	}
	var saved models.OrderItem
	if err := database.DB.First(&saved, got.Lines[1].LineID).Error; err != nil || saved.Cost_price != 8 {
		t.Fatalf("added line = %+v err = %v", saved, err)
	}

	// Repeating the same call must not add the product twice.
	fails(t, s, "update_order", args, "order_changed")

	edit := func(change map[string]any) map[string]any {
		change["order_id"], change["expected_updated_at"] = got.ID, got.UpdatedAt
		return change
	}
	first, second := got.Lines[0].LineID, got.Lines[1].LineID
	for want, change := range map[string]map[string]any{
		"at least one change": {},
		"at least one item":   {"remove_line_ids": []uint{first, second}},
		"belong to this":      {"remove_line_ids": []uint{99999}},
		"Lines to change":     {"remove_line_ids": []uint{first}, "change_lines": []map[string]any{{"line_id": first, "quantity": 1}}},
		"positive quantity":   {"change_lines": []map[string]any{{"line_id": first, "quantity": 0}}},
		"specify a quantity":  {"change_lines": []map[string]any{{"line_id": first}}},
		"Invalid product":     {"add_lines": []map[string]any{{"product_id": f.other.product.ID, "quantity": 1}}},
		"must not be empty":   {"date": ""},
	} {
		fails(t, s, "update_order", edit(change), want)
	}
	ok(t, s, "update_order", edit(map[string]any{"remove_line_ids": []uint{first}, "comment": ""}), &got)
	if len(got.Lines) != 1 || got.Lines[0].LineID != second || got.Comment != "" || got.Total != 20 || got.Date != "2026-02-10" {
		t.Fatalf("order = %+v", got)
	}

	// Replacing a line with the same product makes a new line at the current cost.
	if err := database.DB.Model(&pork).Update("cost", 9).Error; err != nil {
		t.Fatal(err)
	}
	ok(t, s, "update_order", edit(map[string]any{"remove_line_ids": []uint{second}, "add_lines": []map[string]any{{"product_id": pork.ID, "quantity": 2}}}), &got)
	if len(got.Lines) != 1 || got.Lines[0].LineID == second || got.Lines[0].Quantity != 2 {
		t.Fatalf("order = %+v", got)
	}
	var replaced models.OrderItem
	if err := database.DB.First(&replaced, got.Lines[0].LineID).Error; err != nil || replaced.Cost_price != 9 {
		t.Fatalf("replaced line = %+v err = %v", replaced, err)
	}
}

func TestClientCard(t *testing.T) {
	f := newFixture(t)
	s := f.connect(t)
	ok(t, s, "create_order", f.orderArgs("o", f.own.client.ID, f.own.product.ID), nil)

	var updated updateClientOutput
	ok(t, s, "update_client", map[string]any{"client_id": f.own.client.ID, "phone": " 555 ", "telegram": ""}, &updated)
	if c := updated.Client; c.Phone != "555" || c.Telegram != "" || c.Address != "secret street" || c.Name != annaName {
		t.Fatalf("client = %+v", c)
	}
	var card getClientOutput
	ok(t, s, "get_client", map[string]any{"client_id": f.own.client.ID, "orders": 1}, &card)
	if card.Client != updated.Client || card.OrderCount != 2 || len(card.Orders) != 1 || card.Orders[0].Total != 37.5 || card.Orders[0].Lines[0].ProductName != "Beef jerky" {
		t.Fatalf("card = %+v", card)
	}
	fails(t, s, "update_client", map[string]any{"client_id": f.own.client.ID}, "at least one")
	fails(t, s, "update_client", map[string]any{"client_id": f.own.client.ID, "name": " "}, "cannot be empty")
}

func TestEditIsolation(t *testing.T) {
	f := newFixture(t)
	s := f.connect(t)
	var before models.Order
	if err := database.DB.First(&before, f.other.order.ID).Error; err != nil {
		t.Fatal(err)
	}
	fails(t, s, "get_client", map[string]any{"client_id": f.other.client.ID}, "not_found")
	fails(t, s, "update_client", map[string]any{"client_id": f.other.client.ID, "phone": "1"}, "not_found")
	fails(t, s, "update_order", map[string]any{"order_id": f.other.order.ID, "expected_updated_at": before.UpdatedAt, "comment": "x"}, "not_found")
}

func TestPlanCooking(t *testing.T) {
	f := newFixture(t)
	s := f.connect(t)
	t.Setenv("COOKING_ENABLED", "")
	fails(t, s, "plan_cooking", map[string]any{}, "cooking_disabled")

	t.Setenv("COOKING_ENABLED", "true")
	if err := database.DB.AutoMigrate(&models.WorkspaceIngredient{}); err != nil {
		t.Fatal(err)
	}
	if err := database.MigrateCooking(database.DB); err != nil {
		t.Fatal(err)
	}
	ws := f.own.workspace.ID
	decimal := func(v string) *models.Decimal { d := models.Decimal(v); return &d }
	meat := models.Ingredient{Name: "Beef", Type: "base"}
	create(t, &meat)
	recipe := models.Recipe{Name: "Classic", UserID: f.user.ID, WorkspaceID: &ws, PlannedYieldG: decimal("500")}
	create(t, &recipe)
	create(t, &models.RecipeIngredient{RecipeID: recipe.ID, IngredientID: meat.ID, Quantity: "1", Unit: "kg"})
	create(t, &models.WorkspaceIngredient{WorkspaceID: ws, IngredientID: meat.ID, Active: true})
	if err := database.DB.Model(&models.Package{}).Where("id = ?", f.own.product.PackageID).Update("net_weight_g", "100").Error; err != nil {
		t.Fatal(err)
	}
	if err := database.DB.Model(&f.own.product).Update("cost_recipe_id", recipe.ID).Error; err != nil {
		t.Fatal(err)
	}
	ok(t, s, "create_order", f.orderArgs("o", f.own.client.ID, f.own.product.ID), nil)

	var plan planCookingOutput
	text := ok(t, s, "plan_cooking", map[string]any{}, &plan)
	if len(plan.OrderIDs) != 1 || len(plan.Flavors) != 1 || plan.Flavors[0].ToCookG != "300.000" || plan.Flavors[0].RawAmountG == nil || *plan.Flavors[0].RawAmountG != "600.000" {
		t.Fatalf("plan = %s", text)
	}
	if len(plan.Shopping) != 1 || plan.Shopping[0].Name != "Beef" || plan.Shopping[0].NeededG != "600.000" {
		t.Fatalf("shopping = %s", text)
	}
	// The fixture order has no lines, and foreign orders look like missing ones.
	if len(plan.BlockedOrders) != 1 || plan.BlockedOrders[0].OrderID != f.own.order.ID {
		t.Fatalf("blocked = %s", text)
	}
	create(t, &models.OrderItem{OrderID: f.other.order.ID, ProductID: f.other.product.ID, Quantity: 1, Price: 1})
	text = ok(t, s, "plan_cooking", map[string]any{"order_ids": []uint{f.other.order.ID}}, &plan)
	if len(plan.OrderIDs) != 0 || len(plan.BlockedOrders) != 1 || plan.BlockedOrders[0].Code != "not_found" || strings.Contains(text, "Foreign") {
		t.Fatalf("foreign plan = %s", text)
	}
}
