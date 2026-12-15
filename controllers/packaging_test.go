package controllers

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/gin-gonic/gin"
	"mobile-backend-go/models"
)

func TestPackagingCatalogHTTP(t *testing.T) {
	f := setupCookingController(t)
	ws := f.PersonalWorkspace.ID
	request := func(handler gin.HandlerFunc, method, path string, id uint, body any, want int) []byte {
		t.Helper()
		target := path
		if id != 0 {
			target += fmt.Sprint("/", id)
			path += "/:id"
		}
		r := runWorkspaceJSONRequest(f.User.ID, ws, handler, method, path, target, body)
		if r.Code != want {
			t.Fatalf("%s %s returned %d %s", method, target, r.Code, r.Body)
		}
		return r.Body.Bytes()
	}
	catalog := func() models.PackagingCatalog {
		var v models.PackagingCatalog
		if err := json.Unmarshal(request(GetPackaging, "GET", "/packaging", 0, nil, 200), &v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	matPath, defaults := "/packaging/materials", "/packaging/defaults"
	data := map[string]any{"name": "Large", "unit_cost": "12", "currency": catalog().Currency}
	viewer := func(h gin.HandlerFunc) gin.HandlerFunc {
		return func(c *gin.Context) { c.Set("workspaceRole", "viewer"); h(c) }
	}
	request(viewer(AddMaterial), "POST", matPath, 0, data, 403)
	var m models.PackagingMaterial
	if err := json.Unmarshal(request(AddMaterial, "POST", matPath, 0, data, 200), &m); err != nil {
		t.Fatal(err)
	}
	rows := map[string]any{"rows": []models.PackagingDefault{{MaterialID: m.ID, Half: true, Count: 5}}}
	request(viewer(UpdateMaterial), "PUT", matPath, m.ID, data, 403)
	request(viewer(SetPackagingDefaults), "PUT", defaults, f.PersonalProduct.ID, rows, 403)
	request(SetPackagingDefaults, "PUT", defaults, f.PersonalProduct.ID, rows, 200)
	request(SetPackagingDefaults, "PUT", defaults, f.SecondProduct.ID, rows, 404)
	ws = f.SecondWorkspace.ID
	if got := catalog(); len(got.Materials)+len(got.Defaults) > 0 {
		t.Fatal("catalog leaked across workspaces")
	}
	data["currency"] = catalog().Currency
	request(UpdateMaterial, "PUT", matPath, m.ID, data, 404)
	request(SetPackagingDefaults, "PUT", defaults, f.SecondProduct.ID, rows, 404)
	ws = f.PersonalWorkspace.ID
	data["currency"] = catalog().Currency
	data["unit_cost"] = "-1"
	request(UpdateMaterial, "PUT", matPath, m.ID, data, 400)
	if got := catalog(); len(got.Defaults) != 1 || !got.Defaults[0].Half || got.Defaults[0].Count != 5 {
		t.Fatal(got)
	}
	data["unit_cost"] = "12"
	data["archived"] = true
	request(UpdateMaterial, "PUT", matPath, m.ID, data, 200)
	if got := catalog(); len(got.Defaults)+len(got.Materials) != 0 {
		t.Fatal(got)
	}
	t.Setenv("COOKING_ENABLED", "false")
	request(AddMaterial, "POST", matPath, 0, data, 503)
}
