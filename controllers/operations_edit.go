package controllers

import (
	"errors"
	"math"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"mobile-backend-go/database"
	"mobile-backend-go/models"
	"mobile-backend-go/services"
)

// OrderLinePatch changes one saved line. Nil fields stay as they are.
type OrderLinePatch struct {
	ID       uint
	Quantity *int
	Price    *float64
}

// OrderPatch changes parts of an order. Nil and empty fields stay as they are.
type OrderPatch struct {
	ExpectedUpdatedAt time.Time
	Date              *time.Time
	Comment           *string
	Change            []OrderLinePatch
	Remove            []uint
	Add               []NewOrderLine
}

// ClientPatch changes parts of a client. Nil fields stay as they are.
type ClientPatch struct {
	Name, Surname, Telegram, Instagram, Phone, Address, Source *string
}

// PatchOrder applies the patch through the same rules as a full order update.
func PatchOrder(actor Actor, orderID uint, patch OrderPatch) error {
	var order models.Order
	if err := database.DB.Preload("Items", func(db *gorm.DB) *gorm.DB { return db.Order("id") }).
		Where("id = ? AND workspace_id = ?", orderID, actor.WorkspaceID).First(&order).Error; err != nil {
		return err
	}
	// Checked again under the order lock, so changes after this read are also caught.
	if !patch.ExpectedUpdatedAt.Equal(order.UpdatedAt) {
		return errOrderChanged()
	}
	input := costedOrderInput{ExpectedUpdatedAt: &patch.ExpectedUpdatedAt, ClientID: order.ClientID, Status: order.Status, Comment: order.Comment}
	if patch.Date != nil {
		input.Date = *patch.Date
	}
	if patch.Comment != nil {
		input.Comment = *patch.Comment
	}
	saved, removed, changes := map[uint]bool{}, map[uint]bool{}, map[uint]OrderLinePatch{}
	for _, item := range order.Items {
		saved[item.ID] = true
	}
	for _, id := range patch.Remove {
		if !saved[id] || removed[id] {
			return badCostInput("Lines to remove must be unique and belong to this order")
		}
		removed[id] = true
	}
	for _, change := range patch.Change {
		if _, repeated := changes[change.ID]; repeated || !saved[change.ID] || removed[change.ID] {
			return badCostInput("Lines to change must be unique, belong to this order and not be removed")
		}
		changes[change.ID] = change
	}
	for _, item := range order.Items {
		if removed[item.ID] {
			continue
		}
		row := orderItemInput{ID: item.ID, ProductID: item.ProductID, Quantity: item.Quantity}
		price := item.Price
		if change, ok := changes[item.ID]; ok {
			if change.Quantity != nil {
				row.Quantity = *change.Quantity
			}
			if change.Price != nil {
				price = *change.Price
			}
		}
		if err := setSalePrice(&row, price); err != nil {
			return err
		}
		input.Items = append(input.Items, row)
	}
	for _, line := range patch.Add {
		row := orderItemInput{ProductID: line.ProductID, Quantity: line.Quantity, newLine: true}
		var product models.Product
		if err := database.DB.Select("id", "price").Where("id = ? AND workspace_id = ?", line.ProductID, actor.WorkspaceID).Take(&product).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return badCostInput("Invalid product ID or product does not belong to workspace")
			}
			return err
		}
		price := product.Price
		if line.Price != nil {
			price = *line.Price
		}
		if err := setSalePrice(&row, price); err != nil {
			return err
		}
		input.Items = append(input.Items, row)
	}
	if err := validOrderInput(&input, false); err != nil {
		return err
	}
	return updateOrder(actor, orderID, input)
}

func setSalePrice(row *orderItemInput, value float64) error {
	if value < 0 || math.IsNaN(value) || math.IsInf(value, 0) {
		return badCostInput("Sale price must be a finite non-negative number")
	}
	price := orderSalePrice(value)
	row.Price = &price
	return nil
}

// PatchClient changes the given client fields and returns the saved client.
func PatchClient(actor Actor, clientID uint, patch ClientPatch) (models.Client, error) {
	changes := map[string]any{}
	for column, value := range map[string]*string{
		"name": patch.Name, "surname": patch.Surname, "telegram": patch.Telegram, "instagram": patch.Instagram,
		"phone": patch.Phone, "address": patch.Address, "source": patch.Source,
	} {
		if value == nil {
			continue
		}
		text := strings.TrimSpace(*value)
		if text == "" && (column == "name" || column == "surname") {
			return models.Client{}, badCostInput("Client name and surname cannot be empty")
		}
		changes[column] = text
	}
	if len(changes) == 0 {
		return models.Client{}, badCostInput("Specify at least one client field to change")
	}
	var client models.Client
	err := database.DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND workspace_id = ?", clientID, actor.WorkspaceID).First(&client).Error; err != nil {
			return err
		}
		return tx.Model(&client).Updates(changes).Error
	})
	return client, err
}

// PlanCooking previews production for open orders without saving anything.
func PlanCooking(actor Actor, orderIDs []uint) (services.CookingOverview, error) {
	if !CookingEnabled() {
		return services.CookingOverview{}, costConflict("cooking_disabled", "Cooking is not enabled on this server")
	}
	return services.CookingService{DB: database.DB, WorkspaceID: actor.WorkspaceID, UserID: actor.UserID}.Overview(orderIDs)
}
