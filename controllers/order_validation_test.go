package controllers

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"reflect"
	"testing"

	"mobile-backend-go/database"
	"mobile-backend-go/models"
)

func TestArchivedOrderClient(t *testing.T) {
	events := recordOrderEvents(t)
	f := setupCostingBusiness(t)
	enableCalculatedProduct(t, f)
	order := createCostedOrderForTest(t, f, 310)
	path := fmt.Sprintf("/orders/%d", order.ID)
	line := order.Items[0]
	body := map[string]any{"client_id": order.ClientID, "status": order.Status, "comment": "edited", "items": []any{map[string]any{"id": line.ID, "product_id": line.ProductID, "quantity": line.Quantity, "price": line.Price}}}
	save := func(client uint, want int) {
		t.Helper()
		body["client_id"] = client
		r := runWorkspaceJSONRequest(f.User.ID, f.PersonalWorkspace.ID, UpdateOrder, "PUT", "/orders/:id", path, body)
		if r.Code != want {
			t.Fatalf("save client %d: %d %s", client, r.Code, r.Body)
		}
	}
	check := func(archived bool, visibleID uint) {
		t.Helper()
		detail := runWorkspaceRequest(f.User.ID, f.PersonalWorkspace.ID, GetOrder, "GET", "/orders/:id", path)
		list := runWorkspaceRequest(f.User.ID, f.PersonalWorkspace.ID, GetOrders, "GET", "/orders", "/orders")
		type read struct {
			ID       uint          `json:"id"`
			Archived *bool         `json:"client_archived"`
			Client   models.Client `json:"client"`
		}
		var one read
		var all []read
		if detail.Code != 200 || list.Code != 200 || json.Unmarshal(detail.Body.Bytes(), &one) != nil || json.Unmarshal(list.Body.Bytes(), &all) != nil {
			t.Fatalf("reads failed: %s %s", detail.Body, list.Body)
		}
		matched := 0
		for _, v := range append(all, one) {
			if v.ID != order.ID {
				continue
			}
			matched++
			if v.Archived == nil || *v.Archived != archived || v.Client.ID != visibleID || (visibleID == 0 && v.Client.Name != "") {
				t.Errorf("unexpected client for order %d, want archived=%t visible=%d", order.ID, archived, visibleID)
			}
		}
		if matched != 2 {
			t.Fatal("missing list or detail result")
		}
	}
	check(false, order.ClientID)
	if err := database.DB.Delete(&f.PersonalClient).Error; err != nil {
		t.Fatal(err)
	}
	check(true, 0)
	save(order.ClientID, 200)
	var saved models.Order
	if err := database.DB.Preload("Items").First(&saved, order.ID).Error; err != nil {
		t.Fatal(err)
	}
	if saved.Comment != "edited" || saved.ClientID != order.ClientID || len(saved.Items) != 1 || saved.Items[0].ID != line.ID || saved.Items[0].Price != line.Price || saved.Items[0].Cost_price != line.Cost_price || !reflect.DeepEqual(saved.Items[0].CostSnapshot, line.CostSnapshot) {
		t.Fatal("historical order changed")
	}
	r := runWorkspaceJSONRequest(f.User.ID, f.PersonalWorkspace.ID, UpdateOrderStatus, "PUT", "/orders/:id/status", path+"/status", map[string]string{"status": "ready"})
	if r.Code != 200 {
		t.Fatalf("status: %d %s", r.Code, r.Body)
	}
	body["status"] = "ready"
	active := models.Client{Name: "Active", Surname: "Client", UserID: f.User.ID, WorkspaceID: &f.PersonalWorkspace.ID}
	if err := database.DB.Create(&active).Error; err != nil {
		t.Fatal(err)
	}
	save(active.ID, 200)
	check(false, active.ID)
	save(order.ClientID, 400)
	save(f.SecondClient.ID, 400)
	save(active.ID+100, 400)
	check(false, active.ID)
	post := map[string]any{"client_id": order.ClientID, "items": []any{map[string]any{"product_id": line.ProductID, "quantity": 1, "price": 650}}}
	if r := runWorkspaceJSONRequest(f.User.ID, f.PersonalWorkspace.ID, AddOrder, "POST", "/orders", "/orders", post); r.Code != 400 {
		t.Fatal("archived customer accepted on create")
	}
	// Even an unchanged legacy reference must still belong to this workspace.
	for _, id := range []uint{f.SecondClient.ID, active.ID + 100} {
		if err := database.DB.Model(&models.Order{}).Where("id = ?", order.ID).Update("client_id", id).Error; err != nil {
			t.Fatal(err)
		}
		check(false, 0)
		save(id, 400)
	}
	if len(*events) != 2 {
		t.Fatalf("expected only create and ready events, got %v", *events)
	}
}

func TestOrderPricePresenceAndAtomicity(t *testing.T) {
	events := recordOrderEvents(t)
	f := setupWorkspaceBusinessTest(t)
	var old models.OrderItem
	if err := database.DB.Where("order_id = ?", f.PersonalOrder.ID).First(&old).Error; err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/orders/%d", f.PersonalOrder.ID)
	for _, create := range []bool{true, false} {
		for _, price := range []any{"omitted", nil, "", "0", -1, json.Number("1e999"), json.Number("1e-999"), json.Number("-1e-999")} {
			bad := map[string]any{"product_id": old.ProductID, "quantity": 1}
			if price != "omitted" {
				bad["price"] = price
			}
			if !create {
				bad["id"] = old.ID
			}
			body := map[string]any{"client_id": f.PersonalClient.ID, "status": "ready", "items": []any{map[string]any{"product_id": old.ProductID, "quantity": 1, "price": 1}, bad}}
			var r *httptest.ResponseRecorder
			if create {
				r = runWorkspaceJSONRequest(f.User.ID, f.PersonalWorkspace.ID, AddOrder, "POST", "/orders", "/orders", body)
			} else {
				r = runWorkspaceJSONRequest(f.User.ID, f.PersonalWorkspace.ID, UpdateOrder, "PUT", "/orders/:id", path, body)
			}
			if r.Code != 400 {
				t.Errorf("create=%v price=%v: got %d", create, price, r.Code)
			}
		}
	}
	if len(*events) != 0 {
		t.Fatalf("rejected orders emitted events: %v", *events)
	}
	var count int64
	if err := database.DB.Model(&models.Order{}).Where("workspace_id = ?", f.PersonalWorkspace.ID).Count(&count).Error; err != nil || count != 1 {
		t.Fatal("rejected create persisted")
	}
	var saved models.Order
	if err := database.DB.Preload("Items").First(&saved, f.PersonalOrder.ID).Error; err != nil || saved.Status != f.PersonalOrder.Status || len(saved.Items) != 1 || saved.Items[0].Price != old.Price {
		t.Fatal("rejected update persisted")
	}
	row := map[string]any{"product_id": old.ProductID, "quantity": 2, "price": 0, "cost_price": 30}
	body := map[string]any{"client_id": f.PersonalClient.ID, "status": "new", "items": []any{row}}
	post := runWorkspaceJSONRequest(f.User.ID, f.PersonalWorkspace.ID, AddOrder, "POST", "/orders", "/orders", body)
	if post.Code != 201 {
		t.Fatalf("free create: %d %s", post.Code, post.Body)
	}
	row["id"] = old.ID
	body["status"] = "finished"
	put := runWorkspaceJSONRequest(f.User.ID, f.PersonalWorkspace.ID, UpdateOrder, "PUT", "/orders/:id", path, body)
	if put.Code != 200 {
		t.Fatalf("free edit: %d %s", put.Code, put.Body)
	}
	result := runWorkspaceRequest(f.User.ID, f.PersonalWorkspace.ID, GetProfitData, "GET", "/dashboard/profit", "/dashboard/profit")
	var profit ProfitData
	if json.Unmarshal(result.Body.Bytes(), &profit) != nil || profit != (ProfitData{TotalCosts: 60, TotalProfit: -60, OrderCount: 1}) {
		t.Fatalf("free sale profit: %s", result.Body)
	}
}
