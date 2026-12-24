package controllers

import (
	"errors"
	"math"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"mobile-backend-go/constants"
	"mobile-backend-go/database"
	"mobile-backend-go/models"
	"mobile-backend-go/services"
)

// Actor is the authenticated identity on whose behalf an operation runs.
type Actor struct {
	UserID      uint
	WorkspaceID uint
	Role        string
}

// RequestKey identifies a retryable create call. PayloadHash detects key reuse with other data.
type RequestKey struct {
	Tool        string
	RequestID   string
	PayloadHash string
}

// NewOrderLine is an order line. A nil Price uses the current catalog price.
type NewOrderLine struct {
	ProductID uint
	Quantity  int
	Price     *float64
}

// NewOrder is the transport-independent input for a new order.
type NewOrder struct {
	ClientID uint
	Date     time.Time
	Comment  string
	Lines    []NewOrderLine
}

// DuplicateClientsError lists existing clients that look like the one being created.
type DuplicateClientsError struct{ Candidates []models.Client }

func (e *DuplicateClientsError) Error() string { return "A similar client already exists" }

// PublicError returns a code and message that are safe to show to the caller.
// The final result is false for internal errors, which must not be exposed.
func PublicError(err error) (code, message string, ok bool) {
	var costing *costingHTTPError
	var config *services.CostConfigError
	var conflict *services.CookingConflict
	var invalid *services.CookingCalculationError
	var duplicate *DuplicateClientsError
	switch {
	case errors.As(err, &costing):
		return costing.code, costing.message, true
	case errors.As(err, &config):
		return "invalid_cost_configuration", config.Error(), true
	case errors.As(err, &conflict):
		return conflict.Code, conflict.Message, true
	case errors.As(err, &invalid):
		return invalid.Code, invalid.Message, true
	case errors.As(err, &duplicate):
		return "duplicate_client", duplicate.Error(), true
	case errors.Is(err, errCookingReadOnly):
		return "read_only", "This role cannot change inventory-tracked orders", true
	case errors.Is(err, gorm.ErrRecordNotFound):
		return "not_found", "The requested record was not found", true
	}
	return "", "", false
}

// CreateOrder creates an order with status "new". The second result is true when
// the request was already completed and the original order is returned.
func CreateOrder(actor Actor, order NewOrder, key *RequestKey) (models.Order, bool, error) {
	input := costedOrderInput{ClientID: order.ClientID, Date: order.Date, Comment: order.Comment}
	for _, line := range order.Lines {
		row := orderItemInput{ProductID: line.ProductID, Quantity: line.Quantity, useCatalogPrice: line.Price == nil}
		if line.Price != nil {
			if *line.Price < 0 || math.IsNaN(*line.Price) || math.IsInf(*line.Price, 0) {
				return models.Order{}, false, badCostInput("Sale price must be a finite non-negative number")
			}
			price := orderSalePrice(*line.Price)
			row.Price = &price
		}
		input.Items = append(input.Items, row)
	}
	if err := validOrderInput(&input, true); err != nil {
		return models.Order{}, false, err
	}
	return createOrder(actor, input, key)
}

// createOrder expects input already checked by validOrderInput.
func createOrder(actor Actor, input costedOrderInput, key *RequestKey) (models.Order, bool, error) {
	var order models.Order
	replayed := false
	err := retryRequest(key, func() error {
		return database.CostingTransaction(database.DB, false, func(tx *gorm.DB) error {
			workspaceID := actor.WorkspaceID
			order, replayed = models.Order{}, false
			previousID, err := claimRequest(tx, actor, key)
			if err != nil {
				return err
			}
			if previousID != 0 {
				replayed = true
				return replayError(loadCreatedOrder(tx, workspaceID, previousID, &order))
			}
			if err := validateOrderClient(tx, input.ClientID, workspaceID, 0); err != nil {
				return err
			}
			ids, calculate := []uint{}, map[uint]bool{}
			for _, row := range input.Items {
				ids = append(ids, row.ProductID)
				calculate[row.ProductID] = true
			}
			products, err := loadOrderProducts(tx, workspaceID, ids, calculate)
			if err != nil {
				return err
			}
			currency, err := referenceCurrency(tx, workspaceID)
			if err != nil {
				return err
			}
			items := []models.OrderItem{}
			for _, row := range input.Items {
				product, err := quotedProduct(tx, workspaceID, products[row.ProductID], row)
				if err != nil {
					return err
				}
				amount, snapshot, err := resolveNewOrderCost(product, row.CostPrice, false)
				if err != nil {
					return err
				}
				freezeReference(currency, snapshot, products[row.ProductID])
				price := products[row.ProductID].Price
				if !row.useCatalogPrice {
					price = float64(*row.Price)
				}
				items = append(items, models.OrderItem{ProductID: row.ProductID, Quantity: row.Quantity, Price: price, Cost_price: amount, CostSnapshot: snapshot, Configuration: row.Configuration})
			}
			order = models.Order{ClientID: input.ClientID, Date: input.Date, Status: input.Status, Comment: input.Comment, UserID: actor.UserID, WorkspaceID: &workspaceID}
			if order.Date.IsZero() {
				order.Date = time.Now()
			}
			if err := tx.Omit("Items", "Client", "User", "Workspace").Create(&order).Error; err != nil {
				return err
			}
			for i := range items {
				items[i].OrderID = order.ID
			}
			if err := tx.Create(&items).Error; err != nil {
				return err
			}
			if err := completeRequest(tx, actor, key, order.ID); err != nil {
				return err
			}
			return loadCreatedOrder(tx, workspaceID, order.ID, &order)
		})
	})
	if err != nil {
		return models.Order{}, false, err
	}
	if !replayed {
		dispatchOrderNotification(services.OrderEventCreated, order.ID, actor.WorkspaceID)
	}
	return order, replayed, nil
}

func loadCreatedOrder(tx *gorm.DB, workspaceID, orderID uint, order *models.Order) error {
	return tx.Preload("Client").Preload("Items").Preload("Items.Product").Preload("Items.Product.Package").Where("id = ? AND workspace_id = ?", orderID, workspaceID).First(order).Error
}

// ChangeOrderStatus updates an order and its reserved stock, returning the previous status.
func ChangeOrderStatus(actor Actor, orderID uint, status string) (string, error) {
	if !constants.IsValidOrderStatus(status) {
		return "", badCostInput("Invalid order status")
	}
	previous := ""
	err := services.CookingOrderTransaction(database.DB, actor.WorkspaceID, func(tx *gorm.DB) error {
		if e := cookingOrderWriteError(tx, actor.Role, actor.WorkspaceID, orderID); e != nil {
			return e
		}
		var order models.Order
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND workspace_id = ?", orderID, actor.WorkspaceID).First(&order).Error; err != nil {
			return err
		}
		previous = order.Status
		if previous == status {
			return nil
		}
		order.Status = status
		if err := tx.Omit("Items", "Client", "User", "Workspace").Save(&order).Error; err != nil {
			return err
		}
		return services.SyncCookingOrder(tx, actor.WorkspaceID, actor.UserID, order.ID, order.Status, false)
	})
	if err != nil {
		return "", err
	}
	if isStatusTransition(previous, status) {
		dispatchOrderNotification(orderNotificationType(status), orderID, actor.WorkspaceID)
	}
	return previous, nil
}

// CreateClient creates a client. With rejectDuplicates it returns DuplicateClientsError
// when an existing client has the same full name or contact.
func CreateClient(actor Actor, input models.ClientCreateDTO, rejectDuplicates bool, key *RequestKey) (models.Client, bool, error) {
	var client models.Client
	replayed := false
	err := retryRequest(key, func() error {
		return database.DB.Transaction(func(tx *gorm.DB) error {
			workspaceID := actor.WorkspaceID
			client, replayed = models.Client{}, false
			previousID, err := claimRequest(tx, actor, key)
			if err != nil {
				return err
			}
			if previousID != 0 {
				replayed = true
				return replayError(tx.Where("id = ? AND workspace_id = ?", previousID, workspaceID).First(&client).Error)
			}
			if rejectDuplicates {
				if err := database.LockClientCreation(tx, workspaceID); err != nil {
					return err
				}
				var existing []models.Client
				if err := tx.Where("workspace_id = ?", workspaceID).Order("id").Find(&existing).Error; err != nil {
					return err
				}
				duplicate := &DuplicateClientsError{}
				for _, candidate := range existing {
					if sameClient(candidate, input) {
						duplicate.Candidates = append(duplicate.Candidates, candidate)
					}
				}
				if len(duplicate.Candidates) > 0 {
					return duplicate
				}
			}
			client = models.Client{
				Name: input.Name, Surname: input.Surname, Telegram: input.Telegram, Instagram: input.Instagram,
				Phone: input.Phone, Address: input.Address, Source: input.Source,
				UserID: actor.UserID, WorkspaceID: &workspaceID,
			}
			if err := tx.Create(&client).Error; err != nil {
				return err
			}
			return completeRequest(tx, actor, key, client.ID)
		})
	})
	if err != nil {
		return models.Client{}, false, err
	}
	return client, replayed, nil
}

func sameClient(a models.Client, b models.ClientCreateDTO) bool {
	same := func(x, y string) bool { return x != "" && x == y }
	return same(foldText(a.Name+" "+a.Surname), foldText(b.Name+" "+b.Surname)) ||
		same(PhoneDigits(a.Phone), PhoneDigits(b.Phone)) ||
		same(foldHandle(a.Telegram), foldHandle(b.Telegram)) ||
		same(foldHandle(a.Instagram), foldHandle(b.Instagram))
}

func foldText(s string) string   { return strings.ToLower(strings.Join(strings.Fields(s), " ")) }
func foldHandle(s string) string { return strings.TrimPrefix(foldText(s), "@") }

// PhoneDigits strips formatting so differently written phone numbers can be compared.
func PhoneDigits(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsDigit(r) {
			return r
		}
		return -1
	}, s)
}

// claimRequest reserves the key, or returns the ID created by an earlier identical call.
func claimRequest(tx *gorm.DB, actor Actor, key *RequestKey) (uint, error) {
	if key == nil {
		return 0, nil
	}
	record := models.MCPRequest{WorkspaceID: actor.WorkspaceID, UserID: actor.UserID, Tool: key.Tool, RequestID: key.RequestID, PayloadHash: key.PayloadHash}
	result := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&record)
	if result.Error != nil {
		return 0, result.Error
	}
	if result.RowsAffected == 1 {
		return 0, nil
	}
	var saved models.MCPRequest
	if err := requestQuery(tx, actor, key).First(&saved).Error; err != nil {
		return 0, err
	}
	if saved.PayloadHash != key.PayloadHash {
		return 0, costConflict("request_id_reused", "This request_id was already used with different data")
	}
	if saved.ResultID == 0 {
		return 0, errors.New("idempotency record has no result")
	}
	return saved.ResultID, nil
}

// replayError tells a deleted result apart from a wrong ID, so the caller does not recreate it.
func replayError(err error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return costConflict("result_deleted", "This request already created a record that was deleted later")
	}
	return err
}

func completeRequest(tx *gorm.DB, actor Actor, key *RequestKey, resultID uint) error {
	if key == nil {
		return nil
	}
	return requestQuery(tx, actor, key).Model(&models.MCPRequest{}).Update("result_id", resultID).Error
}

func requestQuery(tx *gorm.DB, actor Actor, key *RequestKey) *gorm.DB {
	return tx.Where("workspace_id = ? AND user_id = ? AND tool = ? AND request_id = ?", actor.WorkspaceID, actor.UserID, key.Tool, key.RequestID)
}

// retryRequest reruns a keyed transaction that lost a race for the same key.
// PostgreSQL reports that race as a serialization failure under repeatable read.
func retryRequest(key *RequestKey, run func() error) error {
	err := run()
	for attempt := 1; key != nil && attempt < 3; attempt++ {
		var pg *pgconn.PgError
		if !errors.As(err, &pg) || (pg.Code != "40001" && pg.Code != "40P01") {
			break
		}
		err = run()
	}
	return err
}
