package controllers

import (
	"fmt"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestProductionProfitPermissions(t *testing.T) {
	f := setupCookingController(t)
	get := func(workspace uint) int {
		return runWorkspaceJSONRequest(f.User.ID, workspace, GetProductionProfit, "GET", "/orders/:id/profit", fmt.Sprintf("/orders/%d/profit", f.PersonalOrder.ID), nil).Code
	}
	t.Setenv("PRODUCTION_PROFIT_ENABLED", "false")
	if get(f.PersonalWorkspace.ID) != 503 || workspaceCapabilities().ProductionProfit {
		t.Fatal("feature not gated")
	}
	t.Setenv("PRODUCTION_PROFIT_ENABLED", "true")
	if get(f.SecondWorkspace.ID) != 404 || get(f.PersonalWorkspace.ID) != 200 || !workspaceCapabilities().ProductionProfit {
		t.Fatal("workspace isolation")
	}
	response := runWorkspaceJSONRequest(f.User.ID, f.PersonalWorkspace.ID, func(c *gin.Context) { c.Set("workspaceRole", "viewer"); UpdateCostSettings(c) }, "PUT", "/cooking/cost-settings", "/cooking/cost-settings", map[string]any{"currency": "RSD", "energy": "0"})
	if response.Code != 403 {
		t.Fatal(response.Code)
	}
}
