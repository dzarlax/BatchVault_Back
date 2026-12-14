package controllers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"mobile-backend-go/database"
	"mobile-backend-go/models"
	"mobile-backend-go/services/receipts"
)

func testInvoice() receipts.Invoice {
	return receipts.Invoice{Number: "sample", PIB: "123456789", Merchant: "Example", FiscalTime: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), TotalMinor: 240000, Groups: []receipts.Group{
		{ID: "1", Name: "Flour/kg/01", Unit: "kg", Code: "01", Quantity: "1", UnitPrice: "600", TotalMinor: 60000, Lines: []receipts.Line{{Quantity: "1", TotalMinor: 60000}}},
		{ID: "2", Name: "Flour/kg/01", Unit: "kg", Code: "01", Quantity: "2", UnitPrice: "750", TotalMinor: 150000, Lines: []receipts.Line{{Quantity: "2", TotalMinor: 150000}}},
		{ID: "3", Name: "Private purchase", Unit: "pcs", Quantity: "1", UnitPrice: "300", TotalMinor: 30000, Lines: []receipts.Line{{Quantity: "1", TotalMinor: 30000}}},
	}}
}
func receiptSchema(t *testing.T, db *gorm.DB) {
	t.Helper()
	for i := 0; i < 2; i++ {
		if e := db.AutoMigrate(&models.WorkspaceMember{}, &models.WorkspaceIngredient{}, &models.ReceiptImport{}, &models.ReceiptImportLine{}, &models.ReceiptMapping{}); e != nil {
			t.Fatal(e)
		}
	}
}
func testSelection(id uint) []receipts.Selection {
	var out []receipts.Selection
	for _, i := range []string{"1", "2"} {
		out = append(out, receipts.Selection{GroupID: i, Selected: i, PackSize: "1", PackUnit: "kg", IngredientID: id, MappingAction: "save"})
	}
	return out
}

func TestReceiptFlow(t *testing.T) {
	f := setupWorkspacePriceTest(t)
	db := database.DB
	receiptSchema(t, db)
	ws := f.PersonalWorkspace
	if _, err := database.EnsureWorkspaceIngredient(db, ws.ID, f.Ingredient.ID); err != nil {
		t.Fatal(err)
	}
	inv := testInvoice()
	api := receiptAPI{drafts: map[string]receiptDraft{}, verify: func(_ context.Context, raw string) (receipts.Invoice, error) {
		if raw == "pending" {
			return receipts.Invoice{}, receipts.ErrPending
		}
		return inv, nil
	}}
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set("workspaceID", ws.ID)
		c.Set("userID", f.User.ID)
		c.Set("workspace", ws)
		c.Set("workspaceRole", "owner")
		c.Next()
	})
	api.register(r.Group("/api"))
	call := func(path string, in any, status int) map[string]any {
		t.Helper()
		method := "POST"
		if in == nil {
			method = "GET"
		}
		b, _ := json.Marshal(in)
		req := httptest.NewRequest(method, "/api/receipt-imports/"+path, bytes.NewReader(b))
		req.Header.Set("X-Workspace-ID", strconv.Itoa(int(ws.ID)))
		req.Header.Set("Idempotency-Key", "receipt-key")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != status || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s got %d: %s", path, w.Code, w.Body.String())
		}
		var resp map[string]any
		if status != 204 && json.Unmarshal(w.Body.Bytes(), &resp) != nil {
			t.Fatal("missing response")
		}
		return resp
	}
	t.Setenv("RECEIPT_IMPORT_ENABLED", "false")
	call("preview", ReceiptPreviewInput{"demo"}, 503)
	t.Setenv("RECEIPT_IMPORT_ENABLED", "true")
	t.Setenv("RECEIPT_IMPORT_USER_IDS", strconv.Itoa(int(f.User.ID)))
	t.Setenv("RECEIPT_IMPORT_WORKSPACE_IDS", "99999")
	call("preview", ReceiptPreviewInput{"demo"}, 503)
	t.Setenv("RECEIPT_IMPORT_WORKSPACE_IDS", strconv.Itoa(int(ws.ID)))
	for _, denied := range []string{"", "99999", strconv.Itoa(int(f.User.ID)) + ",bad"} {
		t.Setenv("RECEIPT_IMPORT_USER_IDS", denied)
		if call("capabilities", nil, 200)["enabled"] != false {
			t.Fatal("unexpected pilot access")
		}
		call("preview", ReceiptPreviewInput{"demo"}, 503)
	}
	t.Setenv("RECEIPT_IMPORT_USER_IDS", strconv.Itoa(int(f.User.ID)))
	if call("capabilities", nil, 200)["enabled"] != true {
		t.Fatal("missing pilot access")
	}
	ws.Currency = "EUR"
	call("preview", ReceiptPreviewInput{"demo"}, 503)
	ws.Currency = "RSD"
	call("preview", ReceiptPreviewInput{"pending"}, 202)
	preview := call("preview", ReceiptPreviewInput{"demo"}, 200)
	id := preview["preview_id"].(string)
	input := ReceiptQuoteInput{id, testSelection(f.Ingredient.ID)}
	ws = f.SecondWorkspace
	call("quote", input, 503)
	ws = f.PersonalWorkspace
	quote := call("quote", input, 200)
	if quote["total_minor"] != 210000.0 || quote["excluded_minor"] != 30000.0 || len(quote["prices"].([]any)) != 1 {
		t.Fatal(quote)
	}
	confirm := ReceiptConfirmInput{quote["quote_id"].(string)}
	result := call("confirm", confirm, 201)
	if result["total_minor"] != 210000.0 {
		t.Fatal(result)
	}
	call("confirm", confirm, 200)
	call("confirm", ReceiptConfirmInput{"different"}, 409)
	duplicate := call("preview", ReceiptPreviewInput{"demo"}, 200)
	if duplicate["import_id"] != result["import_id"] {
		t.Fatal(duplicate)
	}
	path := fmt.Sprint(result["import_id"])
	call(path, nil, 200)
	ws = f.SecondWorkspace
	call(path, nil, 503)
	call("confirm", confirm, 503)
	call("cancel", ReceiptPreviewInput{"demo"}, 503)
	ws = f.PersonalWorkspace
	var prices []models.Price
	if e := db.Find(&prices).Error; e != nil || len(prices) != 1 || prices[0].Quantity != 3000 || prices[0].Price != 2100 || prices[0].Unit != "g" || !prices[0].Date.Equal(inv.FiscalTime) {
		t.Fatal(prices, e)
	}
	var lines []models.ReceiptImportLine
	if e := db.Find(&lines).Error; e != nil || len(lines) != 2 || lines[0].GroupID == lines[1].GroupID {
		t.Fatal(lines, e)
	}
	inv.Number = "next"
	second := call("preview", ReceiptPreviewInput{"demo"}, 200)
	if second["groups"].([]any)[0].(map[string]any)["mapping"] == nil {
		t.Fatal("mapping not restored")
	}
	id = second["preview_id"].(string)
	call("cancel", ReceiptCancelInput{id}, 204)
	call("quote", ReceiptQuoteInput{id, input.Selections}, 410)
}

func TestReceiptRollbackAndStale(t *testing.T) {
	f := setupWorkspacePriceTest(t)
	db := database.DB
	receiptSchema(t, db)
	s := receipts.Scope{UserID: f.User.ID, WorkspaceID: f.PersonalWorkspace.ID}
	inv := testInvoice()
	in := testSelection(0)
	for i := range in {
		in[i].New = &receipts.IngredientInput{Name: "Another flour", Type: "base"}
	}
	q, e := s.Quote(db, inv, nil, in)
	if e != nil {
		t.Fatal(e)
	}
	if e = db.Exec("CREATE TRIGGER fail_rule BEFORE INSERT ON receipt_mappings BEGIN SELECT RAISE(ABORT, 'forced'); END").Error; e != nil {
		t.Fatal(e)
	}
	if _, _, e = s.Confirm(db, inv, nil, q, "first-key", "token"); e == nil {
		t.Fatal("expected transaction failure")
	}
	for _, model := range []any{&models.Price{}, &models.ReceiptImport{}, &models.ReceiptImportLine{}, &models.WorkspaceIngredient{}, &models.ReceiptMapping{}} {
		var n int64
		if err := db.Model(model).Count(&n).Error; err != nil || n != 0 {
			t.Fatalf("%T: %d %v", model, n, err)
		}
	}
	var n int64
	if db.Model(&models.Ingredient{}).Count(&n).Error != nil || n != 1 {
		t.Fatal("catalog mutation escaped rollback")
	}
	if e = db.Exec("DROP TRIGGER fail_rule").Error; e != nil {
		t.Fatal(e)
	}
	if _, err := database.EnsureWorkspaceIngredient(db, s.WorkspaceID, f.Ingredient.ID); err != nil {
		t.Fatal(err)
	}
	in = testSelection(f.Ingredient.ID)
	q, e = s.Quote(db, inv, nil, in)
	if e != nil {
		t.Fatal(e)
	}
	createPrice(t, s.UserID, s.WorkspaceID, f.Ingredient.ID, 987)
	if _, _, e = s.Confirm(db, inv, nil, q, "next-key", "token2"); !errors.Is(e, receipts.ErrStale) {
		t.Fatal(e)
	}
	q, e = s.Quote(db, inv, nil, in)
	if e != nil || q.Prices[0].Latest {
		t.Fatal(q, e)
	}
	in[0].Selected = "1.01"
	if _, e = s.Quote(db, inv, nil, in); !errors.Is(e, receipts.ErrSelection) {
		t.Fatal(e)
	}
}

func TestReceiptSavedMappingLifecycle(t *testing.T) {
	f := setupWorkspacePriceTest(t)
	db := database.DB
	receiptSchema(t, db)
	s := receipts.Scope{UserID: f.User.ID, WorkspaceID: f.PersonalWorkspace.ID}
	if _, err := database.EnsureWorkspaceIngredient(db, s.WorkspaceID, f.Ingredient.ID); err != nil {
		t.Fatal(err)
	}
	inv := testInvoice()
	inv.Groups[0].Code = ""
	in := testSelection(f.Ingredient.ID)[:1]
	q, err := s.Quote(db, inv, nil, in)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, e := s.Confirm(db, inv, nil, q, "initial-key", "initial"); e != nil {
		t.Fatal(e)
	}
	inv.Number = "other"
	groups, rev, e := s.Preview(db, inv)
	if e != nil || groups[0].Mapping == nil || !groups[0].Mapping.Suggested {
		t.Fatal(groups, e)
	}
	in[0].MappingAction = "keep"
	q, e = s.Quote(db, inv, rev, in)
	if e != nil {
		t.Fatal(e)
	}
	if e = db.Where("workspace_id = ?", s.WorkspaceID).Delete(&models.ReceiptMapping{}).Error; e != nil {
		t.Fatal(e)
	}
	if _, _, e = s.Confirm(db, inv, rev, q, "other-key", "other"); !errors.Is(e, receipts.ErrStale) {
		t.Fatal(e)
	}
	if e = db.Model(&models.WorkspaceIngredient{}).Where("workspace_id = ?", s.WorkspaceID).Update("active", false).Error; e != nil {
		t.Fatal(e)
	}
	if _, e = s.Quote(db, inv, nil, in); !errors.Is(e, receipts.ErrSelection) {
		t.Fatal(e)
	}
	in[0].New = &receipts.IngredientInput{Name: f.Ingredient.Name, Type: f.Ingredient.Type}
	in[0].IngredientID = 0
	q, e = s.Quote(db, inv, nil, in)
	if e != nil {
		t.Fatal(e)
	}
	if _, _, e = s.Confirm(db, inv, nil, q, "reactivate", "explicit"); e != nil {
		t.Fatal(e)
	}
	if err := database.RequireWorkspaceIngredient(db, s.WorkspaceID, f.Ingredient.ID); err != nil {
		t.Fatal(err)
	}
}

func TestReceiptIsolationAndHistoricalPrice(t *testing.T) {
	f := setupWorkspacePriceTest(t)
	db := database.DB
	receiptSchema(t, db)
	inv := testInvoice()
	in := testSelection(f.Ingredient.ID)[:1]
	in[0].Selected = "0.5"
	for _, ws := range []uint{f.PersonalWorkspace.ID, f.SecondWorkspace.ID} {
		s := receipts.Scope{UserID: f.User.ID, WorkspaceID: ws}
		if _, e := database.EnsureWorkspaceIngredient(db, ws, f.Ingredient.ID); e != nil {
			t.Fatal(e)
		}
		createPriceWithTimes(t, s.UserID, ws, f.Ingredient.ID, 999, inv.FiscalTime.Add(time.Hour), time.Time{})
		preview, rev, e := s.Preview(db, inv)
		if e != nil || preview[0].Mapping != nil {
			t.Fatal("foreign mapping", e)
		}
		q, e := s.Quote(db, inv, rev, in)
		if e != nil || q.Prices[0].Latest || q.TotalMinor != 30000 || q.Prices[0].Quantity != "500" {
			t.Fatal(q, e)
		}
		member := db.Model(&models.WorkspaceMember{}).Where("workspace_id = ? AND user_id = ?", ws, s.UserID)
		if e = member.Update("role", "viewer").Error; e != nil {
			t.Fatal(e)
		}
		if _, _, e = s.Confirm(db, inv, rev, q, "same-key", "same-quote"); !errors.Is(e, receipts.ErrDenied) {
			t.Fatal(e)
		}
		if e = db.Model(&models.WorkspaceMember{}).Where("workspace_id = ? AND user_id = ?", ws, s.UserID).Update("role", "owner").Error; e != nil {
			t.Fatal(e)
		}
		result, created, e := s.Confirm(db, inv, rev, q, "same-key", "same-quote")
		if e != nil || !created || result.TotalMinor != 30000 {
			t.Fatal(result, e)
		}
		var latest models.Price
		if e = db.Where("workspace_id = ? AND ingredient_id = ?", ws, f.Ingredient.ID).Order(latestPriceOrder).First(&latest).Error; e != nil || latest.Price != 999 {
			t.Fatal("history changed current price", e)
		}
	}
}
