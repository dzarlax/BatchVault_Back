package services

import (
	"time"

	"gorm.io/gorm"
	"mobile-backend-go/models"
)

type cookingQuote struct {
	models.CookingPlanPreview
	catalogSignature string
}

func cookingDate(value string, fallback time.Time) (time.Time, error) {
	if value == "" {
		return fallback, nil
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02"} {
		if date, err := time.Parse(layout, value); err == nil {
			return date, nil
		}
	}
	return time.Time{}, cookingError("invalid_date", "date", "Use an ISO calendar date or RFC3339 timestamp")
}

func baseSelectionIssue(id uint) models.CookingIssue {
	return models.CookingIssue{Code: "base_selection_required", Message: "Choose exactly one mass-based base ingredient", Field: "base_recipe_ingredient_id", RecipeID: id}
}

// Preserve the original gross fingerprint, including the old warning for
// resolved multiple bases. Preparation and older servers still compare it.
func cookingCatalogSignature(plan models.CookingPlan, input models.CookingPlanInput) string {
	plan.Flavors = append([]models.CookingFlavorPlan(nil), plan.Flavors...)
	plan.Issues = []models.CookingIssue{}
	for i, f := range plan.Flavors {
		if len(recipeBaseRows(f.RecipeSnapshot)) != 1 {
			issues := []models.CookingIssue{baseSelectionIssue(f.RecipeID)}
			for _, issue := range f.Issues {
				if issue.Code != "base_missing" && issue.Code != "base_selection_required" {
					issues = append(issues, issue)
				}
			}
			plan.Flavors[i].Issues = issues
		}
		plan.Issues = append(plan.Issues, plan.Flavors[i].Issues...)
	}
	return hashCooking(struct {
		Plan   models.CookingPlan
		Orders []uint
		Extras []models.CookingExtraInput
	}{plan, input.OrderIDs, input.Extras})
}

// Only called after validating quantities. Include both lot identity and net
// results because different lots can satisfy the same demand.
func cookingPreviewSignature(workspace, run uint, input models.CookingPlanInput, plan models.CookingPlan) string {
	uses := append([]models.CookingStockUse(nil), input.StockUses...)
	for i, u := range uses {
		q, _ := stockNumber(u.Quantity)
		uses[i].Quantity = stockText(q)
	}
	// Preserve use order because it determines which order gets each package lot.
	extras := append([]models.CookingExtraInput(nil), input.Extras...)
	for i, x := range extras {
		q, _ := stockNumber(x.FinishedG)
		extras[i].FinishedG = stockText(q)
	}
	return hashCooking(struct {
		Version        string
		Workspace, Run uint
		Uses           []models.CookingStockUse
		Extras         []models.CookingExtraInput
		Plan           models.CookingPlan
	}{"cooking-preview-v2", workspace, run, uses, extras, plan})
}

type CookingBlocker struct {
	models.CookingIssue
	Action      string `json:"action"`
	OrderID     uint   `json:"order_id,omitempty"`
	OrderItemID uint   `json:"order_item_id,omitempty"`
	PackageID   uint   `json:"package_id,omitempty"`
}

type CookingBlockers struct {
	Issues []CookingBlocker
	Cause  error
}

func (e *CookingBlockers) Error() string { return e.Cause.Error() }
func (e *CookingBlockers) Unwrap() error { return e.Cause }
func (e *CookingBlockers) add(b CookingBlocker) {
	if len(e.Issues) == 0 {
		e.Cause = cookingError(b.Code, b.Field, b.Message)
	}
	e.Issues = append(e.Issues, b)
}

func requireCookingBases(plan models.CookingPlan) error {
	var failures CookingBlockers
	for _, f := range plan.Flavors {
		if f.BaseRecipeIngredientID != 0 {
			continue
		}
		for _, issue := range f.Issues {
			if issue.Code == "base_selection_required" || issue.Code == "base_missing" {
				action := "edit_recipe"
				if issue.Code == "base_selection_required" {
					action = "select_base"
				}
				failures.add(CookingBlocker{CookingIssue: issue, Action: action})
			}
		}
	}
	if len(failures.Issues) > 0 {
		return &failures
	}
	return nil
}

func checkCookingOrders(ids []uint, orders []models.Order, products []models.Product, recipes []models.Recipe) error {
	var failures CookingBlockers
	found := map[uint]bool{}
	for _, o := range orders {
		found[o.ID] = true
	}
	for _, id := range ids {
		if !found[id] {
			failures.add(CookingBlocker{CookingIssue: models.CookingIssue{Code: "not_found", Field: "order_ids", Message: "Selected order is unavailable"}, OrderID: id, Action: "review_order"})
		}
	}
	missing := len(failures.Issues) > 0
	changed := false
	ps := map[uint]models.Product{}
	rs := map[uint]models.Recipe{}
	for _, p := range products {
		ps[p.ID] = p
	}
	for _, r := range recipes {
		rs[r.ID] = r
	}
	for _, o := range orders {
		b := CookingBlocker{OrderID: o.ID, Action: "review_order"}
		if o.Status == "finished" || o.Status == "canceled" {
			changed = true
			b.CookingIssue = models.CookingIssue{Code: "order_changed", Field: "order_ids", Message: "Select unfinished, non-canceled orders"}
			failures.add(b)
			continue
		}
		if len(o.Items) == 0 {
			b.CookingIssue = models.CookingIssue{Code: "empty_order", Field: "order_ids", Message: "Add products to this order"}
			failures.add(b)
		}
		for _, item := range o.Items {
			line := b
			line.OrderItemID = item.ID
			if item.Quantity <= 0 {
				line.CookingIssue = models.CookingIssue{Code: "invalid_quantity", Field: "items.quantity", Message: "Order quantity must be a positive integer"}
				failures.add(line)
			}
			p, ok := ps[item.ProductID]
			if !ok {
				line.CookingIssue = models.CookingIssue{Code: "unknown_product", Field: "items.product_id", Message: "Order references an unknown product"}
				failures.add(line)
				continue
			}
			line.ProductID = p.ID
			line.Action = "edit_product"
			_, err := componentRecipeWeights(p, ps, rs)
			if err != nil {
				invalid, ok := err.(*CookingCalculationError)
				if !ok {
					return err
				}
				line.Code, line.Field, line.Message = invalid.Code, invalid.Field, invalid.Message
				if line.Field == "package_id" || line.Field == "package.net_weight_g" {
					if p.Package.ID != 0 {
						line.Action = "edit_package"
						line.PackageID = p.Package.ID
					}
					failures.add(line)
					continue
				}
				failures.add(line)
			}
			if p.Package.NetWeightG == nil {
				line.Code, line.Field, line.Message = "package_weight_missing", "package_id", "Product package net weight is required"
				if p.Package.ID != 0 {
					line.Action = "edit_package"
					line.PackageID = p.Package.ID
				}
				failures.add(line)
			}
		}
	}
	if missing {
		failures.Cause = gorm.ErrRecordNotFound
	} else if changed {
		failures.Cause = cookingConflict("order_changed", "Select unfinished, non-canceled orders")
	}
	if failures.Cause != nil {
		return &failures
	}
	return nil
}
