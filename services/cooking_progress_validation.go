package services

import (
	"fmt"
	"maps"
	"math/big"
	"sort"
	"time"

	"github.com/google/uuid"
	"mobile-backend-go/models"
)

func progressInvalid(message string) error {
	return cookingError("invalid_progress", "journal", message)
}

// A dryer's expected finish time is only a reminder. An open load reserves
// its dryer until its actual completion, even when its timer has expired.
func checkDryerIntervals(next models.ProgressJournal, others []models.ProgressJournal) error {
	all := append([]models.ProgressLoad(nil), next.Loads...)
	for _, other := range others {
		if !other.Released {
			all = append(all, other.Loads...)
		}
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].Dryer != all[j].Dryer {
			return all[i].Dryer < all[j].Dryer
		}
		return all[i].Timer.Start.Before(all[j].Timer.Start)
	})
	var last *models.ProgressLoad
	for i := range all {
		load := &all[i]
		if load.Ended != nil && load.Ended.Equal(load.Timer.Start) {
			continue
		}
		if last != nil && last.Dryer == load.Dryer && (last.Ended == nil || last.Ended.After(load.Timer.Start)) {
			return cookingConflict("dryer_busy", "This dryer is already in use during that interval")
		}
		last = load
	}
	return nil
}

func validProgressTimer(t models.ProgressTimer, latest time.Time) bool {
	return !t.Start.IsZero() && !t.Start.After(latest) && t.Minutes >= 1 && t.Minutes <= 7*24*60
}

func equalProgressGrams(a, b string) bool {
	x, xe := stockNumber(a)
	y, ye := stockNumber(b)
	return xe == nil && ye == nil && x.Cmp(y) == 0
}

func unchangedLoad(before, after models.ProgressLoad) bool {
	if before.Recipe != after.Recipe || before.Dryer != after.Dryer || !equalProgressGrams(before.Grams, after.Grams) {
		return false
	}
	if before.Ended == nil {
		return true
	}
	return after.Ended != nil && before.Ended.Equal(*after.Ended) &&
		before.Timer.Start.Equal(after.Timer.Start) && before.Timer.Minutes == after.Timer.Minutes &&
		((before.Output == nil && after.Output == nil) || (before.Output != nil && after.Output != nil && equalProgressGrams(*before.Output, *after.Output)))
}

type progressBalance struct {
	remaining map[uint]*big.Rat
	output    map[uint]*big.Rat
	unweighed map[uint]*big.Rat
	packs     map[uint]int
}

func progressTotals(run models.CookingRun, journal models.ProgressJournal) (progressBalance, error) {
	b := progressBalance{map[uint]*big.Rat{}, map[uint]*big.Rat{}, map[uint]*big.Rat{}, map[uint]int{}}
	if run.State != "prepared" || run.Preparation == nil || run.Version != journal.Version || run.SourceSignature != journal.Signature {
		return b, cookingConflict("stale_progress", "The cooking run or its plan has changed")
	}
	for _, f := range run.Preparation.Flavors {
		amount, err := stockNumber(f.ActualMeatG)
		if err != nil {
			return b, err
		}
		b.remaining[f.RecipeID] = amount
		b.output[f.RecipeID] = new(big.Rat)
	}
	for _, load := range journal.Loads {
		amount, err := cookingRat(load.Grams, "loads.grams", false)
		if err != nil {
			return b, err
		}
		remaining := b.remaining[load.Recipe]
		if remaining == nil || amount.Cmp(remaining) > 0 {
			return b, progressInvalid("Load exceeds the prepared weight for its flavor")
		}
		remaining.Sub(remaining, amount)
		if load.Output != nil {
			output, err := cookingRat(*load.Output, "loads.output", true)
			if err != nil {
				return b, err
			}
			if output.Cmp(amount) > 0 {
				return b, progressInvalid("Output exceeds the load weight")
			}
			addRat(b.output, load.Recipe, output)
		} else if load.Ended != nil && run.Preparation.ByFlavor {
			addRat(b.unweighed, load.Recipe, amount)
		}
	}
	matched := 0
	for _, line := range run.Plan.OrderLines {
		count, ok := journal.Counts[fmt.Sprintf("%d-%d", line.OrderID, line.OrderItemID)]
		if !ok {
			continue
		}
		matched++
		if count < 0 || count > line.Quantity-run.PrepackedUnits[fmt.Sprintf("%d-%d", line.OrderID, line.OrderItemID)] || count > int(^uint(0)>>1)-b.packs[line.ProductID] {
			return b, progressInvalid("Packed count exceeds the ordered quantity")
		}
		if count > 0 {
			b.packs[line.ProductID] += count
		}
	}
	if matched != len(journal.Counts) {
		return b, progressInvalid("Unknown order line")
	}
	return b, nil
}

func validateProgress(run models.CookingRun, next models.ProgressJournal, old *models.ProgressJournal, others []models.ProgressJournal, now time.Time) error {
	if next.Marinade == nil || next.Loads == nil || next.Counts == nil {
		return progressInvalid("Include marinade timers, loads and packed counts")
	}
	b, err := progressTotals(run, next)
	if err != nil {
		return err
	}
	latest := now.Add(5 * time.Minute)
	required := 0
	for _, flavor := range run.Preparation.Flavors {
		weight, err := stockNumber(flavor.ActualMeatG)
		if err != nil {
			return err
		}
		if weight.Sign() > 0 {
			required++
			if !validProgressTimer(next.Marinade[flavor.RecipeID], latest) {
				return progressInvalid("Missing or invalid marinade timer")
			}
		}
	}
	if required == 0 || required != len(next.Marinade) {
		return progressInvalid("Unexpected marinade timer")
	}

	seen := make(map[uuid.UUID]models.ProgressLoad, len(next.Loads))
	for _, load := range next.Loads {
		id, err := uuid.Parse(load.ID)
		_, duplicate := seen[id]
		if err != nil || len(load.ID) != 36 || id == uuid.Nil || duplicate {
			return progressInvalid("Each load requires a unique UUID")
		}
		seen[id] = load
		if (load.Dryer != "large" && load.Dryer != "small") || !validProgressTimer(load.Timer, latest) {
			return progressInvalid("Invalid dryer or timer")
		}
		if (load.Output != nil && load.Ended == nil) || (load.Output == nil && load.Ended != nil && !run.Preparation.ByFlavor) || (load.Ended != nil && (load.Ended.Before(load.Timer.Start) || load.Ended.After(latest))) {
			return progressInvalid("Completed loads require a valid end time and output")
		}
	}
	if old != nil {
		for _, load := range old.Loads {
			id, err := uuid.Parse(load.ID)
			after := seen[id]
			if run.Preparation.ByFlavor && old.FirstPack == nil && next.FirstPack == nil && load.Ended != nil && load.Output == nil && after.Ended == nil && after.Output == nil && load.Timer.Start.Equal(after.Timer.Start) && load.Timer.Minutes == after.Timer.Minutes {
				// Undo only a deferred finish. Interval validation below prevents double occupancy.
				load.Ended = nil
			}
			if err != nil || !unchangedLoad(load, after) {
				return cookingConflict("load_changed", "Existing loads must be preserved")
			}
		}
	}
	if err := checkDryerIntervals(next, others); err != nil {
		return err
	}
	if (len(b.packs) > 0) != (next.FirstPack != nil) || next.FirstPack != nil && (next.FirstPack.IsZero() || next.FirstPack.After(latest)) {
		return progressInvalid("First packing time must match the packed counts")
	}
	available, err := b.capacity(run)
	if err != nil {
		return err
	}
	lines := make([]models.CookingPackingLineInput, 0, len(b.packs))
	for id, n := range b.packs {
		lines = append(lines, models.CookingPackingLineInput{ProductID: id, Quantity: n})
	}
	_, err = CalculateCookingPacking(run.Plan.Products, available, lines)
	return err
}

func validateProgressResults(run models.CookingRun, journal models.ProgressJournal, input models.CookingResultInput) error {
	b, err := progressTotals(run, journal)
	if err != nil {
		return err
	}
	for _, amount := range b.remaining {
		if amount.Sign() != 0 {
			return cookingConflict("progress_incomplete", "Some prepared weight is still marinating")
		}
	}
	for _, load := range journal.Loads {
		if load.Ended == nil || (load.Output == nil && !run.Preparation.ByFlavor) {
			return cookingConflict("progress_incomplete", "Finish all dryer loads before recording results")
		}
	}
	output, err := validateCookingOutput(run, input.ActualUsableG)
	if err != nil {
		return err
	}
	for _, row := range output {
		if !run.Preparation.ByFlavor && stockText(b.output[row.RecipeID]) != row.QuantityG {
			return cookingConflict("progress_mismatch", "Output differs from the completed dryer loads")
		}
	}
	packed := map[uint]int{}
	if input.Packing != nil {
		for _, line := range input.Packing.Lines {
			if packed[line.ProductID] != 0 || line.Quantity <= 0 || line.Quantity > b.packs[line.ProductID]-packed[line.ProductID] {
				return cookingConflict("progress_mismatch", "Packing differs from the saved counts")
			}
			packed[line.ProductID] += line.Quantity
		}
	}
	if !maps.Equal(b.packs, packed) {
		return cookingConflict("progress_mismatch", "Packing differs from the saved counts")
	}
	if run.Preparation.ByFlavor {
		return b.checkProvenance(run, input, output)
	}
	if input.OutputSources != nil || input.RemainderG != nil {
		return progressInvalid("Unexpected packing provenance")
	}
	return nil
}
