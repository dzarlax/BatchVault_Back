package services

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"mobile-backend-go/models"
)

func progressValidationFixture(now time.Time) (models.CookingRun, models.ProgressJournal) {
	run := models.CookingRun{
		State: "prepared", Version: 3, SourceSignature: "frozen",
		Preparation: &models.CookingPreparation{Flavors: []models.CookingPreparedFlavor{
			{RecipeID: 1, ActualMeatG: "1387"}, {RecipeID: 2, ActualMeatG: "1000"},
		}},
		Plan: models.CookingPlan{
			Products: []models.CookingProductSnapshot{
				{ID: 90, Components: []models.CookingComponent{{RecipeID: 1, QuantityG: "100"}, {RecipeID: 2, QuantityG: "50"}}},
			},
			OrderLines: []models.CookingOrderLine{{OrderID: 4, OrderItemID: 10, ProductID: 90, Quantity: 2}, {OrderID: 5, OrderItemID: 15, ProductID: 90, Quantity: 2}},
		},
	}
	timer := models.ProgressTimer{Start: now.Add(-7 * time.Hour), Minutes: 300}
	end := now.Add(-time.Hour)
	first := now.Add(-30 * time.Minute)
	a, b := "200", "100"
	journal := models.ProgressJournal{Version: 3, Signature: "frozen", Marinade: map[uint]models.ProgressTimer{1: timer, 2: timer},
		Loads: []models.ProgressLoad{
			{ID: uuid.NewString(), Recipe: 1, Grams: "800", Dryer: "large", Timer: timer, Ended: &end, Output: &a},
			{ID: uuid.NewString(), Recipe: 2, Grams: "1000", Dryer: "small", Timer: timer, Ended: &end, Output: &b},
			{ID: uuid.NewString(), Recipe: 1, Grams: "587", Dryer: "large", Timer: models.ProgressTimer{Start: end, Minutes: 300}},
		}, Counts: map[string]int{"4-10": 1, "5-15": 1}, FirstPack: &first}
	return run, journal
}

func TestProgressValidationJournal(t *testing.T) {
	now := time.Now().UTC()
	for _, tc := range []struct {
		name   string
		change func(*models.ProgressJournal)
	}{
		{"amount_exceeds_remaining", func(j *models.ProgressJournal) { j.Loads[2].Grams = "587.001" }},
		{"precision", func(j *models.ProgressJournal) { j.Loads[2].Grams = "587.0001" }},
		{"other_recipe", func(j *models.ProgressJournal) { j.Loads[2].Recipe = 99 }},
		{"negative", func(j *models.ProgressJournal) { j.Loads[2].Grams = "-1" }},
		{"duplicate_id", func(j *models.ProgressJournal) { j.Loads[2].ID = j.Loads[0].ID }},
		{"malformed_id", func(j *models.ProgressJournal) { j.Loads[2].ID = "invalid" }},
		{"missing_timer", func(j *models.ProgressJournal) { delete(j.Marinade, 1) }},
		{"invalid_timer", func(j *models.ProgressJournal) { j.Loads[2].Timer.Minutes = 0 }},
		{"future", func(j *models.ProgressJournal) { j.Loads[2].Timer.Start = now.Add(time.Hour) }},
		{"reverse_time", func(j *models.ProgressJournal) { j.Loads[0].Timer.Start = now }},
		{"invalid_device", func(j *models.ProgressJournal) { j.Loads[1].Dryer = "other" }},
		{"same_device_overlap", func(j *models.ProgressJournal) { j.Loads[1].Dryer = "large" }},
		{"unknown_order", func(j *models.ProgressJournal) { j.Counts["1-10"] = 1 }},
		{"out_of_range", func(j *models.ProgressJournal) { j.Counts["4-10"] = -1 }},
		{"unpacked", func(j *models.ProgressJournal) { j.FirstPack = nil }},
		{"no_output", func(j *models.ProgressJournal) { j.Loads[1].Output = nil }},
		{"not_ended", func(j *models.ProgressJournal) { j.Loads[1].Ended = nil }},
		{"excess_output", func(j *models.ProgressJournal) { *j.Loads[1].Output = "1000.001" }},
		{"partial_shortage", func(j *models.ProgressJournal) { *j.Loads[1].Output = "99.999" }},
		{"counts_exceed_available", func(j *models.ProgressJournal) { j.Counts["4-10"] = 2 }},
		{"version", func(j *models.ProgressJournal) { j.Version++ }},
		{"signature", func(j *models.ProgressJournal) { j.Signature = "other" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run, j := progressValidationFixture(now)
			tc.change(&j)
			if err := validateProgress(run, j, nil, nil, now); err == nil {
				t.Fatal("invalid journal accepted")
			}
		})
	}
}

func TestProgressValidationPreserveHistoryAndOccupancy(t *testing.T) {
	now := time.Now().UTC()
	run, j := progressValidationFixture(now)
	if err := validateProgress(run, j, nil, nil, now); err != nil {
		t.Fatal(err)
	}
	old := j
	j.Loads = append([]models.ProgressLoad(nil), old.Loads...)
	j.Loads[2].Timer.Minutes = 15
	if err := validateProgress(run, j, &old, nil, now); err != nil {
		t.Fatal(err)
	}
	other := models.ProgressJournal{Loads: []models.ProgressLoad{{ID: uuid.NewString(), Dryer: "large", Timer: models.ProgressTimer{Start: now}}}}
	if err := validateProgress(run, j, &old, []models.ProgressJournal{other}, now); err == nil {
		t.Fatal("timed-out load was auto-released")
	}
	j.Loads[1].Timer.Minutes++
	if err := validateProgress(run, j, &old, nil, now); err == nil {
		t.Fatal("changed a completed timer")
	}
	j.Loads = j.Loads[:1]
	j.Counts = map[string]int{}
	j.FirstPack = nil
	if err := validateProgress(run, j, &old, nil, now); err == nil {
		t.Fatal("erased loads")
	}
}

func TestProgressValidationFinal(t *testing.T) {
	now := time.Now().UTC()
	run, j := progressValidationFixture(now)
	input := models.CookingResultInput{ActualUsableG: []models.CookingComponent{{RecipeID: 1, QuantityG: "200.0"}, {RecipeID: 2, QuantityG: "100"}},
		Packing: &models.CookingPackingInput{Lines: []models.CookingPackingLineInput{{ProductID: 90, Quantity: 2}}}}
	if err := validateProgressResults(run, j, input); err == nil {
		t.Fatal("accepted incomplete load")
	}
	zero := "0"
	j.Loads[2].Output = &zero
	j.Loads[2].Ended = &now
	if err := validateProgressResults(run, j, input); err != nil {
		t.Fatal(err)
	}
	input.ActualUsableG[0].QuantityG = "201"
	if err := validateProgressResults(run, j, input); err == nil {
		t.Fatal("changed yield")
	}
	input.ActualUsableG[0].QuantityG = "200"
	input.Packing.Lines[0].Quantity = 1
	if err := validateProgressResults(run, j, input); err == nil {
		t.Fatal("changed counts")
	}
	input.Packing = nil
	if err := validateProgressResults(run, j, input); err == nil {
		t.Fatal("omitted counts")
	}
	j.Loads = j.Loads[:2]
	if err := validateProgressResults(run, j, input); err == nil {
		t.Fatal("omitted remaining raw weight")
	}
}
