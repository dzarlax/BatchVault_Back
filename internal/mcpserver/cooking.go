package mcpserver

import (
	"context"

	"mobile-backend-go/controllers"
	"mobile-backend-go/models"
)

type planCookingInput struct {
	OrderIDs []uint `json:"order_ids,omitempty" jsonschema:"plan only these orders, at most 100; omit for all new and in-progress orders"`
}

type blockedOrder struct {
	OrderID uint   `json:"order_id"`
	Code    string `json:"code"`
	Reason  string `json:"reason"`
}

type cookingFlavor struct {
	RecipeID   uint    `json:"recipe_id"`
	Name       string  `json:"name"`
	NeededG    string  `json:"needed_g" jsonschema:"finished grams still needed before using free stock"`
	ToCookG    string  `json:"to_cook_g" jsonschema:"finished grams left to cook after using free stock"`
	RawAmountG *string `json:"raw_amount_g,omitempty" jsonschema:"base ingredient to prepare for to_cook_g; absent when the recipe has no usable yield"`
}

type stockChoice struct {
	Name     string `json:"name"`
	Kind     string `json:"kind" jsonschema:"packaged or bulk"`
	Quantity string `json:"quantity"`
	Unit     string `json:"unit"`
}

type shoppingRow struct {
	Name      string `json:"name"`
	NeededG   string `json:"needed_g" jsonschema:"cleaned weight for the recipes"`
	PurchaseG string `json:"purchase_g" jsonschema:"weight to buy, including trimming loss"`
}

type activeRun struct {
	ID       uint   `json:"id"`
	Title    string `json:"title"`
	OrderIDs []uint `json:"order_ids"`
}

type planCookingOutput struct {
	OrderIDs      []uint          `json:"order_ids" jsonschema:"orders included in the plan"`
	HasMore       bool            `json:"has_more" jsonschema:"true when there are more than 100 open orders and only the oldest are included"`
	BlockedOrders []blockedOrder  `json:"blocked_orders" jsonschema:"orders left out of the plan and why"`
	Flavors       []cookingFlavor `json:"flavors"`
	StockToUse    []stockChoice   `json:"stock_to_use" jsonschema:"free finished stock counted in the plan; not reserved"`
	Shopping      []shoppingRow   `json:"shopping" jsonschema:"base ingredients only, without spices; raw ingredients already at home are not known"`
	ActiveRuns    []activeRun     `json:"active_runs" jsonschema:"cooking already started for some of these orders; the plan may count that food again"`
	Warnings      []string        `json:"warnings"`
}

func planCooking(_ context.Context, s session, in planCookingInput) (planCookingOutput, error) {
	out := planCookingOutput{
		OrderIDs: []uint{}, BlockedOrders: []blockedOrder{}, Flavors: []cookingFlavor{}, StockToUse: []stockChoice{},
		Shopping: []shoppingRow{}, ActiveRuns: []activeRun{}, Warnings: []string{},
	}
	overview, err := controllers.PlanCooking(s.actor, in.OrderIDs)
	if err != nil {
		return out, err
	}
	out.OrderIDs, out.HasMore = append(out.OrderIDs, overview.OrderIDs...), overview.More
	for _, b := range overview.Blocked {
		out.BlockedOrders = append(out.BlockedOrders, blockedOrder{OrderID: b.OrderID, Code: b.Code, Reason: b.Message})
	}
	needed := map[uint]string{}
	for _, f := range overview.Demand {
		needed[f.RecipeID] = f.TargetFinishedG
	}
	for _, f := range overview.Plan.Flavors {
		out.Flavors = append(out.Flavors, cookingFlavor{
			RecipeID: f.RecipeID, Name: f.Name, NeededG: needed[f.RecipeID], ToCookG: f.TargetFinishedG, RawAmountG: f.SuggestedMeatG,
		})
		out.Warnings = append(out.Warnings, issueTexts(f)...)
	}
	if overview.StockLimited {
		out.Warnings = append(out.Warnings, "More free stock exists than one plan can count, so the amounts to cook and buy may be too high")
	}
	for _, use := range overview.StockUses {
		lot := overview.Lots[use.LotID]
		out.StockToUse = append(out.StockToUse, stockChoice{Name: lot.Name, Kind: lot.Kind, Quantity: use.Quantity, Unit: lot.Unit})
	}
	for _, row := range overview.Plan.ShoppingList {
		out.Shopping = append(out.Shopping, shoppingRow{Name: row.Name, NeededG: row.QuantityG, PurchaseG: row.PurchaseG})
	}
	for _, run := range overview.ActiveRuns {
		out.ActiveRuns = append(out.ActiveRuns, activeRun{ID: run.ID, Title: run.Title, OrderIDs: run.OrderIDs})
	}
	return out, nil
}

func issueTexts(f models.CookingFlavorPlan) []string {
	texts := []string{}
	for _, issue := range f.Issues {
		texts = append(texts, f.Name+": "+issue.Message)
	}
	return texts
}
