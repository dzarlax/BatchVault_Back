package services

import (
	"testing"

	"github.com/google/uuid"
	"mobile-backend-go/models"
)

func TestPackagingOperations(t *testing.T) {
	s, _ := cookingStoreFixture(t, false)
	run := storeRun(t, s)
	m, err := s.SaveMaterial(models.PackagingMaterial{Name: "Large", UnitCost: stringPtr("12"), Currency: "RSD"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SavePackagingDefaults(104, []models.PackagingDefault{{MaterialID: m.ID, Half: true, Count: 5}}); err != nil {
		t.Fatal(err)
	}
	in := models.CookingPackingInput{Lines: []models.CookingPackingLineInput{{ProductID: 104, Quantity: 1}}, ActualUsableG: outputFixture()}
	quote := func() *models.PackagingInput {
		t.Helper()
		q, err := s.PackingPreview(run.ID, in)
		if err != nil {
			t.Fatal(err)
		}
		if q.Packaging.Filled != 5 || (q.Packaging.Spoiled == 0 && q.Packaging.Rows[0].Equivalents != "2.5") || q.TotalPacks != 1 {
			t.Fatalf("unexpected preview %+v", q)
		}
		return &models.PackagingInput{Quote: q.Packaging.Quote, Rows: []models.PackagingRow{q.Packaging.Rows[0].PackagingRow}}
	}
	in.Packaging = quote()
	in.ActualUsableG = nil
	result := models.CookingResultInput{OperationID: uuid.NewString(), Version: run.Version, StockVersion: run.StockVersion, ActualUsableG: outputFixture(), Packing: &in}
	valid := in.Packaging.Quote
	in.Packaging.Quote = "invalid"
	if _, err := s.Results(run.ID, result); err == nil {
		t.Fatal("accepted stale quote")
	}
	for _, model := range []any{&models.PackagingUsage{}, &models.CookingStockLot{}} {
		var n int64
		if err := s.DB.Model(model).Count(&n).Error; err != nil || n != 0 {
			t.Fatal(err, n)
		}
	}
	in.Packaging.Quote = valid
	body, err := s.Results(run.ID, result)
	run = decodeStoreRun(t, body, err)
	if run.Packaging.Totals["RSD"] != "30.00" {
		t.Fatal(run.Packaging)
	}
	if again, err := s.Results(run.ID, result); err != nil || !equalCookingJSON(body, again) {
		t.Fatal("replay failed", err)
	}
	in.OperationID = uuid.NewString()
	in.Version = run.Version
	in.StockVersion = run.StockVersion
	m.UnitCost = stringPtr("14")
	if _, err := s.SaveMaterial(m); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pack(run.ID, in); err == nil {
		t.Fatal("price change ignored")
	}
	in.Packaging.Rows[0].Spoiled = 1
	in.Packaging = quote()
	body, err = s.Pack(run.ID, in)
	run = decodeStoreRun(t, body, err)
	h := run.Packaging
	if len(h.Sessions) != 2 || !h.Complete || h.Filled != 10 || h.Spoiled != 1 || h.Totals["RSD"] != "72.00" || *h.Sessions[0].Total != "30.00" {
		t.Fatal(h)
	}
}

func TestPackagingMissingZeroPrecisionAndSkip(t *testing.T) {
	s, _ := cookingStoreFixture(t, false)
	lines := []models.CookingPackingLineInput{{ProductID: 101, Quantity: 1}}
	preview := func(in *models.PackagingInput) *models.PackagingSummary {
		t.Helper()
		q, err := s.packagingQuote(s.DB, 9, lines, in)
		if err != nil {
			t.Fatal(err)
		}
		return q
	}
	if q := preview(nil); q.Total != nil || q.Complete || len(q.Unrecorded) != 1 {
		t.Fatal(q)
	}
	a, err := s.SaveMaterial(models.PackagingMaterial{Name: "Small", Currency: "RSD"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.SaveMaterial(models.PackagingMaterial{Name: "Large", Currency: "RSD", UnitCost: stringPtr("0")})
	if err != nil {
		t.Fatal(err)
	}
	in := &models.PackagingInput{Rows: []models.PackagingRow{{ProductID: 101, MaterialID: a.ID, Half: true, Filled: 1}, {ProductID: 101, MaterialID: b.ID, Half: true, Filled: 1}}}
	if q := preview(in); q.Total != nil || q.Complete || q.Filled != 2 {
		t.Fatal(q)
	}
	a.UnitCost = stringPtr("0")
	if _, err := s.SaveMaterial(a); err != nil {
		t.Fatal(err)
	}
	if q := preview(in); q.Total == nil || *q.Total != "0.00" || !q.Complete {
		t.Fatal(q)
	}
	for _, m := range []models.PackagingMaterial{a, b} {
		m.UnitCost = stringPtr("0.01")
		if _, err := s.SaveMaterial(m); err != nil {
			t.Fatal(err)
		}
	}
	if q := preview(in); q.Total == nil || *q.Total != "0.01" {
		t.Fatal("round once", q)
	}
	for _, bad := range []models.PackagingInput{
		{}, {Rows: in.Rows, Unrecorded: []uint{101}}, {Rows: []models.PackagingRow{in.Rows[0], in.Rows[0]}},
		{Rows: []models.PackagingRow{{ProductID: 101, MaterialID: a.ID, Filled: -1}}},
		{Rows: []models.PackagingRow{{ProductID: 101, MaterialID: a.ID, Spoiled: 1}}},
		{Rows: []models.PackagingRow{{ProductID: 102, MaterialID: a.ID, Filled: 1}}},
	} {
		if _, err := s.packagingQuote(s.DB, 9, lines, &bad); err == nil {
			t.Fatal("bad usage accepted", bad)
		}
	}
	if err := s.DB.Model(&models.Workspace{}).Where("id = ?", s.WorkspaceID).Update("currency", "EUR").Error; err != nil {
		t.Fatal(err)
	}
	if q := preview(in); q.Total != nil || q.Currency != "EUR" {
		t.Fatal("old costs relabeled", q)
	}
}

func TestPackagingLegacyAndArchive(t *testing.T) {
	s, _ := cookingStoreFixture(t, false)
	r := storeRun(t, s)
	body, err := s.Results(r.ID, models.CookingResultInput{OperationID: uuid.NewString(), Version: r.Version, StockVersion: r.StockVersion, ActualUsableG: outputFixture()})
	r = decodeStoreRun(t, body, err)
	if len(r.Packaging.Sessions) != 0 {
		t.Fatal("output alone consumed materials")
	}
	in := models.CookingPackingInput{Lines: []models.CookingPackingLineInput{{ProductID: 101, Quantity: 1}}, Version: r.Version, StockVersion: r.StockVersion, OperationID: uuid.NewString()}
	body, err = s.Pack(r.ID, in)
	r = decodeStoreRun(t, body, err)
	if len(r.Packaging.Sessions) != 1 || r.Packaging.Complete || len(r.Packaging.Totals) != 0 {
		t.Fatal(r.Packaging)
	}
	q, err := s.PackingPreview(r.ID, in)
	if err != nil {
		t.Fatal(err)
	}
	in.Version = r.Version
	in.StockVersion = r.StockVersion
	in.OperationID = uuid.NewString()
	in.Packaging = &models.PackagingInput{Unrecorded: q.Packaging.Unrecorded, Quote: q.Packaging.Quote}
	body, err = s.Pack(r.ID, in)
	r = decodeStoreRun(t, body, err)
	if len(r.Packaging.Sessions) != 2 || len(r.Packaging.Sessions[1].Unrecorded) != 1 {
		t.Fatal(r.Packaging)
	}
	body, err = s.Archive(r.ID, models.CookingArchiveInput{Version: r.Version, OperationID: uuid.NewString()})
	r = decodeStoreRun(t, body, err)
	if len(r.Packaging.Sessions) != 2 || r.Packaging.Complete {
		t.Fatal("lost archived history")
	}
}

func TestPackagingMultipleProductsAndOneRoundedTotal(t *testing.T) {
	s, _ := cookingStoreFixture(t, false)
	run := storeRun(t, s)
	m, err := s.SaveMaterial(models.PackagingMaterial{Name: "Vacuum", Currency: "RSD", UnitCost: stringPtr("0.01")})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []uint{101, 102} {
		if err := s.SavePackagingDefaults(id, []models.PackagingDefault{{MaterialID: m.ID, Half: true, Count: 1}}); err != nil {
			t.Fatal(err)
		}
	}
	in := models.CookingPackingInput{ActualUsableG: outputFixture(), Lines: []models.CookingPackingLineInput{{ProductID: 102, Quantity: 1}, {ProductID: 101, Quantity: 1}}}
	q, err := s.PackingPreview(run.ID, in)
	if err != nil {
		t.Fatal(err)
	}
	if q.Packaging.Filled != 2 || *q.Packaging.Total != "0.01" {
		t.Fatal(q.Packaging)
	}
	in.ActualUsableG = nil
	in.Packaging = &models.PackagingInput{Quote: q.Packaging.Quote}
	for _, row := range q.Packaging.Rows {
		in.Packaging.Rows = append(in.Packaging.Rows, row.PackagingRow)
	}
	body, err := s.Results(run.ID, models.CookingResultInput{OperationID: uuid.NewString(), Version: run.Version, StockVersion: run.StockVersion, ActualUsableG: outputFixture(), Packing: &in})
	run = decodeStoreRun(t, body, err)
	if run.Packaging.Totals["RSD"] != "0.01" || len(run.Packaging.Sessions) != 1 || len(run.Packaging.Sessions[0].Rows) != 2 {
		t.Fatal(run.Packaging)
	}
	var n int64
	if err := s.DB.Model(&models.PackagingUsage{}).Where("operation_total IS NOT NULL").Count(&n).Error; err != nil || n != 1 {
		t.Fatal(err, n)
	}
}

func TestPackagingSplitKilogram(t *testing.T) {
	s, _ := cookingStoreFixture(t, false)
	if err := s.DB.Model(&models.Package{}).Where("id = (?)", s.DB.Model(&models.Product{}).Select("package_id").Where("id = ?", 101)).Update("net_weight_g", "1000").Error; err != nil {
		t.Fatal(err)
	}
	run := storeRun(t, s)
	material, err := s.SaveMaterial(models.PackagingMaterial{Name: "Large", Currency: "RSD", UnitCost: stringPtr("12")})
	if err != nil {
		t.Fatal(err)
	}
	out := outputFixture()
	out[0].QuantityG = "1000"
	in := models.CookingPackingInput{ActualUsableG: out, Lines: []models.CookingPackingLineInput{{ProductID: 101, Quantity: 1}}, Packaging: &models.PackagingInput{Rows: []models.PackagingRow{{ProductID: 101, MaterialID: material.ID, Filled: 5}}}}
	q, err := s.PackingPreview(run.ID, in)
	if err != nil {
		t.Fatal(err)
	}
	if q.TotalPacks != 1 || *q.Packaging.Total != "60.00" {
		t.Fatal(q)
	}
	in.Packaging.Quote = q.Packaging.Quote
	in.ActualUsableG = nil
	body, err := s.Results(run.ID, models.CookingResultInput{OperationID: uuid.NewString(), Version: run.Version, StockVersion: run.StockVersion, ActualUsableG: out, Packing: &in})
	run = decodeStoreRun(t, body, err)
	var units int
	for _, l := range run.Lots {
		if l.Kind == "packaged" {
			units++
			if l.Quantity != "1.000" && l.Quantity != "1" {
				t.Fatal(l)
			}
		}
		if l.Kind == "bulk" && l.RecipeID == 1 && l.Quantity != "0.000" && l.Quantity != "0" {
			t.Fatal(l)
		}
	}
	if units != 1 || run.Packaging.Filled != 5 {
		t.Fatal(run.Packaging)
	}
}

func TestPackagingLegacyRequestHash(t *testing.T) {
	old := struct {
		Version       uint                             `json:"version"`
		StockVersion  uint                             `json:"stock_version"`
		OperationID   string                           `json:"operation_id"`
		Lines         []models.CookingPackingLineInput `json:"lines"`
		Sources       []models.CookingStockUse         `json:"sources,omitempty"`
		ActualUsableG []models.CookingComponent        `json:"actual_usable_g,omitempty"`
	}{Version: 1, StockVersion: 2, OperationID: uuid.NewString(), Lines: []models.CookingPackingLineInput{{ProductID: 1, Quantity: 2}}}
	current := models.CookingPackingInput{Version: old.Version, StockVersion: old.StockVersion, OperationID: old.OperationID, Lines: old.Lines}
	if hashCooking(old) != hashCooking(current) {
		t.Fatal("legacy packing operation receipts no longer match")
	}
}
