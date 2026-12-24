package controllers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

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
		`{"name":" ","workspace_id":1}`:                                400,
		`{"name":"` + strings.Repeat("x", 101) + `","workspace_id":1}`: 400,
		strings.Replace(valid, `:30}`, `:-1}`, 1):                      400,
		strings.Replace(valid, `:30}`, `:367}`, 1):                     400,
		`{"name":"x","workspace_id":99999}`:                            403,
	} {
		if w := call(user, "POST", "/t", body); w.Code != status {
			t.Fatalf("%s: %d %s", body, w.Code, w.Body)
		}
	}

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
