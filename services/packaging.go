package services

import (
	"encoding/json"
	"math/big"
	"sort"

	"gorm.io/gorm"
	"mobile-backend-go/models"
)

func (s CookingService) packagingQuote(tx *gorm.DB, run uint, lines []models.CookingPackingLineInput, input *models.PackagingInput) (*models.PackagingSummary, error) {
	c, err := s.catalog(tx)
	if err != nil {
		return nil, err
	}
	quantities := map[uint]int{}
	for _, line := range lines {
		if line.Quantity == 0 {
			continue
		}
		if quantities[line.ProductID] != 0 {
			return nil, packagingError("Combine duplicate product lines")
		}
		quantities[line.ProductID] = line.Quantity
	}
	expected := map[uint]int{}
	var saved models.CookingRun
	if run != 0 {
		if err := tx.Select("plan").Where("id = ? AND workspace_id = ?", run, s.WorkspaceID).Find(&saved).Error; err != nil {
			return nil, err
		}
		for _, spec := range saved.Plan.Products {
			if spec.Configuration == nil || quantities[spec.ID] == 0 {
				continue
			}
			pieces := 0
			for _, part := range spec.Configuration.Portions {
				pieces += part.Count
			}
			if pieces < 1 || quantities[spec.ID] > 1000000000/pieces {
				return nil, packagingError("Invalid configured portion count")
			}
			expected[spec.ID] = pieces * quantities[spec.ID]
			// Only copy a single unambiguous material default. Mixed materials need confirmation.
			var defaults []models.PackagingDefault
			for _, d := range c.Defaults {
				if d.ProductID == spec.CatalogProductID {
					defaults = append(defaults, d)
				}
			}
			if len(defaults) == 1 {
				d := defaults[0]
				d.ProductID = spec.ID
				d.Count = pieces
				c.Defaults = append(c.Defaults, d)
			}
		}
	}
	if input == nil {
		input = &models.PackagingInput{}
		assigned := map[uint]bool{}
		for _, d := range c.Defaults {
			n := quantities[d.ProductID]
			if n == 0 {
				continue
			}
			if d.Count < 1 || n > 1000000000/d.Count {
				return nil, packagingError("Material count exceeds the supported range")
			}
			input.Rows = append(input.Rows, models.PackagingRow{ProductID: d.ProductID, MaterialID: d.MaterialID, Half: d.Half, Filled: n * d.Count})
			assigned[d.ProductID] = true
		}
		for id := range quantities {
			if !assigned[id] {
				input.Unrecorded = append(input.Unrecorded, id)
			}
		}
	}
	if len(input.Rows) > 10000 {
		return nil, packagingError("Too many material rows")
	}
	out := &models.PackagingSummary{Currency: c.Currency, Rows: []models.PackagingDetail{}, Unrecorded: append([]uint{}, input.Unrecorded...), Complete: len(input.Unrecorded) == 0}
	materials := map[uint]models.PackagingMaterial{}
	for _, m := range c.Materials {
		materials[m.ID] = m
	}
	skipped := map[uint]bool{}
	for _, id := range out.Unrecorded {
		if skipped[id] || quantities[id] == 0 {
			return nil, packagingError("Check unrecorded products")
		}
		skipped[id] = true
	}
	filled := map[uint]int{}
	type key struct {
		product, material uint
		half              bool
	}
	seen := map[key]bool{}
	total := new(big.Rat)
	for _, r := range input.Rows {
		k := key{r.ProductID, r.MaterialID, r.Half}
		if quantities[r.ProductID] == 0 || skipped[r.ProductID] || seen[k] || r.Filled < 0 || r.Spoiled < 0 || r.Filled > 1000000000 || r.Spoiled > 1000000000 || r.Filled+r.Spoiled == 0 {
			return nil, packagingError("Check material counts and duplicate rows")
		}
		seen[k] = true
		m, ok := materials[r.MaterialID]
		if !ok {
			return nil, cookingConflict("material_unavailable", "Refresh packaging materials and preview again")
		}
		pieces := big.NewRat(int64(r.Filled+r.Spoiled), 1)
		if r.Half {
			pieces.Quo(pieces, big.NewRat(2, 1))
		}
		detail := models.PackagingDetail{PackagingRow: r, Name: m.Name, UnitCost: m.UnitCost, Equivalents: pieces.FloatString(1)}
		if m.UnitCost == nil {
			out.Complete = false
		} else {
			price, err := ParseCostDecimal(*m.UnitCost)
			if err != nil {
				return nil, err
			}
			cost := new(big.Rat).Mul(price, pieces)
			total.Add(total, cost)
			text := cost.FloatString(5)
			detail.Cost = &text
		}
		out.Rows = append(out.Rows, detail)
		filled[r.ProductID] += r.Filled
		out.Filled += r.Filled
		out.Spoiled += r.Spoiled
	}
	for id := range quantities {
		if !skipped[id] && expected[id] != 0 && filled[id] != expected[id] {
			return nil, packagingError("Filled pieces must match configured portions. Review the split before packing")
		}
		if filled[id] == 0 && !skipped[id] {
			return nil, packagingError("Record at least one filled piece or explicitly skip this product")
		}
	}
	if out.Complete {
		value := total.FloatString(moneyScale(c.Currency))
		out.Total = &value
	}
	sort.Slice(out.Unrecorded, func(i, j int) bool { return out.Unrecorded[i] < out.Unrecorded[j] })
	sort.Slice(out.Rows, func(i, j int) bool {
		a, b := out.Rows[i], out.Rows[j]
		if a.ProductID != b.ProductID {
			return a.ProductID < b.ProductID
		}
		if a.MaterialID != b.MaterialID {
			return a.MaterialID < b.MaterialID
		}
		return !a.Half && b.Half
	})
	out.Quote = hashCooking([]any{"packaging-v1", s.WorkspaceID, run, quantities, out})
	return out, nil
}

func (s CookingService) savePackaging(tx *gorm.DB, run uint, op string, input models.CookingPackingInput) error {
	if input.Packaging == nil {
		return nil
	}
	if _, err := s.packagingCurrency(tx, true); err != nil {
		return err
	}
	summary, err := s.packagingQuote(tx, run, input.Lines, input.Packaging)
	if err != nil {
		return err
	}
	if input.Packaging.Quote != summary.Quote {
		return cookingConflict("stale_packaging", "Packaging changed. Preview again before saving")
	}
	byProduct := map[uint][]models.PackagingDetail{}
	for _, r := range summary.Rows {
		byProduct[r.ProductID] = append(byProduct[r.ProductID], r)
	}
	var records []models.PackagingUsage
	for _, line := range input.Lines {
		if line.Quantity == 0 {
			continue
		}
		records = append(records, models.PackagingUsage{WorkspaceID: s.WorkspaceID, OperationID: op, RunID: run, ProductID: line.ProductID, Currency: summary.Currency, Rows: byProduct[line.ProductID]})
	}
	// Store a single rounded total even when this operation spans multiple products.
	if len(records) == 0 {
		return packagingError("No finished units selected")
	}
	records[0].OperationTotal = summary.Total
	return tx.CreateInBatches(records, 250).Error
}

func (s CookingService) loadPackaging(tx *gorm.DB, run *models.CookingRun) error {
	var records []models.PackagingUsage
	if err := tx.Where("workspace_id = ? AND run_id = ?", s.WorkspaceID, run.ID).Order("product_id").Find(&records).Error; err != nil {
		return err
	}
	byOp := map[string][]models.PackagingUsage{}
	for _, r := range records {
		byOp[r.OperationID] = append(byOp[r.OperationID], r)
	}
	h := &models.PackagingHistory{Sessions: []models.PackagingSummary{}, Totals: map[string]string{}, Complete: true}
	for _, event := range run.Events {
		if event.Kind == "result" {
			var payload struct {
				Input struct {
					Packing *json.RawMessage `json:"packing"`
				}
			}
			if err := json.Unmarshal(event.Payload, &payload); err != nil {
				return err
			}
			if payload.Input.Packing == nil {
				continue
			}
		} else if event.Kind != "packing" {
			continue
		}
		summary := models.PackagingSummary{OperationID: event.OperationID, Rows: []models.PackagingDetail{}, Unrecorded: []uint{}}
		for _, record := range byOp[event.OperationID] {
			summary.Currency = record.Currency
			if record.OperationTotal != nil {
				summary.Total = record.OperationTotal
			}
			if len(record.Rows) == 0 {
				summary.Unrecorded = append(summary.Unrecorded, record.ProductID)
			}
			for _, row := range record.Rows {
				summary.Rows = append(summary.Rows, row)
				summary.Filled += row.Filled
				summary.Spoiled += row.Spoiled
			}
		}
		summary.Complete = summary.Total != nil
		if summary.Complete {
			total, err := ParseCostDecimal(*summary.Total)
			if err != nil {
				return err
			}
			if old, ok := h.Totals[summary.Currency]; ok {
				n, err := ParseCostDecimal(old)
				if err != nil {
					return err
				}
				total.Add(total, n)
			}
			h.Totals[summary.Currency] = total.FloatString(moneyScale(summary.Currency))
		} else {
			h.Complete = false
		}
		h.Filled += summary.Filled
		h.Spoiled += summary.Spoiled
		h.Sessions = append(h.Sessions, summary)
	}
	run.Packaging = h
	return nil
}
