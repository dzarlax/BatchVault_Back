package services

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"mobile-backend-go/models"
)

func progressStore(t *testing.T) (CookingService, models.CookingRun, models.ProgressJournal) {
	t.Helper()
	t.Setenv("COOKING_PROGRESS_ENABLED", "true")
	s, r := costFixture(t)
	if err := s.DB.Create(&models.WorkspaceMember{UserID: s.UserID, WorkspaceID: s.WorkspaceID, Role: "owner"}).Error; err != nil {
		t.Fatal(err)
	}
	timer := models.ProgressTimer{Start: time.Now().UTC().Add(-24 * time.Hour).Truncate(time.Millisecond), Minutes: 180}
	j := models.ProgressJournal{Version: r.Version, Signature: r.SourceSignature, Marinade: map[uint]models.ProgressTimer{1: timer, 2: timer, 3: timer}, Loads: []models.ProgressLoad{}, Counts: map[string]int{}}
	for i, c := range outputFixture() {
		start := timer.Start.Add(time.Duration(4+6*i) * time.Hour)
		end := start.Add(5 * time.Hour)
		j.Loads = append(j.Loads, models.ProgressLoad{ID: uuid.NewString(), Recipe: c.RecipeID, Grams: []string{"1500", "700", "700"}[i], Dryer: "large", Timer: models.ProgressTimer{Start: start, Minutes: 300}, Ended: &end, Output: stringPtr(c.QuantityG)})
	}
	return s, r, j
}

func progressRequest(rev uint, j models.ProgressJournal) models.ProgressInput {
	return models.ProgressInput{OperationID: uuid.NewString(), ExpectedRevision: &rev, Journal: j}
}

func TestProgressStore(t *testing.T) {
	s, r, j := progressStore(t)
	stock := currentStock(t, s)
	first := progressRequest(0, j)
	raw, err := s.SaveProgress(r.ID, first)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("COOKING_PROGRESS_ENABLED", "false")
	if _, err = s.SaveProgress(r.ID, progressRequest(1, j)); err != nil {
		t.Fatal(err)
	}
	again, err := s.SaveProgress(r.ID, first)
	if err != nil || !equalCookingJSON(again, raw) {
		t.Fatal("lost response replay", err)
	}
	if _, err = s.SaveProgress(r.ID, progressRequest(1, j)); err == nil {
		t.Fatal("stale edit accepted")
	}
	first.ExpectedRevision = progressRequest(2, j).ExpectedRevision
	if _, err = s.SaveProgress(r.ID, first); err == nil {
		t.Fatal("changed request accepted")
	}
	other := s
	other.WorkspaceID++
	if _, err = other.Progress(r.ID); err == nil {
		t.Fatal("foreign workspace")
	}
	if _, err = other.ActiveProgress(); err == nil {
		t.Fatal("foreign list")
	}
	if _, err = other.SaveProgress(r.ID, progressRequest(2, j)); err == nil {
		t.Fatal("foreign edit")
	}
	active, err := s.ActiveProgress()
	if err != nil || len(active) != 1 || active[0].Revision != 2 {
		t.Fatal("active list", err)
	}
	if stock != currentStock(t, s) {
		t.Fatal("stock changed")
	}
	for _, m := range []any{&models.CookingStockLot{}, &models.CookingCostEntry{}} {
		var n int64
		if err = s.DB.Model(m).Count(&n).Error; err != nil || n != 0 {
			t.Fatal("draft posted inventory or costs", n, err)
		}
	}
	j.Released = true
	j.Loads = nil
	if _, err = s.SaveProgress(r.ID, progressRequest(2, j)); err != nil {
		t.Fatal(err)
	}
	p, err := s.Progress(r.ID)
	if err != nil || !p.Closed || len(p.Journal.Loads) != 3 || p.Revision != 3 {
		t.Fatal("release lost history", err)
	}
	if _, err = s.SaveProgress(r.ID, progressRequest(3, j)); err == nil {
		t.Fatal("modified history")
	}
}

func TestProgressStart(t *testing.T) {
	s, r, j := progressStore(t)
	prep := models.CookingPreparationInput{RunID: &r.ID, PreparedMeatG: "2900", Flavors: []models.CookingPreparationFlavorInput{{RecipeID: 1, ActualMeatG: "1500"}, {RecipeID: 2, ActualMeatG: "700"}, {RecipeID: 3, ActualMeatG: "700"}}, SourceSignature: r.SourceSignature, Version: r.Version, OperationID: uuid.NewString(), TrackProgress: true}
	t.Setenv("COOKING_PROGRESS_ENABLED", "false")
	if _, err := s.Prepare(r.ID, prep); err == nil {
		t.Fatal("disabled prepare")
	}
	if _, err := s.SaveProgress(r.ID, progressRequest(0, j)); err == nil {
		t.Fatal("disabled start")
	}
	t.Setenv("COOKING_PROGRESS_ENABLED", "true")
	if _, err := s.Prepare(r.ID, prep); err != nil {
		t.Fatal(err)
	}
	p, err := s.Progress(r.ID)
	if err != nil || len(p.Journal.Marinade) != 3 || p.Revision != 1 || p.Journal.Version != r.Version+1 {
		t.Fatal("missing initial journal", err)
	}
	prep.Version++
	prep.OperationID = uuid.NewString()
	if _, err = s.Prepare(r.ID, prep); err == nil {
		t.Fatal("overwrote preparation")
	}
	if err = s.DB.Model(&models.WorkspaceMember{}).Where("user_id = ?", s.UserID).Update("role", "viewer").Error; err != nil {
		t.Fatal(err)
	}
	if _, err = s.SaveProgress(r.ID, progressRequest(1, p.Journal)); !errors.Is(err, ErrProgressForbidden) {
		t.Fatal("viewer write", err)
	}
}

func TestProgressFinalize(t *testing.T) {
	s, r, j := progressStore(t)
	input := pricedResult(t, s, r)
	if _, err := s.SaveProgress(r.ID, progressRequest(0, j)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Results(r.ID, input); err == nil {
		t.Fatal("bypassed journal")
	}
	rev := uint(1)
	input.ProgressRevision = &rev
	input.ActualUsableG[0].QuantityG = "729"
	if _, err := s.Results(r.ID, input); err == nil {
		t.Fatal("incorrect yield")
	}
	input.ActualUsableG = outputFixture()
	input.StockVersion++
	if _, err := s.Results(r.ID, input); err == nil {
		t.Fatal("incorrect stock version")
	}
	p, err := s.Progress(r.ID)
	if err != nil || p.Closed || p.Revision != 1 {
		t.Fatal("early close", err)
	}
	input.StockVersion--
	raw, err := s.Results(r.ID, input)
	if err != nil {
		t.Fatal(err)
	}
	var count int64
	if err = s.DB.Model(&models.CookingCostEntry{}).Count(&count).Error; err != nil || count == 0 {
		t.Fatal("costs", err)
	}
	again, err := s.Results(r.ID, input)
	if err != nil || !equalCookingJSON(raw, again) {
		t.Fatal("result replay", err)
	}
	p, err = s.Progress(r.ID)
	if err != nil || !p.Closed || p.Revision != 2 {
		t.Fatal("not closed", err)
	}
	var n int64
	if err = s.DB.Model(&models.CookingCostEntry{}).Count(&n).Error; err != nil || n != count {
		t.Fatal("duplicate costs", err)
	}
	if err = s.DB.Model(&models.CookingStockLot{}).Count(&n).Error; err != nil || n != 3 {
		t.Fatal("duplicate inventory", err)
	}
}

func TestProgressRaces(t *testing.T) {
	for _, mode := range []string{"two devices", "dryer", "result"} {
		t.Run(mode, func(t *testing.T) {
			s, r, j := progressStore(t)
			id := r.ID
			rev := uint(0)
			result := pricedResult(t, s, r)
			switch mode {
			case "dryer":
				clone := r
				clone.ID = 0
				clone.WorkspaceID = s.WorkspaceID
				if err := s.DB.Omit("Events", "Lots").Create(&clone).Error; err != nil {
					t.Fatal(err)
				}
				id = clone.ID
				j.Loads[2].Ended = nil
				j.Loads[2].Output = nil
			case "result":
				if _, err := s.SaveProgress(id, progressRequest(0, j)); err != nil {
					t.Fatal(err)
				}
				rev = 1
				result.ProgressRevision = &rev
			}
			done := make(chan error, 2)
			go func() { _, e := s.SaveProgress(r.ID, progressRequest(rev, j)); done <- e }()
			go func() {
				if mode == "result" {
					_, e := s.Results(id, result)
					done <- e
					return
				}
				_, e := s.SaveProgress(id, progressRequest(rev, j))
				done <- e
			}()
			a, b := <-done, <-done
			var conflict *CookingConflict
			if !errors.As(errors.Join(a, b), &conflict) || (mode == "dryer" && conflict.Code != "dryer_busy") || (mode != "dryer" && conflict.Code != "stale_progress") {
				t.Fatal("unexpected rejection", a, b)
			}
			if (a == nil) == (b == nil) {
				t.Fatal("expected one winner", a, b)
			}
		})
	}
}

func TestProgressGuards(t *testing.T) {
	s, r, j := progressStore(t)
	req := progressRequest(0, j)
	if _, err := s.SaveProgress(r.ID, req); err != nil {
		t.Fatal(err)
	}
	check := func(err error, code string) {
		t.Helper()
		var c *CookingConflict
		if !errors.As(err, &c) || c.Code != code {
			t.Fatal(code, err)
		}
	}
	_, err := s.Archive(r.ID, models.CookingArchiveInput{OperationID: strings.ToUpper(req.OperationID), Version: r.Version})
	check(err, "operation_mismatch")
	_, err = s.Archive(r.ID, models.CookingArchiveInput{OperationID: uuid.NewString(), Version: r.Version})
	check(err, "progress_active")
	_, err = s.Replan(r.ID, models.CookingCreateInput{OperationID: uuid.NewString()})
	check(err, "progress_active")
	if err = s.DB.Model(&models.Order{}).Where("id = ?", 104).Update("status", "canceled").Error; err != nil {
		t.Fatal(err)
	}
	_, err = s.SaveProgress(r.ID, progressRequest(1, j))
	check(err, "stale_source")
	j.Released = true
	if _, err = s.SaveProgress(r.ID, progressRequest(1, j)); err != nil {
		t.Fatal(err)
	}
}

func TestProgressReservesOnlyMarkedOrder(t *testing.T) {
	s, run, j := progressStore(t)
	now := time.Now().UTC()
	j.FirstPack = &now
	j.Counts = map[string]int{"104-1": 0, "105-3": 1}
	if _, err := s.SaveProgress(run.ID, progressRequest(0, j)); err != nil {
		t.Fatal(err)
	}
	rev := uint(1)
	result := models.CookingResultInput{ProgressRevision: &rev, Version: run.Version, StockVersion: run.StockVersion, OperationID: uuid.NewString(), ActualUsableG: outputFixture(), Packing: &models.CookingPackingInput{Lines: []models.CookingPackingLineInput{{ProductID: 101, Quantity: 1}}}}
	if _, err := s.Results(run.ID, result); err != nil {
		t.Fatal(err)
	}
	var a []models.CookingStockAllocation
	if err := s.DB.Where("kind = ? AND state = ?", "order", "held").Find(&a).Error; err != nil {
		t.Fatal(err)
	}
	if len(a) != 1 || a[0].OrderID != 105 || a[0].OrderItemID != 3 {
		t.Fatalf("wrong reservation %+v", a)
	}
}
