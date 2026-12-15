package controllers

import (
	"encoding/json"
	"fmt"
	"mobile-backend-go/database"
	"mobile-backend-go/models"
	"testing"
)

func TestOrderConfigurationPreviewWriteAndHistory(t *testing.T) {
	f := setupCostingBusiness(t)
	enableCalculatedProduct(t, f)
	ws := f.PersonalWorkspace.ID
	cfg := models.OrderConfiguration{Version: 1, Note: "Two small bags", Portions: []models.OrderPortion{{RecipeID: f.PersonalRecipe.ID, Grams: "50", Count: 2}}}
	row := map[string]any{"product_id": f.PersonalProduct.ID, "configuration": cfg, "quantity": 1, "price": 3500}
	preview := func(expected int) lineQuote {
		r := runWorkspaceJSONRequest(f.User.ID, ws, PreviewOrderLine, "POST", "/orders/line-preview", "/orders/line-preview", row)
		if r.Code != expected {
			t.Fatalf("preview %d %s", r.Code, r.Body)
		}
		var q lineQuote
		if expected == 200 {
			if err := json.Unmarshal(r.Body.Bytes(), &q); err != nil {
				t.Fatal(err)
			}
		}
		return q
	}
	q := preview(200)
	if q.CostPrice != 310 || q.Configuration.Portions[0].RecipeName == "" || q.QuoteToken == "" {
		t.Fatalf("quote %+v", q)
	}
	cfg.Portions[0].Count = 3
	preview(400)
	cfg.Portions[0].Count = 2
	cfg.Portions[0].RecipeID = f.SecondRecipe.ID
	preview(400)
	cfg.Portions[0].RecipeID = f.PersonalRecipe.ID
	body := map[string]any{"client_id": f.PersonalClient.ID, "status": "new", "items": []any{row}}
	r := runWorkspaceJSONRequest(f.User.ID, ws, AddOrder, "POST", "/orders", "/orders", body)
	if r.Code != 409 {
		t.Fatal("missing quote", r.Code, r.Body)
	}
	row["quote_token"] = q.QuoteToken
	r = runWorkspaceJSONRequest(f.User.ID, ws, AddOrder, "POST", "/orders", "/orders", body)
	var o models.Order
	if r.Code != 201 || json.Unmarshal(r.Body.Bytes(), &o) != nil || len(o.Items) != 1 {
		t.Fatal(r.Code, r.Body)
	}
	item := o.Items[0]
	if e := database.DB.Model(&models.Product{}).Where("id = ?", item.ProductID).Update("price", 9900).Error; e != nil {
		t.Fatal(e)
	}
	row["id"] = item.ID
	body["expected_updated_at"] = o.UpdatedAt
	row["price"] = 0
	delete(row, "configuration")
	delete(row, "quote_token")
	r = runWorkspaceJSONRequest(f.User.ID, ws, UpdateOrder, "PUT", "/orders/:id", fmt.Sprintf("/orders/%d", o.ID), body)
	if r.Code != 200 {
		t.Fatal(r.Code, r.Body)
	}
	var got models.OrderItem
	if e := database.DB.First(&got, item.ID).Error; e != nil {
		t.Fatal(e)
	}
	if got.Price != 0 || got.ReferencePrice == nil || *got.ReferencePrice != q.ReferencePrice || got.Configuration == nil || got.Configuration.Note != cfg.Note || got.Cost_price != 310 {
		t.Fatalf("lost agreement %+v", got)
	}
	r = runWorkspaceJSONRequest(f.User.ID, ws, UpdateOrder, "PUT", "/orders/:id", fmt.Sprintf("/orders/%d", o.ID), body)
	if r.Code != 409 {
		t.Fatal("concurrent edit not rejected", r.Code, r.Body)
	}
}

func TestSetFlavourReplacementRepricesOnlyThatLine(t *testing.T) {
	f := setupCostingBusiness(t)
	enableCalculatedProduct(t, f)
	ws := f.PersonalWorkspace.ID
	yield := models.Decimal("600")
	alt := models.Recipe{Name: "Mild", UserID: f.User.ID, WorkspaceID: &ws, PlannedYieldG: &yield}
	if e := database.DB.Create(&alt).Error; e != nil {
		t.Fatal(e)
	}
	if e := database.DB.Create(&models.RecipeIngredient{RecipeID: alt.ID, IngredientID: f.Ingredient.ID, Quantity: "1", Unit: "kg"}).Error; e != nil {
		t.Fatal(e)
	}
	other := models.Product{Name: "Second", Price: 10, CostMode: "recipe", ProductType: "standard", CostRecipeID: &alt.ID, PackageID: f.PersonalPackage.ID, WorkspaceID: &ws, UserID: f.User.ID}
	if e := database.DB.Create(&other).Error; e != nil {
		t.Fatal(e)
	}
	body := map[string]any{"name": "Set", "price": 1000, "package_id": f.PersonalPackage.ID, "product_type": "assortment", "composition_basis": "products", "cost_mode": "assortment", "assortment_components": []map[string]any{{"component_product_id": f.PersonalProduct.ID, "quantity_g": 50, "position": 0}, {"component_product_id": other.ID, "quantity_g": 50, "position": 1}}}
	r := runWorkspaceJSONRequest(f.User.ID, ws, CreateProduct, "POST", "/products", "/products", body)
	var set models.Product
	if r.Code != 201 || json.Unmarshal(r.Body.Bytes(), &set) != nil {
		t.Fatal(r.Code, r.Body)
	}
	preview := func(c *models.OrderConfiguration) lineQuote {
		r := runWorkspaceJSONRequest(f.User.ID, ws, PreviewOrderLine, "POST", "/orders/line-preview", "/orders/line-preview", map[string]any{"product_id": set.ID, "configuration": c})
		var q lineQuote
		if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &q) != nil {
			t.Fatal(r.Code, r.Body)
		}
		return q
	}
	original := preview(nil)
	if original.CostPrice != 235 {
		t.Fatal(original)
	}
	custom := preview(&models.OrderConfiguration{Version: 1, Portions: []models.OrderPortion{{RecipeID: alt.ID, Count: 2, Grams: "50"}}})
	if custom.CostPrice != 160 || custom.ReferencePrice != 1000 || preview(nil).CostPrice != 235 {
		t.Fatal(custom)
	}
}
