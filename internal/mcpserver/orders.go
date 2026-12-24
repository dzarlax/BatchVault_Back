package mcpserver

import (
	"context"
	"strings"
	"time"

	"gorm.io/gorm"

	"mobile-backend-go/controllers"
	"mobile-backend-go/database"
	"mobile-backend-go/models"
)

// The amount limits only keep totals representable; they are far above real orders.
const (
	maxOrderLines = 100
	maxQuantity   = 1_000_000
	maxPrice      = 1e9
)

// orderQuery loads orders with their lines and live related rows of one workspace.
func orderQuery(ctx context.Context, workspaceID uint) *gorm.DB {
	return database.DB.WithContext(ctx).Where("workspace_id = ?", workspaceID).
		Preload("Client", "workspace_id = ?", workspaceID).
		Preload("Items", func(db *gorm.DB) *gorm.DB { return db.Order("id") })
}

func clientName(c models.Client) string { return strings.TrimSpace(c.Name + " " + c.Surname) }

func orderTotal(items []models.OrderItem) float64 {
	total := 0.0
	for _, item := range items {
		total += item.Price * float64(item.Quantity)
	}
	return money(total)
}

type listOrdersInput struct {
	Status   string `json:"status,omitempty" jsonschema:"only orders with this status"`
	ClientID uint   `json:"client_id,omitempty" jsonschema:"only orders of this client"`
	DateFrom string `json:"date_from,omitempty" jsonschema:"first order date to include, YYYY-MM-DD (UTC)"`
	DateTo   string `json:"date_to,omitempty" jsonschema:"last order date to include, YYYY-MM-DD (UTC)"`
	Limit    int    `json:"limit,omitempty" jsonschema:"maximum number of results, default 20, at most 100"`
}

type orderSummary struct {
	ID         uint    `json:"id"`
	Date       string  `json:"date"`
	Status     string  `json:"status"`
	ClientID   uint    `json:"client_id"`
	ClientName string  `json:"client_name" jsonschema:"empty when the client is archived"`
	ItemCount  int     `json:"item_count" jsonschema:"number of order lines"`
	Total      float64 `json:"total"`
}

type listOrdersOutput struct {
	Orders  []orderSummary `json:"orders"`
	HasMore bool           `json:"has_more" jsonschema:"true when more orders match than were returned"`
}

func listOrders(ctx context.Context, s session, in listOrdersInput) (listOrdersOutput, error) {
	out := listOrdersOutput{Orders: []orderSummary{}}
	limit, err := pageLimit(in.Limit)
	if err != nil {
		return out, err
	}
	from, err := parseDate("date_from", in.DateFrom)
	if err != nil {
		return out, err
	}
	to, err := parseDate("date_to", in.DateTo)
	if err != nil {
		return out, err
	}
	query := orderQuery(ctx, s.actor.WorkspaceID)
	if in.Status != "" {
		query = query.Where("status = ?", in.Status)
	}
	if in.ClientID != 0 {
		query = query.Where("client_id = ?", in.ClientID)
	}
	if !from.IsZero() {
		query = query.Where("date >= ?", from)
	}
	if !to.IsZero() {
		query = query.Where("date < ?", to.AddDate(0, 0, 1))
	}
	var rows []models.Order
	if err := query.Order("date DESC, created_at DESC, id DESC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return out, err
	}
	if len(rows) > limit {
		rows, out.HasMore = rows[:limit], true
	}
	for _, o := range rows {
		out.Orders = append(out.Orders, orderSummary{
			ID: o.ID, Date: o.Date.UTC().Format(dateLayout), Status: o.Status, ClientID: o.ClientID,
			ClientName: clientName(o.Client), ItemCount: len(o.Items), Total: orderTotal(o.Items),
		})
	}
	return out, nil
}

type orderLine struct {
	LineID      uint    `json:"line_id"`
	ProductID   uint    `json:"product_id"`
	ProductName string  `json:"product_name"`
	Quantity    int     `json:"quantity"`
	Price       float64 `json:"price" jsonschema:"sale price of one unit"`
	LineTotal   float64 `json:"line_total"`
	Customized  bool    `json:"customized" jsonschema:"true when portions or flavors were chosen for this line; create_order and update_order cannot reproduce that choice"`
}

type orderView struct {
	ID             uint        `json:"id"`
	Date           string      `json:"date"`
	UpdatedAt      string      `json:"updated_at" jsonschema:"pass to update_order as expected_updated_at"`
	Status         string      `json:"status"`
	Comment        string      `json:"comment"`
	ClientID       uint        `json:"client_id"`
	ClientName     string      `json:"client_name" jsonschema:"empty when the client is archived"`
	ClientArchived bool        `json:"client_archived"`
	Currency       string      `json:"currency"`
	Lines          []orderLine `json:"lines"`
	Total          float64     `json:"total"`
}

type getOrderInput struct {
	OrderID uint `json:"order_id" jsonschema:"order ID"`
}

func getOrder(ctx context.Context, s session, in getOrderInput) (orderView, error) {
	workspaceID := s.actor.WorkspaceID
	var order models.Order
	err := orderQuery(ctx, workspaceID).
		Preload("Items.Product", "workspace_id = ?", workspaceID).
		Where("id = ?", in.OrderID).First(&order).Error
	if err != nil {
		return orderView{}, err
	}
	return viewOrder(ctx, s, order)
}

func viewOrder(ctx context.Context, s session, order models.Order) (orderView, error) {
	view := orderView{
		ID: order.ID, Date: order.Date.UTC().Format(dateLayout), UpdatedAt: order.UpdatedAt.Format(time.RFC3339Nano), Status: order.Status, Comment: order.Comment,
		ClientID: order.ClientID, ClientName: clientName(order.Client), Currency: s.currency,
		Total: orderTotal(order.Items),
	}
	if order.Client.ID == 0 {
		var archived int64
		err := database.DB.WithContext(ctx).Unscoped().Model(&models.Client{}).
			Where("id = ? AND workspace_id = ? AND deleted_at IS NOT NULL", order.ClientID, s.actor.WorkspaceID).Count(&archived).Error
		if err != nil {
			return orderView{}, err
		}
		view.ClientArchived = archived > 0
	}
	view.Lines = viewLines(order.Items)
	return view, nil
}

func viewLines(items []models.OrderItem) []orderLine {
	lines := []orderLine{}
	for _, item := range items {
		lines = append(lines, orderLine{
			LineID: item.ID, Customized: item.Configuration != nil,
			ProductID: item.ProductID, ProductName: productName(item), Quantity: item.Quantity,
			Price: item.Price, LineTotal: money(item.Price * float64(item.Quantity)),
		})
	}
	return lines
}

// productName falls back to the name saved with the order when the product was archived.
func productName(item models.OrderItem) string {
	if item.Product.ID == 0 && item.CostSnapshot != nil && item.CostSnapshot.Provenance != nil {
		return item.CostSnapshot.Provenance.ProductName
	}
	return item.Product.Name
}

func checkAmounts(quantity *int, price *float64) error {
	if (quantity != nil && *quantity > maxQuantity) || (price != nil && *price > maxPrice) {
		return invalidArgument("quantity must not exceed %d and price must not exceed %.0f", maxQuantity, maxPrice)
	}
	return nil
}

type newLineInput struct {
	ProductID uint     `json:"product_id" jsonschema:"product ID from find_products"`
	Quantity  int      `json:"quantity" jsonschema:"number of units, positive"`
	Price     *float64 `json:"price,omitempty" jsonschema:"sale price of one unit; omit to use the current catalog price"`
}

type createOrderInput struct {
	RequestID string         `json:"request_id" jsonschema:"a fresh unique ID for each order you intend to create; reuse it only when retrying that same call"`
	ClientID  uint           `json:"client_id" jsonschema:"client ID from find_clients"`
	Date      string         `json:"date,omitempty" jsonschema:"order date, YYYY-MM-DD; omit for now"`
	Comment   string         `json:"comment,omitempty" jsonschema:"free-form note"`
	Lines     []newLineInput `json:"lines" jsonschema:"1 to 100 order lines"`
}

type createOrderOutput struct {
	orderView
	Replayed bool `json:"replayed" jsonschema:"true when this request_id had already created the order"`
}

func createOrder(ctx context.Context, s session, in createOrderInput) (createOrderOutput, error) {
	var out createOrderOutput
	requestID := in.RequestID
	in.RequestID, in.Comment = "", strings.TrimSpace(in.Comment)
	if len(in.Lines) == 0 || len(in.Lines) > maxOrderLines {
		return out, invalidArgument("lines must have 1 to %d entries", maxOrderLines)
	}
	date, err := parseDate("date", in.Date)
	if err != nil {
		return out, err
	}
	key, err := requestKey("create_order", requestID, in)
	if err != nil {
		return out, err
	}
	order := controllers.NewOrder{ClientID: in.ClientID, Date: date, Comment: in.Comment}
	for _, line := range in.Lines {
		if err := checkAmounts(&line.Quantity, line.Price); err != nil {
			return out, err
		}
		order.Lines = append(order.Lines, controllers.NewOrderLine{ProductID: line.ProductID, Quantity: line.Quantity, Price: line.Price})
	}
	created, replayed, err := controllers.CreateOrder(s.actor, order, key)
	if err != nil {
		return out, err
	}
	view, err := getOrder(ctx, s, getOrderInput{OrderID: created.ID})
	if err != nil {
		return out, err
	}
	return createOrderOutput{orderView: view, Replayed: replayed}, nil
}

type updateStatusInput struct {
	OrderID uint   `json:"order_id" jsonschema:"order ID"`
	Status  string `json:"status" jsonschema:"new status"`
}

type updateStatusOutput struct {
	OrderID        uint   `json:"order_id"`
	PreviousStatus string `json:"previous_status"`
	Status         string `json:"status"`
	Changed        bool   `json:"changed"`
}

func updateOrderStatus(_ context.Context, s session, in updateStatusInput) (updateStatusOutput, error) {
	previous, err := controllers.ChangeOrderStatus(s.actor, in.OrderID, in.Status)
	if err != nil {
		return updateStatusOutput{}, err
	}
	return updateStatusOutput{OrderID: in.OrderID, PreviousStatus: previous, Status: in.Status, Changed: previous != in.Status}, nil
}
