package services

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"mobile-backend-go/models"
)

func quotedDraft(t *testing.T, s CookingService, in models.CookingPlanInput) models.CookingCreateInput {
	t.Helper()
	preview, err := s.Plan(in)
	if err != nil {
		t.Fatal(err)
	}
	return models.CookingCreateInput{CookingPlanInput: in, SourceSignature: preview.SourceSignature, StockVersion: preview.StockVersion, OperationID: uuid.NewString(), Date: "2026-12-14"}
}

func TestCookingQuoteStockAndReplan(t *testing.T) {
	s, _ := cookingStoreFixture(t, false)
	a := addCookingOpeningLot(t, s, 0, 101, "2")
	b := addCookingOpeningLot(t, s, 0, 101, "2")
	if a.ID == b.ID {
		t.Fatal("expected separate lots")
	}
	in := models.CookingPlanInput{OrderIDs: []uint{104}}
	old := quotedDraft(t, s, in)
	in.StockUses = []models.CookingStockUse{{LotID: a.ID, Quantity: "2"}}
	old.StockUses = in.StockUses
	swap := quotedDraft(t, s, in)
	swap.StockUses = []models.CookingStockUse{{LotID: b.ID, Quantity: "2"}}
	for _, req := range []models.CookingCreateInput{old, swap} {
		_, err := s.Create(req)
		var conflict *CookingConflict
		if !errors.As(err, &conflict) || conflict.Code != "stale_source" {
			t.Fatalf("expected stale_source, got %v", err)
		}
	}
	req := quotedDraft(t, s, in)
	req.StockUses[0].Quantity = "2.000"
	body, err := s.Create(req)
	run := cookingRunFromResult(t, body, err)
	if run.Plan.Flavors[0].TargetFinishedG != "200.000" || run.SourceSignature == req.SourceSignature {
		t.Fatal("invalid net quote or stored signature")
	}
	body, err = s.Create(req)
	if cookingRunFromResult(t, body, err).ID != run.ID {
		t.Fatal("retry created another run")
	}
	in.RunID = &run.ID
	next := quotedDraft(t, s, in)
	next.Version = run.Version
	next.Date = "2026-02-30"
	if _, err = s.Replan(run.ID, next); err == nil {
		t.Fatal("invalid date accepted")
	}
	next.Date = "2026-12-15T00:15:00+01:00"
	next.StockUses = []models.CookingStockUse{{LotID: b.ID, Quantity: "2"}}
	if _, err = s.Replan(run.ID, next); err == nil {
		t.Fatal("unquoted replacement accepted")
	}
	var held []models.CookingStockAllocation
	if err = s.DB.Where("run_id = ? AND state = ?", run.ID, "held").Find(&held).Error; err != nil || len(held) != 1 || held[0].LotID != a.ID {
		t.Fatalf("lost holds: %v %v", held, err)
	}
	next.StockUses = in.StockUses
	body, err = s.Replan(run.ID, next)
	saved := cookingRunFromResult(t, body, err)
	local, err := time.LoadLocation("Europe/Belgrade")
	if err != nil {
		t.Fatal(err)
	}
	if saved.Date.In(local).Format("2006-01-02") != "2026-12-15" || saved.Plan.Flavors[0].TargetFinishedG != "200.000" {
		t.Fatal("incorrect replan date or held quantity")
	}
	again := quotedDraft(t, s, in)
	again.Version = saved.Version
	again.Date = ""
	body, err = s.Replan(run.ID, again)
	if !cookingRunFromResult(t, body, err).Date.Equal(saved.Date) {
		t.Fatal("empty date reset existing date")
	}
}

func TestCookingQuoteAmbiguityAndYield(t *testing.T) {
	s, _ := cookingStoreFixture(t, false)
	update := func(model any, id uint, field string, value any) {
		t.Helper()
		if err := s.DB.Model(model).Where("id = ?", id).Update(field, value).Error; err != nil {
			t.Fatal(err)
		}
	}
	in := models.CookingPlanInput{Extras: []models.CookingExtraInput{{RecipeID: 1, FinishedG: "300"}}}
	update(&models.Recipe{}, 1, "planned_yield_g", nil)
	update(&models.Ingredient{}, 1, "type", "spice")
	for _, code := range []string{"base_missing", "base_selection_required"} {
		p, err := s.Plan(in)
		if err != nil || !hasIssue(p.Plan.Issues, code) {
			t.Fatalf("expected %s: %v %v", code, p.Plan.Issues, err)
		}
		_, err = s.Create(quotedDraft(t, s, in))
		var issues *CookingBlockers
		if !errors.As(err, &issues) || issues.Issues[0].Code != code {
			t.Fatalf("save returned %v", err)
		}
		update(&models.Ingredient{}, 1, "type", "base")
		update(&models.Ingredient{}, 2, "type", "base")
	}
	for _, choice := range []map[uint]uint{{1: 21}, {2: 21}, {1: 0}} {
		in.BaseSelections = choice
		if _, err := s.Plan(in); err == nil {
			t.Fatal("invalid choice accepted")
		}
	}
	in.BaseSelections = map[uint]uint{1: 11}
	req := quotedDraft(t, s, in)
	body, err := s.Create(req)
	run := cookingRunFromResult(t, body, err)
	f := run.Plan.Flavors[0]
	if len(f.Issues) != 1 || f.Issues[0].Code != "planned_yield_missing" || f.SuggestedMeatG != nil || f.BaseRecipeIngredientID != 11 || len(run.Plan.Issues) != 1 {
		t.Fatalf("unexpected flavor: %+v", f)
	}
	legacy := run.Plan
	legacy.Issues = append([]models.CookingIssue{baseSelectionIssue(1)}, legacy.Issues...)
	legacy.Flavors[0].Issues = legacy.Issues
	previous := hashCooking(struct {
		Plan   models.CookingPlan
		Orders []uint
		Extras []models.CookingExtraInput
	}{legacy, in.OrderIDs, in.Extras})
	if previous != run.SourceSignature {
		t.Fatal("old server cannot prepare the saved draft")
	}
	req.SourceSignature = previous
	req.OperationID = uuid.NewString()
	req.StockVersion = quotedDraft(t, s, in).StockVersion
	var conflict *CookingConflict
	if _, err = s.Create(req); !errors.As(err, &conflict) || conflict.Code != "stale_source" {
		t.Fatalf("old preview must expire: %v", err)
	}
	_, err = s.Prepare(run.ID, models.CookingPreparationInput{RunID: &run.ID, PreparedMeatG: "600", Flavors: []models.CookingPreparationFlavorInput{{RecipeID: 1, ActualMeatG: "600"}}, SourceSignature: previous, Version: run.Version, OperationID: uuid.NewString()})
	if err != nil {
		t.Fatal(err)
	}
}

func TestCookingQuoteReportsOrderProblems(t *testing.T) {
	orders, products, recipes := cookingFixture()
	products[0].CostRecipeID = nil
	products[0].Package = models.Package{ID: 56}
	orders[1].Items = nil
	orders[2].Status = "finished"
	err := checkCookingOrders([]uint{104, 105, 106, 107}, orders, products, recipes)
	var failures *CookingBlockers
	if !errors.Is(err, gorm.ErrRecordNotFound) || !errors.As(err, &failures) || len(failures.Issues) != 5 {
		t.Fatalf("unexpected failures: %+v", failures)
	}
	for i, want := range []string{"not_found", "recipe_missing", "package_weight_missing", "empty_order", "order_changed"} {
		if failures.Issues[i].Code != want {
			t.Fatalf("expected %s, got %+v", want, failures.Issues[i])
		}
	}
	if failures.Issues[2].PackageID != 56 || failures.Issues[1].ProductID != 101 {
		t.Fatal("missing catalog links")
	}
}

func TestCookingQuoteAcrossDatesAndPackageSizes(t *testing.T) {
	s, _ := cookingStoreFixture(t, false)
	db := s.DB
	for _, result := range []*gorm.DB{
		db.Where("id IN ?", []uint{2, 3}).Delete(&models.OrderItem{}),
		db.Model(&models.OrderItem{}).Where("id IN ?", []uint{1, 4}).Update("quantity", 1),
		db.Model(&models.Product{}).Where("id = ?", 103).Update("cost_recipe_id", 1),
		db.Model(&models.Package{}).Where("id = (?)", db.Model(&models.Product{}).Select("package_id").Where("id = ?", 103)).Update("net_weight_g", "250"),
		db.Model(&models.Order{}).Where("id = ?", 105).Update("date", time.Now().AddDate(0, 0, 1)),
	} {
		if result.Error != nil {
			t.Fatal(result.Error)
		}
	}
	lot := addCookingOpeningLot(t, s, 0, 101, "1")
	in := models.CookingPlanInput{OrderIDs: []uint{104, 105}}
	gross, err := s.Plan(in)
	if err != nil || len(gross.Plan.Flavors) != 1 || gross.Plan.Flavors[0].TargetFinishedG != "350.000" || len(gross.Plan.OrderLines) != 2 {
		t.Fatalf("unexpected gross plan: %v %v", err, gross.Plan.Flavors)
	}
	in.StockUses = []models.CookingStockUse{{LotID: lot.ID, Quantity: "1"}}
	body, err := s.Create(quotedDraft(t, s, in))
	run := cookingRunFromResult(t, body, err)
	saved, err := s.Run(run.ID)
	if err != nil || len(saved.Plan.OrderLines) != 2 || saved.Plan.Flavors[0].TargetFinishedG != "250.000" || saved.Plan.OrderLines[0].OrderID != 104 || saved.Plan.OrderLines[1].OrderID != 105 {
		t.Fatalf("incorrect saved plan: %v %v", err, saved.Plan)
	}
}

// A failure after releasing old holds must roll back every side effect.
func TestCookingReplanRollbackAfterRelease(t *testing.T) {
	s, _ := cookingStoreFixture(t, false)
	lot := addCookingOpeningLot(t, s, 0, 101, "2")
	in := models.CookingPlanInput{OrderIDs: []uint{104}, StockUses: []models.CookingStockUse{{LotID: lot.ID, Quantity: "2"}}}
	body, err := s.Create(quotedDraft(t, s, in))
	run := cookingRunFromResult(t, body, err)
	in.RunID = &run.ID
	in.StockUses[0].Quantity = "1"
	req := quotedDraft(t, s, in)
	req.Version = run.Version
	req.Date = "2027-01-01"
	injected := errors.New("synthetic replacement failure")
	// This fixture owns a separate GORM instance and schema.
	err = s.DB.Callback().Create().Before("gorm:create").Register("test:fail_replacement", func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*models.CookingStockAllocation); ok {
			tx.AddError(injected)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Replan(run.ID, req); !errors.Is(err, injected) {
		t.Fatalf("expected allocation failure: %v", err)
	}
	saved, err := s.Run(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Version != run.Version || saved.StockVersion != run.StockVersion || !saved.Date.Equal(run.Date) || len(saved.Events) != len(run.Events) || len(saved.PlanInput.StockUses) != 1 || saved.Plan.Flavors[0].TargetFinishedG != "200.000" {
		t.Fatalf("failed replan changed the draft or ledger")
	}
	stock, err := s.Stock()
	if err != nil || len(stock.Lots) != 1 || stock.Lots[0].Available != "0.000" {
		t.Fatalf("reservation lost: %v %v", stock.Lots, err)
	}
}

func TestCookingQuoteScopeAndDuplicates(t *testing.T) {
	s, _ := cookingStoreFixture(t, false)
	lot := addCookingOpeningLot(t, s, 0, 101, "3")
	use := models.CookingStockUse{LotID: lot.ID, Quantity: "1"}
	in := models.CookingPlanInput{OrderIDs: []uint{104}, StockUses: []models.CookingStockUse{use, use}}
	var invalid *CookingCalculationError
	if _, err := s.Plan(in); !errors.As(err, &invalid) || invalid.Code != "duplicate_source" {
		t.Fatalf("duplicate lot returned %v", err)
	}
	in.StockUses = in.StockUses[:1]
	req := quotedDraft(t, s, in)
	body, err := s.Create(req)
	run := cookingRunFromResult(t, body, err)
	req.StockVersion = run.StockVersion
	req.Version = run.Version
	req.OperationID = uuid.NewString()
	var conflict *CookingConflict
	if _, err = s.Replan(run.ID, req); !errors.As(err, &conflict) || conflict.Code != "stale_source" {
		t.Fatalf("creation preview reused for replan: %v", err)
	}
}

func TestCookingQuoteRejectsOverflowBeforeStock(t *testing.T) {
	s, _ := cookingStoreFixture(t, false)
	_, err := s.Plan(models.CookingPlanInput{OrderIDs: []uint{104}, Extras: []models.CookingExtraInput{{RecipeID: 1, FinishedG: "99999999999.999"}}})
	var invalid *CookingCalculationError
	if !errors.As(err, &invalid) || invalid.Code != "quantity_overflow" {
		t.Fatalf("overflow returned %v", err)
	}
}
