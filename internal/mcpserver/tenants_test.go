package mcpserver

import (
	"strings"
	"testing"

	"mobile-backend-go/constants"
	"mobile-backend-go/database"
	"mobile-backend-go/models"
)

// Two users with separate workspaces call the same server with their own tokens.
func TestTokensSeparateTenants(t *testing.T) {
	f := newFixture(t)
	t.Setenv("COOKING_ENABLED", "true")
	if err := database.DB.AutoMigrate(&models.WorkspaceIngredient{}); err != nil {
		t.Fatal(err)
	}
	if err := database.MigrateCooking(database.DB); err != nil {
		t.Fatal(err)
	}
	stranger := models.User{Username: "stranger", Password: "hashed"}
	create(t, &stranger)
	foreign := newShop(t, stranger, "stranger", models.Client{Name: "Stranger", Surname: "Private", Phone: "777"}, "Stranger jerky")
	create(t, &models.OrderItem{OrderID: foreign.order.ID, ProductID: foreign.product.ID, Quantity: 1, Price: 1})
	secret := models.NewMCPTokenSecret()
	hash, _ := models.HashMCPToken(secret)
	create(t, &models.MCPToken{UserID: stranger.ID, WorkspaceID: foreign.workspace.ID, Name: "stranger", TokenHash: hash})
	create(t, &models.OrderItem{OrderID: f.own.order.ID, ProductID: f.own.product.ID, Quantity: 1, Price: 1})

	// Free stock of one tenant must not appear in the other's plan.
	for _, s := range []*shop{&f.own, &foreign} {
		ws := s.workspace.ID
		yield := models.Decimal("500")
		meat := models.Ingredient{Name: s.workspace.Slug + " meat", Type: "base"}
		create(t, &meat)
		recipe := models.Recipe{Name: s.workspace.Slug + " recipe", UserID: s.product.UserID, WorkspaceID: &ws, PlannedYieldG: &yield}
		create(t, &recipe)
		create(t, &models.RecipeIngredient{RecipeID: recipe.ID, IngredientID: meat.ID, Quantity: "1", Unit: "kg"})
		create(t, &models.WorkspaceIngredient{WorkspaceID: ws, IngredientID: meat.ID, Active: true})
		if err := database.DB.Model(&models.Package{}).Where("id = ?", s.product.PackageID).Update("net_weight_g", "100").Error; err != nil {
			t.Fatal(err)
		}
		if err := database.DB.Model(&s.product).Update("cost_recipe_id", recipe.ID).Error; err != nil {
			t.Fatal(err)
		}
		// Both lots fit either plan, so only the workspace filter keeps them apart.
		for _, owner := range []shop{f.own, foreign} {
			lot := models.CookingStockLot{WorkspaceID: owner.workspace.ID, Kind: "bulk", RecipeID: recipe.ID, Name: owner.workspace.Slug + " lot", Quantity: "10", Reserved: "0", Unit: "g"}
			create(t, &lot)
		}
	}

	covered := map[string]bool{}
	for _, side := range []struct {
		token        string
		mine, theirs shop
		private      []string
	}{
		{testToken, f.own, foreign, []string{"Stranger", "777"}},
		{secret, foreign, f.own, []string{annaName, annaSurname, "Beef"}},
	} {
		s := f.connectAs(t, side.token)
		for name, args := range map[string]map[string]any{
			"find_clients":  {"query": ""},
			"find_products": {"query": ""},
			"list_orders":   {},
			"plan_cooking":  {"order_ids": []uint{side.theirs.order.ID}},
		} {
			covered[name] = true
			text := ok(t, s, name, args, nil)
			for _, value := range side.private {
				if strings.Contains(text, value) {
					t.Fatalf("%s leaked: %s", name, text)
				}
			}
		}
		var plan planCookingOutput
		text := ok(t, s, "plan_cooking", map[string]any{}, &plan)
		if len(plan.StockToUse) != 1 || plan.StockToUse[0].Name != side.mine.workspace.Slug+" lot" {
			t.Fatalf("stock = %s", text)
		}
		var found findClientsOutput
		ok(t, s, "find_clients", map[string]any{"query": ""}, &found)
		if len(found.Clients) != 1 || found.Clients[0].ID != side.mine.client.ID {
			t.Fatalf("own clients = %+v", found)
		}
		for _, call := range []struct {
			name string
			args map[string]any
			want string
		}{
			{"get_client", map[string]any{"client_id": side.theirs.client.ID}, "not_found"},
			{"update_client", map[string]any{"client_id": side.theirs.client.ID, "phone": "1"}, "not_found"},
			{"get_order", map[string]any{"order_id": side.theirs.order.ID}, "not_found"},
			{"update_order", map[string]any{"order_id": side.theirs.order.ID, "expected_updated_at": side.theirs.order.UpdatedAt, "comment": "x"}, "not_found"},
			{"update_order_status", map[string]any{"order_id": side.theirs.order.ID, "status": "canceled"}, "not_found"},
			{"create_order", f.orderArgs("client", side.theirs.client.ID, side.mine.product.ID), "client"},
			{"create_order", f.orderArgs("product", side.mine.client.ID, side.theirs.product.ID), "product"},
		} {
			covered[call.name] = true
			fails(t, s, call.name, call.args, call.want)
		}
	}

	// The same request_id in two workspaces makes two separate clients.
	covered["create_client"] = true
	args := map[string]any{"request_id": "same", "name": "New", "surname": "Client"}
	var first, second createClientOutput
	ok(t, f.connectAs(t, testToken), "create_client", args, &first)
	ok(t, f.connectAs(t, secret), "create_client", args, &second)
	if second.Replayed || first.Client.ID == second.Client.ID {
		t.Fatalf("first = %+v second = %+v", first, second)
	}
	// So does the same request_id from two users of one workspace.
	create(t, &models.WorkspaceMember{UserID: stranger.ID, WorkspaceID: f.own.workspace.ID, Role: constants.WorkspaceRoleOwner})
	shared := models.NewMCPTokenSecret()
	sharedHash, _ := models.HashMCPToken(shared)
	create(t, &models.MCPToken{UserID: stranger.ID, WorkspaceID: f.own.workspace.ID, Name: "shared", TokenHash: sharedHash})
	var third createClientOutput
	ok(t, f.connectAs(t, shared), "create_client", map[string]any{"request_id": "same", "name": "Other", "surname": "Person"}, &third)
	if third.Replayed || third.Client.ID == first.Client.ID {
		t.Fatalf("third = %+v", third)
	}
	for _, name := range toolNames {
		if !covered[name] {
			t.Errorf("%s is not covered", name)
		}
	}
	var orders []models.Order
	if err := database.DB.Where("status <> ? OR comment <> ''", constants.OrderStatusNew).Find(&orders).Error; err != nil || len(orders) != 0 {
		t.Fatalf("changed orders = %+v err = %v", orders, err)
	}
}
