package controllers

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"reflect"
	"sync"
	"testing"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"mobile-backend-go/constants"
	"mobile-backend-go/database"
	"mobile-backend-go/models"
	"mobile-backend-go/services"
)

func setupOperations(t *testing.T) (workspaceBusinessFixture, Actor, *[]string) {
	t.Helper()
	fixture := setupWorkspaceBusinessTest(t)
	if err := database.DB.AutoMigrate(&models.MCPRequest{}); err != nil {
		t.Fatal(err)
	}
	return fixture, Actor{UserID: fixture.User.ID, WorkspaceID: fixture.PersonalWorkspace.ID, Role: constants.WorkspaceRoleOwner}, recordOrderEvents(t)
}

func countRows(t *testing.T, model any) int64 {
	t.Helper()
	var n int64
	if err := database.DB.Model(model).Count(&n).Error; err != nil {
		t.Fatal(err)
	}
	return n
}

func publicCode(err error) string { code, _, _ := PublicError(err); return code }

func TestCreateOrderMatchesHTTPOrder(t *testing.T) {
	fixture, actor, events := setupOperations(t)
	product := fixture.PersonalProduct
	price := product.Price

	viaHTTP, _, err := createOrder(actor, costedOrderInput{ClientID: fixture.PersonalClient.ID, Status: "new", Comment: "same",
		Items: []orderItemInput{{ProductID: product.ID, Quantity: 2, Price: (*orderSalePrice)(&price)}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	viaMCP, replayed, err := CreateOrder(actor, NewOrder{ClientID: fixture.PersonalClient.ID, Comment: "same",
		Lines: []NewOrderLine{{ProductID: product.ID, Quantity: 2}}}, &RequestKey{"create_order", "a", "h"})
	if err != nil || replayed {
		t.Fatalf("replayed=%v err=%v", replayed, err)
	}
	a, b := viaHTTP.Items[0], viaMCP.Items[0]
	if a.Price != b.Price || a.Cost_price != b.Cost_price || a.Quantity != b.Quantity || viaHTTP.Status != viaMCP.Status || viaHTTP.Comment != viaMCP.Comment {
		t.Fatalf("orders differ: %+v / %+v", viaHTTP, viaMCP)
	}
	if a.CostSnapshot == nil || b.CostSnapshot == nil {
		t.Fatal("cost snapshot is missing")
	}
	x, y := *a.CostSnapshot, *b.CostSnapshot
	y.CalculatedAt = x.CalculatedAt
	if !reflect.DeepEqual(x, y) {
		t.Fatalf("snapshots differ: %+v / %+v", x, y)
	}
	if !reflect.DeepEqual(*events, []string{services.OrderEventCreated, services.OrderEventCreated}) {
		t.Fatalf("events = %v", *events)
	}
}

func TestCreateOrderRequestKey(t *testing.T) {
	fixture, actor, events := setupOperations(t)
	order := NewOrder{ClientID: fixture.PersonalClient.ID, Lines: []NewOrderLine{{ProductID: fixture.PersonalProduct.ID, Quantity: 1}}}
	first, _, err := CreateOrder(actor, order, &RequestKey{"create_order", "a", "h"})
	if err != nil {
		t.Fatal(err)
	}
	count := countRows(t, &models.Order{})
	again, replayed, err := CreateOrder(actor, order, &RequestKey{"create_order", "a", "h"})
	if err != nil || !replayed || again.ID != first.ID || len(again.Items) != 1 {
		t.Fatalf("replayed=%v id=%d err=%v", replayed, again.ID, err)
	}
	if _, _, err = CreateOrder(actor, order, &RequestKey{"create_order", "a", "other"}); publicCode(err) != "request_id_reused" {
		t.Fatalf("err = %v", err)
	}
	if countRows(t, &models.Order{}) != count || len(*events) != 1 {
		t.Fatal("a repeated request had side effects")
	}

	// A failed call must not consume the key.
	bad := order
	bad.ClientID = fixture.SecondClient.ID
	if _, _, err = CreateOrder(actor, bad, &RequestKey{"create_order", "b", "h"}); publicCode(err) != "invalid_cost_configuration" {
		t.Fatalf("foreign client err = %v", err)
	}
	if _, replayed, err = CreateOrder(actor, order, &RequestKey{"create_order", "b", "h2"}); err != nil || replayed {
		t.Fatalf("key was consumed by a failure: %v", err)
	}
	negative := -1.0
	for _, line := range []NewOrderLine{{ProductID: fixture.SecondProduct.ID, Quantity: 1}, {ProductID: fixture.PersonalProduct.ID, Quantity: 0}, {ProductID: fixture.PersonalProduct.ID, Quantity: 1, Price: &negative}} {
		bad = order
		bad.Lines = []NewOrderLine{line}
		if _, _, err = CreateOrder(actor, bad, nil); publicCode(err) == "" {
			t.Fatalf("line %+v err = %v", line, err)
		}
	}
}

func TestChangeOrderStatusOperation(t *testing.T) {
	fixture, actor, events := setupOperations(t)
	previous, err := ChangeOrderStatus(actor, fixture.PersonalOrder.ID, "canceled")
	if err != nil || previous != fixture.PersonalOrder.Status {
		t.Fatalf("previous=%q err=%v", previous, err)
	}
	if previous, err = ChangeOrderStatus(actor, fixture.PersonalOrder.ID, "canceled"); err != nil || previous != "canceled" {
		t.Fatalf("previous=%q err=%v", previous, err)
	}
	if !reflect.DeepEqual(*events, []string{services.OrderEventCancelled}) {
		t.Fatalf("events = %v", *events)
	}
	if _, err = ChangeOrderStatus(actor, fixture.SecondOrder.ID, "ready"); publicCode(err) != "not_found" {
		t.Fatalf("foreign order err = %v", err)
	}
	if _, err = ChangeOrderStatus(actor, fixture.PersonalOrder.ID, "done"); publicCode(err) == "" {
		t.Fatalf("invalid status err = %v", err)
	}
}

func TestCreateClientRejectsDuplicates(t *testing.T) {
	_, actor, _ := setupOperations(t)
	original := models.ClientCreateDTO{Name: "\u0410\u043d\u043d\u0430", Surname: "Test", Phone: "+381 60 123-45", Telegram: "@Anna"}
	first, _, err := CreateClient(actor, original, true, &RequestKey{"create_client", "a", "h"})
	if err != nil {
		t.Fatal(err)
	}
	again, replayed, err := CreateClient(actor, original, true, &RequestKey{"create_client", "a", "h"})
	if err != nil || !replayed || again.ID != first.ID {
		t.Fatalf("replayed=%v err=%v", replayed, err)
	}
	for _, input := range []models.ClientCreateDTO{
		{Name: " \u0430\u043d\u043d\u0430", Surname: "TEST"},
		{Name: "Other", Surname: "One", Phone: "+3816012345"},
		{Name: "Other", Surname: "One", Telegram: "anna"},
	} {
		_, _, err := CreateClient(actor, input, true, nil)
		var duplicate *DuplicateClientsError
		if !errors.As(err, &duplicate) || len(duplicate.Candidates) != 1 || duplicate.Candidates[0].ID != first.ID {
			t.Fatalf("%+v err = %v", input, err)
		}
	}
	if _, _, err := CreateClient(actor, models.ClientCreateDTO{Name: "Other", Surname: "One"}, true, nil); err != nil {
		t.Fatalf("distinct client err = %v", err)
	}
	if _, _, err := CreateClient(actor, original, false, nil); err != nil {
		t.Fatalf("explicit duplicate err = %v", err)
	}
}

// operationsPostgres opens an isolated schema in the disposable local test database.
func operationsPostgres(t *testing.T) *gorm.DB {
	t.Helper()
	raw := os.Getenv("COSTING_TEST_DATABASE_URL")
	if raw == "" {
		t.Skip("COSTING_TEST_DATABASE_URL is not set")
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if (parsed.Hostname() != "127.0.0.1" && parsed.Hostname() != "localhost") || parsed.Path != "/costing_test" {
		t.Fatal("test requires the disposable localhost costing_test database")
	}
	open := func(dsn string) *gorm.DB {
		db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if conn, err := db.DB(); err == nil {
				_ = conn.Close()
			}
		})
		return db
	}
	admin := open(raw)
	schema := fmt.Sprintf("operations_%d", time.Now().UnixNano())
	if err := admin.Exec("CREATE SCHEMA " + schema).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { admin.Exec("DROP SCHEMA " + schema + " CASCADE") })
	query := parsed.Query()
	query.Set("search_path", schema)
	parsed.RawQuery = query.Encode()
	return open(parsed.String())
}

func TestConcurrentRequestKeyCreatesOneOrder(t *testing.T) {
	db := operationsPostgres(t)
	previous := database.DB
	database.DB = db
	t.Cleanup(func() { database.DB = previous })
	recordOrderEvents(t)
	dispatchOrderNotification = func(string, uint, uint) {}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(db.AutoMigrate(&models.User{}, &models.Workspace{}, &models.Ingredient{}, &models.Recipe{}, &models.RecipeIngredient{}, &models.Price{},
		&models.Package{}, &models.Product{}, &models.ProductOption{}, &models.ProductCostComponent{}, &models.ProductAssortmentComponent{},
		&models.Client{}, &models.Order{}, &models.OrderItem{}, &models.MCPRequest{}))
	user := models.User{Username: "mcp-race", Password: "unused"}
	must(db.Create(&user).Error)
	ws := models.Workspace{Name: "MCP", Slug: "mcp"}
	must(db.Create(&ws).Error)
	pkg := models.Package{Name: "Pack", UserID: user.ID, WorkspaceID: &ws.ID}
	must(db.Create(&pkg).Error)
	product := models.Product{Name: "A", Price: 10, Cost: 4, PackageID: pkg.ID, WorkspaceID: &ws.ID, UserID: user.ID}
	must(db.Create(&product).Error)
	client := models.Client{Name: "A", Surname: "B", WorkspaceID: &ws.ID, UserID: user.ID}
	must(db.Create(&client).Error)

	actor := Actor{UserID: user.ID, WorkspaceID: ws.ID, Role: constants.WorkspaceRoleOwner}
	const callers = 8
	ids, errs := make([]uint, callers), make([]error, callers)
	var wg sync.WaitGroup
	for i := range callers {
		wg.Go(func() {
			order, _, err := CreateOrder(actor, NewOrder{ClientID: client.ID, Lines: []NewOrderLine{{ProductID: product.ID, Quantity: 1}}}, &RequestKey{"create_order", "same", "h"})
			ids[i], errs[i] = order.ID, err
		})
	}
	wg.Wait()
	for i := range callers {
		if errs[i] != nil || ids[i] != ids[0] {
			t.Fatalf("caller %d: id=%d err=%v", i, ids[i], errs[i])
		}
	}
	if n := countRows(t, &models.Order{}); n != 1 {
		t.Fatalf("orders = %d", n)
	}
}

func TestInternalErrorsAreNotPublic(t *testing.T) {
	if code, _, ok := PublicError(errors.New("driver detail")); ok || code != "" {
		t.Fatal("internal error was exposed")
	}
}
