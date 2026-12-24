package controllers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"mobile-backend-go/database"
	"mobile-backend-go/models"
)

func TestMCPTokens(t *testing.T) {
	fixture := setupWorkspaceBusinessTest(t)
	if err := database.DB.AutoMigrate(&models.MCPToken{}); err != nil {
		t.Fatal(err)
	}
	user := fixture.User.ID
	call := func(as uint, method, path, body string) *httptest.ResponseRecorder {
		router := gin.New()
		router.Use(func(c *gin.Context) { c.Set("userID", as) })
		router.GET("/t", ListMCPTokens)
		router.POST("/t", CreateMCPToken)
		router.DELETE("/t/:id", RevokeMCPToken)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
		return w
	}
	valid := fmt.Sprintf(`{"name":" Gateway ","workspace_id":%d,"expires_in_days":30}`, fixture.PersonalWorkspace.ID)

	t.Setenv("MCP_ENABLED", "")
	if w := call(user, "GET", "/t", ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"enabled":false`) {
		t.Fatalf("list: %d %s", w.Code, w.Body)
	}
	if w := call(user, "POST", "/t", valid); w.Code != http.StatusForbidden {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}

	t.Setenv("MCP_ENABLED", "true")
	w := call(user, "POST", "/t", valid)
	var created createdMCPToken
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil || w.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	if created.Name != "Gateway" || created.ExpiresAt == nil || created.WorkspaceName != fixture.PersonalWorkspace.Name || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("created = %+v", created)
	}
	var saved models.MCPToken
	if err := database.DB.First(&saved, created.ID).Error; err != nil {
		t.Fatal(err)
	}
	if hash, ok := models.HashMCPToken(created.Token); !ok || saved.TokenHash != hash || saved.UserID != user {
		t.Fatalf("saved = %+v", saved)
	}
	list := call(user, "GET", "/t", "").Body.String()
	if !strings.Contains(list, `"name":"Gateway"`) || strings.Contains(list, created.Token) || strings.Contains(list, saved.TokenHash) {
		t.Fatalf("list = %s", list)
	}

	for body, status := range map[string]int{
		`{"name":" ","workspace_id":1}`:                                        400,
		`{"name":"` + strings.Repeat("x", 101) + `","workspace_id":1}`:         400,
		strings.Replace(valid, `:30}`, `:-1}`, 1):                              400,
		strings.Replace(valid, `:30}`, `:367}`, 1):                             400,
		`{"name":"x","workspace_id":1}`:                                        400,
		strings.Replace(valid, "Gateway", `a\u0000b`, 1):                       400,
		`{"name":"x","expires_in_days":0,"workspace_id":18446744073709551615}`: 403,
		`{"name":"x","expires_in_days":0,"workspace_id":99999}`:                403,
	} {
		if w := call(user, "POST", "/t", body); w.Code != status {
			t.Fatalf("%s: %d %s", body, w.Code, w.Body)
		}
	}

	// Leaving the workspace hides its name and marks the token as useless.
	membership := func(deleted any) {
		t.Helper()
		if err := database.DB.Model(&models.WorkspaceMember{}).Unscoped().Where("user_id = ? AND workspace_id = ?", user, created.WorkspaceID).Update("deleted_at", deleted).Error; err != nil {
			t.Fatal(err)
		}
	}
	membership(time.Now())
	if left := call(user, "GET", "/t", "").Body.String(); !strings.Contains(left, `"has_access":false`) || !strings.Contains(left, `"workspace_name":""`) {
		t.Fatalf("after leaving: %s", left)
	}
	membership(nil)

	// Another user cannot see or revoke this token, or open this workspace.
	if w := call(user+100, "POST", "/t", valid); w.Code != http.StatusForbidden {
		t.Fatalf("foreign workspace: %d %s", w.Code, w.Body)
	}
	path := fmt.Sprintf("/t/%d", created.ID)
	if other := call(user+100, "GET", "/t", "").Body.String(); strings.Contains(other, "Gateway") {
		t.Fatalf("other user sees %s", other)
	}
	if w := call(user+100, "DELETE", path, ""); w.Code != http.StatusNotFound {
		t.Fatalf("foreign revoke: %d", w.Code)
	}
	if w := call(user, "DELETE", "/t/abc", ""); w.Code != http.StatusNotFound {
		t.Fatalf("invalid ID: %d", w.Code)
	}
	for _, status := range []int{200, 404} {
		if w := call(user, "DELETE", path, ""); w.Code != status {
			t.Fatalf("revoke: %d, want %d", w.Code, status)
		}
	}

	forever := strings.Replace(valid, `:30}`, `:0}`, 1)
	for i := range maxMCPTokens {
		if w := call(user, "POST", "/t", forever); w.Code != http.StatusCreated || !strings.Contains(w.Body.String(), `"expires_at":null`) {
			t.Fatalf("token %d: %d %s", i, w.Code, w.Body)
		}
	}
	if w := call(user, "POST", "/t", forever); w.Code != http.StatusConflict {
		t.Fatalf("limit: %d", w.Code)
	}
}

func TestMCPTokenLimitUnderConcurrency(t *testing.T) {
	db := operationsPostgres(t)
	previous := database.DB
	database.DB = db
	t.Cleanup(func() { database.DB = previous })
	if err := db.AutoMigrate(&models.User{}, &models.Workspace{}, &models.WorkspaceMember{}, &models.MCPToken{}); err != nil {
		t.Fatal(err)
	}
	user := models.User{Username: "tokens", Password: "hashed"}
	workspace := models.Workspace{Name: "tokens", Slug: "tokens"}
	for _, row := range []any{&user, &workspace} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Create(&models.WorkspaceMember{UserID: user.ID, WorkspaceID: workspace.ID, Role: "owner"}).Error; err != nil {
		t.Fatal(err)
	}
	t.Setenv("MCP_ENABLED", "true")
	router := gin.New()
	router.POST("/t", func(c *gin.Context) { c.Set("userID", user.ID) }, CreateMCPToken)
	body := fmt.Sprintf(`{"name":"x","workspace_id":%d,"expires_in_days":0}`, workspace.ID)
	var wg sync.WaitGroup
	for range 30 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			router.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("POST", "/t", strings.NewReader(body)))
		}()
	}
	wg.Wait()
	if n := countRows(t, &models.MCPToken{}); n != maxMCPTokens {
		t.Fatalf("tokens = %d", n)
	}
}
