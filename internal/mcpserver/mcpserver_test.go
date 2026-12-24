package mcpserver

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"gorm.io/gorm"

	"mobile-backend-go/constants"
	"mobile-backend-go/database"
	"mobile-backend-go/models"
)

var testToken = models.NewMCPTokenSecret()

// Cyrillic "Anna Petrova", escaped because the repository is English only.
const (
	annaName    = "\u0410\u043d\u043d\u0430"
	annaSurname = "\u041f\u0435\u0442\u0440\u043e\u0432\u0430"
)

type shop struct {
	workspace models.Workspace
	client    models.Client
	product   models.Product
	order     models.Order
}

type fixture struct {
	token  models.MCPToken
	user   models.User
	own    shop
	other  shop
	clock  time.Time
	server *httptest.Server
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	if err := db.AutoMigrate(
		&models.User{}, &models.Workspace{}, &models.WorkspaceMember{},
		&models.Ingredient{}, &models.Price{}, &models.Recipe{}, &models.RecipeIngredient{},
		&models.Package{}, &models.Product{}, &models.ProductOption{},
		&models.ProductCostComponent{}, &models.ProductAssortmentComponent{},
		&models.Client{}, &models.Order{}, &models.OrderItem{},
		&models.CookingSession{}, &models.CookingSessionIngredient{}, &models.MCPRequest{}, &models.MCPToken{},
	); err != nil {
		t.Fatal(err)
	}
	previous := database.DB
	database.DB = db
	t.Cleanup(func() { database.DB = previous })

	f := &fixture{user: models.User{Username: "mcp", Password: "hashed"}, clock: time.Now()}
	create(t, &f.user)
	f.own = newShop(t, f.user, "own", models.Client{Name: annaName, Surname: annaSurname, Telegram: "@anna_p", Phone: "+381 60 123-45-67", Address: "secret street"}, "Beef jerky")
	f.other = newShop(t, f.user, "other", models.Client{Name: "Foreign", Surname: "Person"}, "Foreign jerky")

	hash, _ := models.HashMCPToken(testToken)
	f.token = models.MCPToken{UserID: f.user.ID, WorkspaceID: f.own.workspace.ID, Name: "test", TokenHash: hash}
	create(t, &f.token)
	f.server = httptest.NewServer(newHandler(func() time.Time { return f.clock }))
	t.Cleanup(f.server.Close)
	return f
}

func create(t *testing.T, row any) {
	t.Helper()
	if err := database.DB.Create(row).Error; err != nil {
		t.Fatal(err)
	}
}

func newShop(t *testing.T, user models.User, slug string, client models.Client, productName string) shop {
	t.Helper()
	s := shop{workspace: models.Workspace{Name: slug, Slug: slug, Currency: "RSD"}, client: client}
	create(t, &s.workspace)
	ws := s.workspace.ID
	create(t, &models.WorkspaceMember{WorkspaceID: ws, UserID: user.ID, Role: constants.WorkspaceRoleOwner})
	pack := models.Package{Name: slug + " pack", UserID: user.ID, WorkspaceID: &ws}
	create(t, &pack)
	s.client.UserID, s.client.WorkspaceID = user.ID, &ws
	create(t, &s.client)
	s.product = models.Product{Name: productName, Price: 12.5, Cost: 5, PackageID: pack.ID, UserID: user.ID, WorkspaceID: &ws}
	create(t, &s.product)
	s.order = models.Order{ClientID: s.client.ID, Date: time.Date(2020, 1, 2, 0, 0, 0, 0, time.UTC), Status: constants.OrderStatusNew, UserID: user.ID, WorkspaceID: &ws}
	create(t, &s.order)
	return s
}

type bearer string

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+string(b))
	return http.DefaultTransport.RoundTrip(r)
}

func (f *fixture) connect(t *testing.T) *mcp.ClientSession {
	t.Helper()
	return f.connectAs(t, testToken)
}

func (f *fixture) connectAs(t *testing.T, token string) *mcp.ClientSession {
	t.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{
		Endpoint: f.server.URL + "/mcp", HTTPClient: &http.Client{Transport: bearer(token)}, DisableStandaloneSSE: true, MaxRetries: -1,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

// call runs a tool and decodes its structured result into out, if given.
func call(t *testing.T, s *mcp.ClientSession, name string, args map[string]any, out any) (string, bool) {
	t.Helper()
	result, err := s.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	text := ""
	for _, content := range result.Content {
		if c, ok := content.(*mcp.TextContent); ok {
			text += c.Text
		}
	}
	if !result.IsError && out != nil {
		raw, err := json.Marshal(result.StructuredContent)
		if err == nil {
			err = json.Unmarshal(raw, out)
		}
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	return text, result.IsError
}

func ok(t *testing.T, s *mcp.ClientSession, name string, args map[string]any, out any) string {
	t.Helper()
	text, failed := call(t, s, name, args, out)
	if failed {
		t.Fatalf("%s: %s", name, text)
	}
	return text
}

func fails(t *testing.T, s *mcp.ClientSession, name string, args map[string]any, want string) string {
	t.Helper()
	text, failed := call(t, s, name, args, nil)
	if !failed || !strings.Contains(text, want) {
		t.Fatalf("%s: failed=%v text=%q, want %q", name, failed, text, want)
	}
	return text
}

func (f *fixture) orderArgs(requestID string, clientID, productID uint) map[string]any {
	return map[string]any{"request_id": requestID, "client_id": clientID, "date": "2026-02-03", "comment": " note ",
		"lines": []map[string]any{{"product_id": productID, "quantity": 3}}}
}

func TestListTools(t *testing.T) {
	s := newFixture(t).connect(t)
	list, err := s.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	got := []string{}
	for _, tool := range list.Tools {
		got = append(got, tool.Name)
		a := tool.Annotations
		if a == nil || a.OpenWorldHint == nil || *a.OpenWorldHint {
			t.Fatalf("%s: annotations %+v", tool.Name, a)
		}
		read := strings.HasPrefix(tool.Name, "find_") || strings.HasPrefix(tool.Name, "get_") || tool.Name == "list_orders" || tool.Name == "plan_cooking"
		if a.ReadOnlyHint != read {
			t.Fatalf("%s: readOnlyHint=%v", tool.Name, a.ReadOnlyHint)
		}
		if !read && (a.IdempotentHint == (tool.Name == "update_order") || a.DestructiveHint == nil || *a.DestructiveHint != strings.HasPrefix(tool.Name, "update_")) {
			t.Fatalf("%s: annotations %+v", tool.Name, a)
		}
	}
	want := slices.Clone(toolNames)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("tools = %v", got)
	}
}

func TestOrderFlow(t *testing.T) {
	f := newFixture(t)
	s := f.connect(t)

	var clients findClientsOutput
	for _, query := range []string{strings.ToLower(annaSurname + " " + annaName), strings.ToUpper(annaName), "@ANNA_P", "601-23"} {
		text := ok(t, s, "find_clients", map[string]any{"query": query}, &clients)
		if len(clients.Clients) != 1 || clients.Clients[0].ID != f.own.client.ID || strings.Contains(text, "secret street") {
			t.Fatalf("query %q: %s", query, text)
		}
	}
	var products findProductsOutput
	ok(t, s, "find_products", map[string]any{"query": "BEEF"}, &products)
	if len(products.Products) != 1 || !products.Products[0].CostComplete || products.Products[0].Currency != "RSD" || products.Products[0].Package != "own pack" {
		t.Fatalf("products = %+v", products)
	}

	args := f.orderArgs("order-1", f.own.client.ID, f.own.product.ID)
	var first, again createOrderOutput
	ok(t, s, "create_order", args, &first)
	if first.Replayed || first.Total != 37.5 || first.Status != "new" || first.Comment != "note" || first.Date != "2026-02-03" ||
		len(first.Lines) != 1 || first.Lines[0].ProductName != "Beef jerky" {
		t.Fatalf("order = %+v", first)
	}
	ok(t, s, "create_order", args, &again)
	if !again.Replayed || again.ID != first.ID {
		t.Fatalf("replay = %+v", again)
	}
	args["comment"] = "different"
	fails(t, s, "create_order", args, "request_id_reused")

	var got orderView
	ok(t, s, "get_order", map[string]any{"order_id": first.ID}, &got)
	if got.Total != first.Total || got.ClientName != annaName+" "+annaSurname || got.ClientArchived {
		t.Fatalf("get = %+v", got)
	}

	var status updateStatusOutput
	change := map[string]any{"order_id": first.ID, "status": "ready"}
	ok(t, s, "update_order_status", change, &status)
	if status.PreviousStatus != "new" || status.Status != "ready" || !status.Changed {
		t.Fatalf("status = %+v", status)
	}
	ok(t, s, "update_order_status", change, &status)
	if status.Changed {
		t.Fatalf("status = %+v", status)
	}
	fails(t, s, "update_order_status", map[string]any{"order_id": first.ID, "status": "lost"}, "status")

	var list listOrdersOutput
	ok(t, s, "list_orders", map[string]any{"limit": 1}, &list)
	if len(list.Orders) != 1 || list.Orders[0].ID != first.ID || !list.HasMore || list.Orders[0].ItemCount != 1 {
		t.Fatalf("list = %+v", list)
	}
	ok(t, s, "list_orders", map[string]any{"status": "ready", "date_from": "2026-02-03", "date_to": "2026-02-03"}, &list)
	if len(list.Orders) != 1 || list.HasMore {
		t.Fatalf("filtered list = %+v", list)
	}
	fails(t, s, "list_orders", map[string]any{"date_from": "03.02.2026"}, "invalid_argument")
	fails(t, s, "list_orders", map[string]any{"limit": -1}, "invalid_argument")

	if err := database.DB.Delete(&f.own.client).Error; err != nil {
		t.Fatal(err)
	}
	ok(t, s, "get_order", map[string]any{"order_id": first.ID}, &got)
	if !got.ClientArchived || got.ClientName != "" {
		t.Fatalf("archived = %+v", got)
	}
}

func TestDuplicateClient(t *testing.T) {
	f := newFixture(t)
	s := f.connect(t)
	args := map[string]any{"request_id": "client-1", "name": " " + annaName, "surname": annaSurname}
	text := fails(t, s, "create_client", args, "duplicate_client")
	if !strings.Contains(text, "allow_duplicate") || !strings.Contains(text, "@anna_p") || strings.Contains(text, "secret street") {
		t.Fatalf("text = %s", text)
	}
	args["allow_duplicate"] = true
	var first, again createClientOutput
	ok(t, s, "create_client", args, &first)
	ok(t, s, "create_client", args, &again)
	if first.Replayed || !again.Replayed || again.Client.ID != first.Client.ID || first.Client.Name != annaName {
		t.Fatalf("first = %+v again = %+v", first, again)
	}
	args["phone"] = "123"
	fails(t, s, "create_client", args, "request_id_reused")
	fails(t, s, "create_client", map[string]any{"request_id": "x", "name": " ", "surname": "y"}, "invalid_argument")
	fails(t, s, "create_client", map[string]any{"request_id": " ", "name": "x", "surname": "y"}, "invalid_argument")
}

func TestWorkspaceIsolation(t *testing.T) {
	f := newFixture(t)
	s := f.connect(t)
	for name, args := range map[string]map[string]any{
		"find_clients":  {"query": "Foreign"},
		"find_products": {"query": "Foreign"},
		"list_orders":   {"client_id": f.other.client.ID},
	} {
		if text := ok(t, s, name, args, nil); strings.Contains(text, "Foreign") || strings.Contains(text, `"id"`) {
			t.Fatalf("%s leaked: %s", name, text)
		}
	}
	var list listOrdersOutput
	ok(t, s, "list_orders", map[string]any{}, &list)
	if len(list.Orders) != 1 || list.Orders[0].ID != f.own.order.ID {
		t.Fatalf("list = %+v", list)
	}
	fails(t, s, "get_order", map[string]any{"order_id": f.other.order.ID}, "not_found")
	fails(t, s, "update_order_status", map[string]any{"order_id": f.other.order.ID, "status": "canceled"}, "not_found")
	fails(t, s, "create_order", f.orderArgs("a", f.other.client.ID, f.own.product.ID), "client")
	fails(t, s, "create_order", f.orderArgs("b", f.own.client.ID, f.other.product.ID), "product")

	// create_client takes no IDs: a foreign namesake is neither reported nor reused.
	var created createClientOutput
	ok(t, s, "create_client", map[string]any{"request_id": "c", "name": "Foreign", "surname": "Person"}, &created)
	var row models.Client
	if err := database.DB.First(&row, created.Client.ID).Error; err != nil || *row.WorkspaceID != f.own.workspace.ID {
		t.Fatalf("client = %+v err = %v", row, err)
	}
	var untouched models.Order
	if err := database.DB.First(&untouched, f.other.order.ID).Error; err != nil || untouched.Status != constants.OrderStatusNew {
		t.Fatalf("foreign order = %+v err = %v", untouched, err)
	}
}

func (f *fixture) post(t *testing.T, body string, header http.Header) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, f.server.URL+"/mcp", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header = header.Clone()
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, res.Body)
	_ = res.Body.Close()
	return res
}

const ping = `{"jsonrpc":"2.0","id":1,"method":"ping"}`

func authHeader(values ...string) http.Header { return http.Header{"Authorization": values} }

func TestAuthentication(t *testing.T) {
	f := newFixture(t)
	good := "Bearer " + testToken
	for name, header := range map[string]http.Header{
		"missing":   {},
		"wrong":     authHeader("Bearer " + models.NewMCPTokenSecret()),
		"malformed": authHeader("Bearer nope"),
		"scheme":    authHeader("Basic " + testToken),
		"duplicate": authHeader(good, good),
	} {
		res := f.post(t, ping, header)
		if res.StatusCode != http.StatusUnauthorized || res.Header.Get("WWW-Authenticate") == "" {
			t.Fatalf("%s: status %d", name, res.StatusCode)
		}
	}
	origin := authHeader(good)
	origin.Set("Origin", "https://example.com")
	if res := f.post(t, ping, origin); res.StatusCode != http.StatusForbidden {
		t.Fatalf("origin: status %d", res.StatusCode)
	}
	if res := f.post(t, ping, authHeader(good)); res.StatusCode != http.StatusOK {
		t.Fatalf("valid: status %d", res.StatusCode)
	}
	large := `{"jsonrpc":"2.0","id":1,"method":"ping","params":{"x":"` + strings.Repeat("a", maxBodyBytes) + `"}}`
	if res := f.post(t, large, authHeader(good)); res.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("large: status %d", res.StatusCode)
	}
	if err := database.DB.Where("workspace_id = ?", f.own.workspace.ID).Delete(&models.WorkspaceMember{}).Error; err != nil {
		t.Fatal(err)
	}
	if res := f.post(t, ping, authHeader(good)); res.StatusCode != http.StatusForbidden {
		t.Fatalf("removed member: status %d", res.StatusCode)
	}
}

func TestViewerIsReadOnly(t *testing.T) {
	f := newFixture(t)
	s := f.connect(t)
	if err := database.DB.Model(&models.WorkspaceMember{}).Where("workspace_id = ?", f.own.workspace.ID).Update("role", constants.WorkspaceRoleViewer).Error; err != nil {
		t.Fatal(err)
	}
	ok(t, s, "get_order", map[string]any{"order_id": f.own.order.ID}, nil)
	fails(t, s, "create_client", map[string]any{"request_id": "a", "name": "x", "surname": "y"}, "read_only")
	fails(t, s, "create_order", f.orderArgs("b", f.own.client.ID, f.own.product.ID), "read_only")
	fails(t, s, "update_order_status", map[string]any{"order_id": f.own.order.ID, "status": "ready"}, "read_only")
	fails(t, s, "update_client", map[string]any{"client_id": f.own.client.ID, "phone": "1"}, "read_only")
	fails(t, s, "update_order", map[string]any{"order_id": f.own.order.ID, "expected_updated_at": f.own.order.UpdatedAt, "comment": "x"}, "read_only")
}

func TestRateLimit(t *testing.T) {
	f := newFixture(t)
	header := authHeader("Bearer " + testToken)
	for i := range requestsPerMinute {
		if res := f.post(t, ping, header); res.StatusCode != http.StatusOK {
			t.Fatalf("request %d: status %d", i, res.StatusCode)
		}
	}
	if res := f.post(t, ping, header); res.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("status %d", res.StatusCode)
	}
	// Another token of the same user shares the limit; another user has their own.
	add := func(userID uint) http.Header {
		secret := models.NewMCPTokenSecret()
		hash, _ := models.HashMCPToken(secret)
		create(t, &models.MCPToken{UserID: userID, WorkspaceID: f.own.workspace.ID, Name: "x", TokenHash: hash})
		return authHeader("Bearer " + secret)
	}
	if res := f.post(t, ping, add(f.user.ID)); res.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("second token: status %d", res.StatusCode)
	}
	other := models.User{Username: "other", Password: "hashed"}
	create(t, &other)
	create(t, &models.WorkspaceMember{WorkspaceID: f.own.workspace.ID, UserID: other.ID, Role: constants.WorkspaceRoleOwner})
	if res := f.post(t, ping, add(other.ID)); res.StatusCode != http.StatusOK {
		t.Fatalf("other user: status %d", res.StatusCode)
	}
	f.clock = f.clock.Add(time.Minute)
	if res := f.post(t, ping, header); res.StatusCode != http.StatusOK {
		t.Fatalf("after a minute: status %d", res.StatusCode)
	}
}

func TestLoadConfig(t *testing.T) {
	load := func(enabled, addr string) (*Config, error) {
		return LoadConfig(func(key string) string {
			return map[string]string{"MCP_ENABLED": enabled, "MCP_LISTEN_ADDR": addr}[key]
		})
	}
	for _, off := range []string{"", "false"} {
		if cfg, err := load(off, ":9000"); cfg != nil || err != nil {
			t.Fatalf("%q: %v %v", off, cfg, err)
		}
	}
	for addr, want := range map[string]string{"": ":8081", ":9000": ":9000"} {
		if cfg, err := load("true", addr); err != nil || cfg.ListenAddr != want {
			t.Fatalf("%q: %+v %v", addr, cfg, err)
		}
	}
	if _, err := load("yes", ""); err == nil {
		t.Fatal("an unknown value must be rejected")
	}
}

func TestTokenLifecycle(t *testing.T) {
	f := newFixture(t)
	header := authHeader("Bearer " + testToken)
	status := func(want int, when string) {
		t.Helper()
		if res := f.post(t, ping, header); res.StatusCode != want {
			t.Fatalf("%s: status %d", when, res.StatusCode)
		}
	}
	update := func(column string, value any) {
		t.Helper()
		if err := database.DB.Model(&f.token).Update(column, value).Error; err != nil {
			t.Fatal(err)
		}
	}
	status(http.StatusOK, "active")
	var saved models.MCPToken
	if err := database.DB.First(&saved, f.token.ID).Error; err != nil || saved.LastUsedAt == nil || !saved.LastUsedAt.Equal(f.clock) {
		t.Fatalf("token = %+v err = %v", saved, err)
	}
	update("expires_at", f.clock.Add(time.Hour))
	status(http.StatusOK, "before expiry")
	f.clock = f.clock.Add(time.Hour)
	status(http.StatusUnauthorized, "expired")
	update("expires_at", nil)
	// The user belongs to both workspaces; the token opens only its own.
	if text := ok(t, f.connect(t), "find_clients", map[string]any{"query": ""}, nil); strings.Contains(text, "Foreign") {
		t.Fatalf("leaked: %s", text)
	}
	// A token does not outlive its user's membership.
	update("user_id", f.user.ID+1)
	status(http.StatusForbidden, "not a member")
	update("user_id", f.user.ID)
	if err := database.DB.Delete(&f.own.workspace).Error; err != nil {
		t.Fatal(err)
	}
	status(http.StatusForbidden, "deleted workspace")
	if err := database.DB.Delete(&f.token).Error; err != nil {
		t.Fatal(err)
	}
	status(http.StatusUnauthorized, "revoked")
}

func TestSearchReportsMoreResults(t *testing.T) {
	f := newFixture(t)
	ws := f.own.workspace.ID
	create(t, &models.Client{Name: "Second", Surname: "Client", UserID: f.user.ID, WorkspaceID: &ws})
	create(t, &models.Product{Name: "Pork jerky", Price: 1, PackageID: f.own.product.PackageID, UserID: f.user.ID, WorkspaceID: &ws})
	s := f.connect(t)
	for limit, more := range map[int]bool{1: true, 2: false} {
		var clients findClientsOutput
		var products findProductsOutput
		ok(t, s, "find_clients", map[string]any{"query": "", "limit": limit}, &clients)
		ok(t, s, "find_products", map[string]any{"limit": limit}, &products)
		if clients.HasMore != more || products.HasMore != more || len(clients.Clients) != limit || len(products.Products) != limit {
			t.Fatalf("limit %d: clients %+v products %+v", limit, clients, products)
		}
	}
}

func TestBatchIsRejected(t *testing.T) {
	f := newFixture(t)
	call := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"create_client","arguments":{"request_id":"b","name":"A","surname":"B"}}}`
	r, err := http.NewRequest(http.MethodPost, f.server.URL+"/mcp", strings.NewReader(" \n["+call+"]"))
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	response, err := bearer(testToken).RoundTrip(r)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var clients int64
	database.DB.Model(&models.Client{}).Where("name = ?", "A").Count(&clients)
	if response.StatusCode != http.StatusBadRequest || clients != 0 {
		t.Fatalf("status=%d clients=%d", response.StatusCode, clients)
	}
}

func TestOrderEdgeCases(t *testing.T) {
	f := newFixture(t)
	s := f.connect(t)
	args := f.orderArgs("huge", f.own.client.ID, f.own.product.ID)
	args["lines"] = []map[string]any{{"product_id": f.own.product.ID, "quantity": 3, "price": 1e308}}
	fails(t, s, "create_order", args, "invalid_argument")

	var order createOrderOutput
	ok(t, s, "create_order", f.orderArgs("archived", f.own.client.ID, f.own.product.ID), &order)
	if err := database.DB.Delete(&models.Product{}, f.own.product.ID).Error; err != nil {
		t.Fatal(err)
	}
	var saved orderView
	ok(t, s, "get_order", map[string]any{"order_id": order.ID}, &saved)
	if saved.Lines[0].ProductName != f.own.product.Name {
		t.Fatalf("lines = %+v", saved.Lines)
	}

	// A recipe-costed product without a recipe has no cost, so it cannot be ordered.
	ws := f.own.workspace.ID
	incomplete := models.Product{Name: "Unfinished", Price: 1, CostMode: models.CostModeRecipe, PackageID: f.own.product.PackageID, UserID: f.user.ID, WorkspaceID: &ws}
	create(t, &incomplete)
	var found findProductsOutput
	ok(t, s, "find_products", map[string]any{"query": "unfinished"}, &found)
	if len(found.Products) != 1 || found.Products[0].CostComplete {
		t.Fatalf("products = %+v", found)
	}
	fails(t, s, "create_order", f.orderArgs("incomplete", f.own.client.ID, incomplete.ID), "cost_incomplete")
}
