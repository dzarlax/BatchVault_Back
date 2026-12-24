package mcpserver

import (
	"context"
	"strings"
	"time"

	"mobile-backend-go/controllers"
	"mobile-backend-go/database"
	"mobile-backend-go/models"
)

const (
	defaultHistory = 5
	maxHistory     = 20
)

type clientDetails struct {
	clientView
	Address string `json:"address"`
	Source  string `json:"source"`
}

func viewClientDetails(c models.Client) clientDetails {
	return clientDetails{clientView: viewClient(c), Address: c.Address, Source: c.Source}
}

type getClientInput struct {
	ClientID uint `json:"client_id" jsonschema:"client ID from find_clients"`
	Orders   int  `json:"orders,omitempty" jsonschema:"how many recent orders to include, default 5, at most 20"`
}

type clientOrder struct {
	ID     uint        `json:"id"`
	Date   string      `json:"date"`
	Status string      `json:"status"`
	Lines  []orderLine `json:"lines"`
	Total  float64     `json:"total"`
}

type getClientOutput struct {
	Client     clientDetails `json:"client"`
	OrderCount int64         `json:"order_count" jsonschema:"number of all orders, including canceled ones"`
	Orders     []clientOrder `json:"orders" jsonschema:"recent orders, newest first"`
	Currency   string        `json:"currency"`
}

func getClient(ctx context.Context, s session, in getClientInput) (getClientOutput, error) {
	out := getClientOutput{Orders: []clientOrder{}, Currency: s.currency}
	if in.Orders < 0 {
		return out, invalidArgument("orders must not be negative")
	}
	limit := defaultHistory
	if in.Orders > 0 {
		limit = min(in.Orders, maxHistory)
	}
	workspaceID := s.actor.WorkspaceID
	db := database.DB.WithContext(ctx)
	var client models.Client
	if err := db.Where("id = ? AND workspace_id = ?", in.ClientID, workspaceID).First(&client).Error; err != nil {
		return out, err
	}
	out.Client = viewClientDetails(client)
	if err := db.Model(&models.Order{}).Where("workspace_id = ? AND client_id = ?", workspaceID, client.ID).Count(&out.OrderCount).Error; err != nil {
		return out, err
	}
	var orders []models.Order
	if err := orderQuery(ctx, workspaceID).Preload("Items.Product", "workspace_id = ?", workspaceID).
		Where("client_id = ?", client.ID).Order("date DESC, created_at DESC, id DESC").Limit(limit).Find(&orders).Error; err != nil {
		return out, err
	}
	for _, o := range orders {
		out.Orders = append(out.Orders, clientOrder{
			ID: o.ID, Date: o.Date.UTC().Format(dateLayout), Status: o.Status, Lines: viewLines(o.Items), Total: orderTotal(o.Items),
		})
	}
	return out, nil
}

type updateClientInput struct {
	ClientID  uint    `json:"client_id" jsonschema:"client ID from find_clients"`
	Name      *string `json:"name,omitempty" jsonschema:"first name"`
	Surname   *string `json:"surname,omitempty" jsonschema:"last name"`
	Telegram  *string `json:"telegram,omitempty" jsonschema:"Telegram handle"`
	Instagram *string `json:"instagram,omitempty" jsonschema:"Instagram handle"`
	Phone     *string `json:"phone,omitempty" jsonschema:"phone number"`
	Address   *string `json:"address,omitempty" jsonschema:"delivery address"`
	Source    *string `json:"source,omitempty" jsonschema:"how the client found the business"`
}

type updateClientOutput struct {
	Client clientDetails `json:"client"`
}

func updateClient(_ context.Context, s session, in updateClientInput) (updateClientOutput, error) {
	client, err := controllers.PatchClient(s.actor, in.ClientID, controllers.ClientPatch{
		Name: in.Name, Surname: in.Surname, Telegram: in.Telegram, Instagram: in.Instagram,
		Phone: in.Phone, Address: in.Address, Source: in.Source,
	})
	if err != nil {
		return updateClientOutput{}, err
	}
	return updateClientOutput{Client: viewClientDetails(client)}, nil
}

type changeLineInput struct {
	LineID   uint     `json:"line_id" jsonschema:"line ID from get_order"`
	Quantity *int     `json:"quantity,omitempty" jsonschema:"new number of units, positive"`
	Price    *float64 `json:"price,omitempty" jsonschema:"new sale price of one unit"`
}

type updateOrderInput struct {
	OrderID           uint              `json:"order_id" jsonschema:"order ID"`
	ExpectedUpdatedAt string            `json:"expected_updated_at" jsonschema:"updated_at from the latest get_order; the call is refused if the order changed since"`
	Date              *string           `json:"date,omitempty" jsonschema:"new order date, YYYY-MM-DD"`
	Comment           *string           `json:"comment,omitempty" jsonschema:"new note; an empty string clears it"`
	ChangeLines       []changeLineInput `json:"change_lines,omitempty" jsonschema:"saved lines to change"`
	RemoveLineIDs     []uint            `json:"remove_line_ids,omitempty" jsonschema:"saved lines to remove; at least one line must remain"`
	AddLines          []newLineInput    `json:"add_lines,omitempty" jsonschema:"products to add"`
}

func updateOrder(ctx context.Context, s session, in updateOrderInput) (orderView, error) {
	var out orderView
	expected, err := time.Parse(time.RFC3339Nano, in.ExpectedUpdatedAt)
	if err != nil {
		return out, invalidArgument("expected_updated_at must be the updated_at value from get_order")
	}
	if in.Date == nil && in.Comment == nil && len(in.ChangeLines)+len(in.RemoveLineIDs)+len(in.AddLines) == 0 {
		return out, invalidArgument("specify at least one change")
	}
	if len(in.ChangeLines) > maxOrderLines || len(in.RemoveLineIDs) > maxOrderLines || len(in.AddLines) > maxOrderLines {
		return out, invalidArgument("at most %d lines can be changed at once", maxOrderLines)
	}
	patch := controllers.OrderPatch{ExpectedUpdatedAt: expected, Remove: in.RemoveLineIDs}
	if in.Date != nil {
		date, err := parseDate("date", *in.Date)
		if err != nil {
			return out, err
		}
		if date.IsZero() {
			return out, invalidArgument("date must not be empty")
		}
		patch.Date = &date
	}
	if in.Comment != nil {
		comment := strings.TrimSpace(*in.Comment)
		patch.Comment = &comment
	}
	for _, line := range in.ChangeLines {
		if line.Quantity == nil && line.Price == nil {
			return out, invalidArgument("specify a quantity or a price for line %d", line.LineID)
		}
		if err := checkAmounts(line.Quantity, line.Price); err != nil {
			return out, err
		}
		patch.Change = append(patch.Change, controllers.OrderLinePatch{ID: line.LineID, Quantity: line.Quantity, Price: line.Price})
	}
	for _, line := range in.AddLines {
		if err := checkAmounts(&line.Quantity, line.Price); err != nil {
			return out, err
		}
		patch.Add = append(patch.Add, controllers.NewOrderLine{ProductID: line.ProductID, Quantity: line.Quantity, Price: line.Price})
	}
	if err := controllers.PatchOrder(s.actor, in.OrderID, patch); err != nil {
		return out, err
	}
	return getOrder(ctx, s, getOrderInput{OrderID: in.OrderID})
}
