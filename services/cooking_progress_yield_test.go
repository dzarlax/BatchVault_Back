package services

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"mobile-backend-go/models"
)

func TestProgressDeferredConfirmation(t *testing.T) {
	s, r, j := progressStore(t)
	r.Preparation.ByFlavor = true
	r.WorkspaceID, r.UserID = s.WorkspaceID, s.UserID
	if err := s.DB.Save(&r).Error; err != nil {
		t.Fatal(err)
	}
	for i := range j.Loads {
		j.Loads[i].Output = nil
	}
	if _, err := s.SaveProgress(r.ID, progressRequest(0, j)); err != nil {
		t.Fatal(err)
	}
	revision := uint(1)
	request := models.CookingResultInput{
		Version: r.Version, StockVersion: r.StockVersion, ProgressRevision: &revision, OperationID: uuid.NewString(),
		ConfirmedCounts: map[string]int{"104-1": 4, "104-2": 2, "105-3": 2, "105-4": 2, "106-5": 2},
		ActualUsableG:   outputFixture(),
		OutputSources:   map[string]string{"1": "packed", "2": "measured", "3": "packed"},
		RemainderG:      map[string]string{"1": "30", "2": "30", "3": "40"},
		Packing:         &models.CookingPackingInput{Lines: []models.CookingPackingLineInput{{ProductID: 101, Quantity: 6}, {ProductID: 102, Quantity: 2}, {ProductID: 103, Quantity: 2}, {ProductID: 104, Quantity: 2}}},
	}
	request.RemainderG["2"] = "29"
	if _, err := s.Results(r.ID, request); err == nil {
		t.Fatal("accepted inconsistent total")
	}
	delete(request.RemainderG, "2")
	if _, err := s.Results(r.ID, request); err == nil {
		t.Fatal("accepted unconfirmed remainder")
	}
	request.RemainderG["2"] = "30"
	request.ConfirmedCounts["104-1"] = 3
	if _, err := s.Results(r.ID, request); err == nil {
		t.Fatal("accepted partial suggestion")
	}
	request.ConfirmedCounts["104-1"] = 4
	p, err := s.Progress(r.ID)
	if err != nil || p.Closed || len(p.Journal.Counts) != 0 {
		t.Fatal(p, err)
	}
	body, err := s.Results(r.ID, request)
	if err != nil {
		t.Fatal(err)
	}
	again, err := s.Results(r.ID, request)
	if err != nil || !equalCookingJSON(body, again) {
		t.Fatal(err)
	}
	p, err = s.Progress(r.ID)
	if err != nil || !p.Closed || p.Journal.Counts["104-1"] != 4 || p.Journal.Loads[0].Output != nil {
		t.Fatal(p, err)
	}
	saved, err := s.Run(r.ID)
	if err != nil || saved.RemainderG["3"] != "40" || saved.OutputSources["1"] != "packed" || len(saved.Lots) != 7 {
		t.Fatal(saved, err)
	}
}

func TestProgressDeferredMixedLoadsAndStock(t *testing.T) {
	now := time.Now().UTC()
	run, j := progressValidationFixture(now)
	run.Preparation.ByFlavor = true
	run.PrepackedUnits = map[string]int{"4-10": 1}
	run.HeldBulkG = map[string]string{"1": "25"}
	run.Plan.Flavors = []models.CookingFlavorPlan{{RecipeID: 1}, {RecipeID: 2}}
	j.Loads[0].Output = nil
	j.Loads[2].Ended = &now
	j.Loads[2].Output = stringPtr("100")
	if err := validateProgress(run, j, &j, nil, now); err != nil {
		t.Fatal(err)
	}
	input := models.CookingResultInput{ActualUsableG: []models.CookingComponent{{RecipeID: 1, QuantityG: "175"}, {RecipeID: 2, QuantityG: "100"}},
		OutputSources: map[string]string{"1": "packed", "2": "measured"}, RemainderG: map[string]string{"1": "0", "2": "0"},
		Packing: &models.CookingPackingInput{Lines: []models.CookingPackingLineInput{{ProductID: 90, Quantity: 2}}}}
	if err := validateProgressResults(run, j, input); err != nil {
		t.Fatal(err)
	}
	input.ActualUsableG[0].QuantityG = "200"
	if err := validateProgressResults(run, j, input); err == nil {
		t.Fatal("prior bulk counted twice")
	}
	input.ActualUsableG[0].QuantityG = "175"
	input.RemainderG["2"] = "1"
	input.ActualUsableG[1].QuantityG = "101"
	if err := validateProgressResults(run, j, input); err == nil {
		t.Fatal("measured load changed")
	}
	j.Counts["4-10"] = 2
	if err := validateProgress(run, j, nil, nil, now); err == nil {
		t.Fatal("prepacked units counted twice")
	}
}

func TestProgressDeferredUndo(t *testing.T) {
	now := time.Now().UTC()
	run, j := progressValidationFixture(now)
	run.Preparation.ByFlavor = true
	j.Counts = map[string]int{}
	j.FirstPack = nil
	j.Loads[2].Ended = &now
	next := j
	next.Loads = append([]models.ProgressLoad(nil), j.Loads...)
	next.Loads[2].Ended = nil
	if err := validateProgress(run, next, &j, nil, now); err != nil {
		t.Fatal(err)
	}
	j.FirstPack = &now
	j.Counts = map[string]int{"4-10": 1}
	if err := validateProgress(run, next, &j, nil, now); err == nil {
		t.Fatal("packing already started")
	}
}

func TestProgressDeferredPartialNeedsConfirmation(t *testing.T) {
	s, r, j := progressStore(t)
	r.WorkspaceID, r.UserID = s.WorkspaceID, s.UserID
	r.Preparation.ByFlavor = true
	if err := s.DB.Save(&r).Error; err != nil {
		t.Fatal(err)
	}
	j.Loads[0].Output = nil
	now := time.Now().UTC()
	j.FirstPack = &now
	j.Counts = map[string]int{"104-1": 1}
	if _, err := s.SaveProgress(r.ID, progressRequest(0, j)); err != nil {
		t.Fatal(err)
	}
	revision := uint(1)
	request := models.CookingResultInput{
		Version: r.Version, StockVersion: r.StockVersion, ProgressRevision: &revision, OperationID: uuid.NewString(),
		ActualUsableG: outputFixture(),
		OutputSources: map[string]string{"1": "packed", "2": "measured", "3": "measured"},
		RemainderG:    map[string]string{"1": "630", "2": "330", "3": "340"},
		Packing:       &models.CookingPackingInput{Lines: []models.CookingPackingLineInput{{ProductID: 101, Quantity: 1}}},
	}
	if _, err := s.Results(r.ID, request); err == nil {
		t.Fatal("posted a partial draft without confirmation")
	}
	request.ConfirmedCounts = j.Counts
	if _, err := s.Results(r.ID, request); err != nil {
		t.Fatal(err)
	}
}

func TestProgressDeferredOnlyConsumesReservedPriorBulk(t *testing.T) {
	s, r, j := progressStore(t)
	r.WorkspaceID, r.UserID = s.WorkspaceID, s.UserID
	r.Preparation.ByFlavor = true
	prior := models.CookingStockLot{WorkspaceID: s.WorkspaceID, Kind: "bulk", RecipeID: 1, Quantity: "400", Reserved: "50", Unit: "g"}
	packaged := models.CookingStockLot{WorkspaceID: s.WorkspaceID, Kind: "packaged", ProductID: 101, Quantity: "1", Reserved: "1", Unit: "pcs"}
	for _, lot := range []*models.CookingStockLot{&prior, &packaged} {
		if err := s.DB.Create(lot).Error; err != nil {
			t.Fatal(err)
		}
	}
	holds := []models.CookingStockAllocation{
		{WorkspaceID: s.WorkspaceID, RunID: r.ID, LotID: prior.ID, Quantity: "50", Kind: "source", State: "held"},
		{WorkspaceID: s.WorkspaceID, RunID: r.ID, LotID: packaged.ID, OrderID: 104, OrderItemID: 1, Quantity: "1", Kind: "order", State: "held"},
	}
	if err := s.DB.Create(&holds).Error; err != nil {
		t.Fatal(err)
	}
	r.PlanInput.StockUses = []models.CookingStockUse{{LotID: prior.ID, Quantity: "50"}, {LotID: packaged.ID, Quantity: "1"}}
	if err := s.DB.Save(&r).Error; err != nil {
		t.Fatal(err)
	}
	run, err := s.Run(r.ID)
	if err != nil || run.PrepackedUnits["104-1"] != 1 || run.HeldBulkG["1"] != "50.000" {
		t.Fatal(run.PrepackedUnits, run.HeldBulkG, err)
	}
	for i := range j.Loads {
		j.Loads[i].Output = nil
	}
	if _, err := s.SaveProgress(r.ID, progressRequest(0, j)); err != nil {
		t.Fatal(err)
	}
	revision := uint(1)
	request := models.CookingResultInput{
		Version: r.Version, StockVersion: r.StockVersion, ProgressRevision: &revision, OperationID: uuid.NewString(),
		ConfirmedCounts: map[string]int{"104-1": 3, "104-2": 2, "105-3": 2, "105-4": 2, "106-5": 2},
		ActualUsableG:   outputFixture(),
		OutputSources:   map[string]string{"1": "packed", "2": "packed", "3": "packed"},
		RemainderG:      map[string]string{"1": "30", "2": "30", "3": "40"},
		Packing:         &models.CookingPackingInput{Lines: []models.CookingPackingLineInput{{ProductID: 101, Quantity: 5}, {ProductID: 102, Quantity: 2}, {ProductID: 103, Quantity: 2}, {ProductID: 104, Quantity: 2}}},
	}
	request.ActualUsableG[0].QuantityG = "580"
	if _, err := s.Results(r.ID, request); err != nil {
		t.Fatal(err)
	}
	if err := s.DB.First(&prior, prior.ID).Error; err != nil || !equalProgressGrams(prior.Quantity, "350") || !equalProgressGrams(prior.Reserved, "0") {
		t.Fatal(prior, err)
	}
	var current models.CookingStockLot
	if err := s.DB.Where("workspace_id=? AND run_id=? AND recipe_id=? AND kind=?", s.WorkspaceID, r.ID, 1, "bulk").First(&current).Error; err != nil || !equalProgressGrams(current.Quantity, "30") {
		t.Fatal(current, err)
	}
}
