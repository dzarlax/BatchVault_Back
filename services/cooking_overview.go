package services

import (
	"errors"

	"gorm.io/gorm"
	"mobile-backend-go/constants"
	"mobile-backend-go/database"
	"mobile-backend-go/models"
)

const overviewOrderLimit = 100

// CookingOverviewRun is an active run that already includes some of the orders.
type CookingOverviewRun struct {
	ID       uint
	Title    string
	OrderIDs []uint
}

// CookingOverview shows what remains to be cooked after using free stock.
type CookingOverview struct {
	OrderIDs   []uint
	More       bool
	Blocked    []CookingBlocker
	Demand     []models.CookingFlavorPlan
	Plan       models.CookingPlan
	StockUses  []models.CookingStockUse
	Lots       map[uint]models.CookingStockLot
	ActiveRuns []CookingOverviewRun
	// StockLimited means more free stock exists than one plan can use.
	StockLimited bool
}

// Overview plans the given orders, or all new and in-progress ones, without saving
// anything. Orders that cannot be planned are reported instead of failing the rest.
func (s CookingService) Overview(orderIDs []uint) (CookingOverview, error) {
	var out CookingOverview
	err := database.CostingTransaction(s.DB, true, func(tx *gorm.DB) error {
		out = CookingOverview{Lots: map[uint]models.CookingStockLot{}}
		input := models.CookingPlanInput{OrderIDs: orderIDs, IncludeReady: len(orderIDs) > 0}
		if len(orderIDs) == 0 {
			if err := tx.Model(&models.Order{}).
				Where("workspace_id = ? AND status IN ?", s.WorkspaceID, []string{constants.OrderStatusNew, constants.OrderStatusInProgress}).
				Order("date ASC, id ASC").Limit(overviewOrderLimit+1).Pluck("id", &input.OrderIDs).Error; err != nil {
				return err
			}
			if len(input.OrderIDs) > overviewOrderLimit {
				input.OrderIDs, out.More = input.OrderIDs[:overviewOrderLimit], true
			}
		}
		quote, err := s.planUnblocked(tx, &input, &out)
		if err != nil || len(input.OrderIDs) == 0 {
			return err
		}
		out.OrderIDs = input.OrderIDs
		out.Demand = quote.Plan.Flavors
		for _, lot := range quote.Stock.Lots {
			out.Lots[lot.ID] = lot
		}
		// Each choice changes what the other lots can still cover, so plan again after it.
		for len(input.StockUses) < overviewOrderLimit {
			use, ok := nextStockUse(quote.StockOptions, input.StockUses, out.Lots)
			if !ok {
				break
			}
			input.StockUses = append(input.StockUses, use)
			if quote, err = s.loadPlan(tx, input); err != nil {
				return err
			}
		}
		if len(input.StockUses) == overviewOrderLimit {
			_, out.StockLimited = nextStockUse(quote.StockOptions, input.StockUses, out.Lots)
		}
		out.Plan, out.StockUses = quote.Plan, input.StockUses
		return s.overviewRuns(tx, quote.ActiveRuns, input.OrderIDs, &out)
	})
	return out, err
}

func (s CookingService) planUnblocked(tx *gorm.DB, input *models.CookingPlanInput, out *CookingOverview) (cookingQuote, error) {
	for len(input.OrderIDs) > 0 {
		quote, err := s.loadPlan(tx, *input)
		var blockers *CookingBlockers
		if !errors.As(err, &blockers) {
			var calculation *CookingCalculationError
			if !errors.As(err, &calculation) || calculation.Code == "too_many_rows" || calculation.Code == "invalid_order" {
				return quote, err
			}
			found, findErr := s.findBlockers(tx, *input)
			if findErr != nil {
				return quote, findErr
			}
			blockers = &CookingBlockers{Issues: found}
		}
		blocked := map[uint]bool{}
		for _, issue := range blockers.Issues {
			if issue.OrderID != 0 {
				blocked[issue.OrderID] = true
				out.Blocked = append(out.Blocked, issue)
			}
		}
		remaining := []uint{}
		for _, id := range input.OrderIDs {
			if !blocked[id] {
				remaining = append(remaining, id)
			}
		}
		if len(remaining) == len(input.OrderIDs) {
			return quote, err
		}
		input.OrderIDs = remaining
	}
	return cookingQuote{}, nil
}

// findBlockers plans orders one by one to find those behind an error without an order ID.
func (s CookingService) findBlockers(tx *gorm.DB, input models.CookingPlanInput) ([]CookingBlocker, error) {
	var found []CookingBlocker
	for _, id := range input.OrderIDs {
		one := input
		one.OrderIDs = []uint{id}
		_, err := s.loadPlan(tx, one)
		var calculation *CookingCalculationError
		if errors.As(err, &calculation) {
			issue := models.CookingIssue{Code: calculation.Code, Field: calculation.Field, Message: calculation.Message}
			found = append(found, CookingBlocker{CookingIssue: issue, Action: "review_order", OrderID: id})
		} else if err != nil {
			return nil, err
		}
	}
	return found, nil
}

// nextStockUse prefers ready packages over loose product.
func nextStockUse(options []models.CookingStockOption, used []models.CookingStockUse, lots map[uint]models.CookingStockLot) (models.CookingStockUse, bool) {
	taken := map[uint]bool{}
	for _, use := range used {
		taken[use.LotID] = true
	}
	for _, kind := range []string{"packaged", "bulk"} {
		for _, option := range options {
			quantity, err := stockNumber(option.MaxQuantity)
			if err == nil && quantity.Sign() > 0 && !taken[option.LotID] && lots[option.LotID].Kind == kind {
				return models.CookingStockUse{LotID: option.LotID, Quantity: option.MaxQuantity}, true
			}
		}
	}
	return models.CookingStockUse{}, false
}

func (s CookingService) overviewRuns(tx *gorm.DB, runs []models.CookingActiveRun, orderIDs []uint, out *CookingOverview) error {
	for _, run := range runs {
		row := CookingOverviewRun{ID: run.ID, Title: run.Title}
		if err := tx.Model(&models.CookingRunOrder{}).Distinct().
			Where("workspace_id = ? AND run_id = ? AND order_id IN ?", s.WorkspaceID, run.ID, orderIDs).
			Order("order_id").Pluck("order_id", &row.OrderIDs).Error; err != nil {
			return err
		}
		out.ActiveRuns = append(out.ActiveRuns, row)
	}
	return nil
}
