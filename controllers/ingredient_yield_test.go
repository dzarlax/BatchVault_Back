package controllers

import (
	"encoding/json"
	"net/http"
	"testing"

	"mobile-backend-go/database"
	"mobile-backend-go/models"
)

func TestWorkspaceIngredientYield(t *testing.T) {
	f := setupWorkspaceIngredientTest(t)
	ws := f.PersonalWorkspace.ID
	var row models.WorkspaceIngredient
	if e := database.DB.Where("workspace_id = ? AND ingredient_id = ?", ws, f.LinkedIngredient.ID).First(&row).Error; e != nil || row.UsableYieldPercent != 100 {
		t.Fatalf("default yield %v: %v", row.UsableYieldPercent, e)
	}
	patch := func(workspace uint, body map[string]any, want int) {
		t.Helper()
		res := runWorkspaceJSONRequest(f.User.ID, workspace, UpdateWorkspaceIngredient, http.MethodPatch, "/workspace-ingredients/:id", "/workspace-ingredients/"+uintToString(row.ID), body)
		if res.Code != want {
			t.Fatalf("status %v for %v, expected %v", res.Code, body, want)
		}
		if want == 200 {
			var updated models.WorkspaceIngredient
			if err := json.Unmarshal(res.Body.Bytes(), &updated); err != nil || updated.UsableYieldPercent != 80.25 {
				t.Fatalf("yield %v: %v", updated.UsableYieldPercent, err)
			}
		}
	}
	for _, v := range []float64{0, -1, 100.01, 80.123} {
		patch(ws, map[string]any{"usable_yield_percent": v}, 400)
	}
	patch(f.SecondWorkspace.ID, map[string]any{"usable_yield_percent": 85}, 404)
	patch(ws, map[string]any{"usable_yield_percent": 80.25}, 200)
	patch(ws, map[string]any{"active": false}, 200)
	reactivated, err := database.EnsureWorkspaceIngredient(database.DB, ws, row.IngredientID)
	if err != nil || !reactivated.Active || reactivated.UsableYieldPercent != 80.25 {
		t.Fatalf("reactivation lost yield: %+v %v", reactivated, err)
	}
}
