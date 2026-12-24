package mcpserver

import (
	"context"
	"strings"

	"gorm.io/gorm"

	"mobile-backend-go/database"
	"mobile-backend-go/models"
	"mobile-backend-go/services"
)

type productView struct {
	ID           uint    `json:"id"`
	Name         string  `json:"name"`
	ProductType  string  `json:"product_type"`
	Package      string  `json:"package" jsonschema:"package name"`
	Price        float64 `json:"price" jsonschema:"current catalog price"`
	Currency     string  `json:"currency"`
	CostComplete bool    `json:"cost_complete" jsonschema:"false means an order for this product will be refused"`
}

type findProductsInput struct {
	Query string `json:"query,omitempty" jsonschema:"part of a product name; empty lists all products"`
	Limit int    `json:"limit,omitempty" jsonschema:"maximum number of results, default 20, at most 100"`
}

type findProductsOutput struct {
	Products []productView `json:"products"`
	HasMore  bool          `json:"has_more" jsonschema:"true when more products match than were returned"`
}

func findProducts(ctx context.Context, s session, in findProductsInput) (findProductsOutput, error) {
	out := findProductsOutput{Products: []productView{}}
	limit, err := pageLimit(in.Limit)
	if err != nil {
		return out, err
	}
	workspaceID := s.actor.WorkspaceID
	query := strings.ToLower(strings.TrimSpace(in.Query))
	found := []models.Product{}
	err = database.CostingTransaction(database.DB.WithContext(ctx), true, func(tx *gorm.DB) error {
		var rows []models.Product
		if err := tx.Preload("Package", "workspace_id = ?", workspaceID).Where("workspace_id = ?", workspaceID).Order("id").Find(&rows).Error; err != nil {
			return err
		}
		found = found[:0]
		for _, row := range rows {
			if !strings.Contains(strings.ToLower(row.Name), query) {
				continue
			}
			if len(found) == limit {
				out.HasMore = true
				break
			}
			found = append(found, row)
		}
		return services.NewCosting(tx, workspaceID).AttachProducts(found)
	})
	if err != nil {
		return out, err
	}
	for _, p := range found {
		estimate := p.CostEstimate
		complete := p.CostMode == "" || p.CostMode == models.CostModeManual ||
			(estimate != nil && estimate.Status == "complete" && estimate.TotalCost != nil)
		out.Products = append(out.Products, productView{
			ID: p.ID, Name: p.Name, ProductType: p.ProductType, Package: p.Package.Name,
			Price: p.Price, Currency: s.currency, CostComplete: complete,
		})
	}
	return out, nil
}
