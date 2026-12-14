package controllers_test

import (
	"errors"
	"mobile-backend-go/models"
	"mobile-backend-go/services/receipts"
	"testing"
	"time"
)

func TestReceiptPostgresRace(t *testing.T) {
	db, _, _ := packageRaceDatabase(t)
	for i := 0; i < 2; i++ {
		if err := db.AutoMigrate(&models.WorkspaceMember{}, &models.WorkspaceIngredient{}, &models.ReceiptImport{}, &models.ReceiptImportLine{}, &models.ReceiptMapping{}); err != nil {
			t.Fatal(err)
		}
	}
	user := models.User{Username: "receipt-user", Password: "unused"}
	w := models.Workspace{Name: "Test", Slug: "receipt"}
	if db.Create(&user).Error != nil || db.Create(&w).Error != nil {
		t.Fatal("fixture creation failed")
	}
	s := receipts.Scope{UserID: user.ID, WorkspaceID: w.ID}
	if e := db.Create(&models.WorkspaceMember{UserID: user.ID, WorkspaceID: w.ID, Role: "owner"}).Error; e != nil {
		t.Fatal(e)
	}
	inv := receipts.Invoice{Number: "example", PIB: "123456789", Merchant: "Demo", FiscalTime: time.Now().UTC(), TotalMinor: 1000, Groups: []receipts.Group{{ID: "1", Name: "Flour/kg/123", Code: "123", Quantity: "1", Unit: "kg", TotalMinor: 1000, Lines: []receipts.Line{{Quantity: "1", TotalMinor: 1000}}}}}
	in := []receipts.Selection{{GroupID: "1", Selected: "1", PackSize: "1", PackUnit: "kg", MappingAction: "save"}}
	for i := range in {
		in[i].New = &receipts.IngredientInput{Name: "Flour", Type: "base"}
	}
	q, e := s.Quote(db, inv, nil, in)
	if e != nil {
		t.Fatal(e)
	}
	results := make(chan error, 2)
	for _, key := range []string{"phone-key", "web-key"} {
		go func() { _, _, err := s.Confirm(db, inv, nil, q, key, key); results <- err }()
	}
	a, b := <-results, <-results
	if a != nil && b != nil || !errors.Is(errors.Join(a, b), receipts.ErrConflict) {
		t.Fatal(a, b)
	}
	var n int64
	if e = db.Model(&models.Price{}).Count(&n).Error; e != nil || n != 1 {
		t.Fatal(n, e)
	}
}
