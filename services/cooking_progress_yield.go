package services

import (
	"fmt"
	"math/big"
	"strconv"

	"gorm.io/gorm"
	"mobile-backend-go/models"
)

// Coverage is read from current reservations, never from the client's plan.
func (s CookingService) packingCoverage(tx *gorm.DB, run *models.CookingRun) error {
	if run.Preparation == nil || !run.Preparation.ByFlavor || run.State != "prepared" {
		return nil
	}
	run.PrepackedUnits = map[string]int{}
	run.HeldBulkG = map[string]string{}
	ids := make([]uint, 0, len(run.Plan.OrderLines))
	for _, line := range run.Plan.OrderLines {
		ids = append(ids, line.OrderItemID)
	}
	type allocation struct {
		OrderID, OrderItemID, RecipeID uint
		Quantity, Kind                 string
	}
	var rows []allocation
	err := tx.Table("cooking_stock_allocations AS a").Select("a.order_id,a.order_item_id,l.recipe_id,a.quantity,a.kind").
		Joins("JOIN cooking_stock_lots AS l ON a.lot_id=l.id AND a.workspace_id=l.workspace_id").
		Where("a.workspace_id=? AND ((a.kind='order' AND a.order_item_id IN ? AND a.state IN ?) OR (a.kind='source' AND a.run_id=? AND a.state='held'))", s.WorkspaceID, ids, []string{"held", "consumed"}, run.ID).Find(&rows).Error
	if err != nil {
		return err
	}
	for _, row := range rows {
		n, err := stockNumber(row.Quantity)
		if err != nil {
			return err
		}
		if row.Kind == "order" {
			if !n.IsInt() {
				return progressInvalid("Expected whole packages in stock")
			}
			run.PrepackedUnits[fmt.Sprintf("%d-%d", row.OrderID, row.OrderItemID)] += int(n.Num().Int64())
		} else {
			key := fmt.Sprint(row.RecipeID)
			if old := run.HeldBulkG[key]; old != "" {
				v, e := stockNumber(old)
				if e != nil {
					return e
				}
				n.Add(n, v)
			}
			run.HeldBulkG[key] = stockText(n)
		}
	}
	return nil
}

// This upper bound only validates drafts. Unweighed loads never produce stock.
func (b progressBalance) capacity(run models.CookingRun) (map[uint]string, error) {
	available := map[uint]string{}
	for id, measured := range b.output {
		n := new(big.Rat).Set(measured)
		if unknown := b.unweighed[id]; unknown != nil {
			n.Add(n, unknown)
		}
		available[id] = stockText(n)
	}
	for key, amount := range run.HeldBulkG {
		recipe, err := strconv.ParseUint(key, 10, 64)
		if err != nil {
			return nil, err
		}
		id := uint(recipe)
		old := available[id]
		if old == "" {
			old = "0"
		}
		total, err := addStock(old, amount)
		if err != nil {
			return nil, err
		}
		available[id] = total
	}
	return available, nil
}

func (b progressBalance) checkProvenance(run models.CookingRun, input models.CookingResultInput, output []models.CookingComponent) error {
	if len(input.OutputSources) != len(output) || len(input.RemainderG) != len(output) {
		return progressInvalid("Confirm output and remainder for every flavor")
	}
	available, err := b.capacity(run)
	if err != nil {
		return err
	}
	packed := map[uint]*big.Rat{}
	if input.Packing != nil {
		if len(input.Packing.Sources) > 0 || len(input.Packing.ActualUsableG) > 0 {
			return progressInvalid("Use the run's reserved stock and one output total")
		}
		preview, err := CalculateCookingPacking(run.Plan.Products, available, input.Packing.Lines)
		if err != nil {
			return err
		}
		for _, row := range preview.Consumption {
			n, err := stockNumber(row.QuantityG)
			if err != nil {
				return err
			}
			if held := run.HeldBulkG[fmt.Sprint(row.RecipeID)]; held != "" {
				prior, err := stockNumber(held)
				if err != nil {
					return err
				}
				n.Sub(n, prior)
				if n.Sign() < 0 {
					n.SetInt64(0)
				}
			}
			packed[row.RecipeID] = n
		}
	}
	for _, row := range output {
		id := row.RecipeID
		key := fmt.Sprint(id)
		source := input.OutputSources[key]
		remainder, err := cookingRat(input.RemainderG[key], "remainder_g", true)
		if err != nil {
			return err
		}
		if source != "packed" && source != "measured" {
			return progressInvalid("Unknown output source")
		}
		if n := packed[id]; n != nil {
			remainder.Add(remainder, n)
		}
		total, err := stockNumber(row.QuantityG)
		if err != nil {
			return err
		}
		if total.Cmp(remainder) != 0 {
			return progressInvalid("Output must equal the current run's packed grams plus remainder")
		}
		delta := new(big.Rat).Sub(total, b.output[id])
		unknown := b.unweighed[id]
		if delta.Sign() < 0 || (unknown == nil && (delta.Sign() != 0 || source != "measured")) || (unknown != nil && delta.Cmp(unknown) > 0) {
			return progressInvalid("Output is inconsistent with completed loads")
		}
		if source == "packed" && (packed[id] == nil || packed[id].Sign() == 0) {
			return progressInvalid("Weigh the output when no new units were packed")
		}
	}
	return nil
}
