package routes

import (
	"mobile-backend-go/controllers"
	"mobile-backend-go/middleware"

	"github.com/gin-gonic/gin"
)

// SetupRoutes initializes API routes
func SetupRoutes(router *gin.Engine) {
	// Global rate limiting: 60 requests per minute
	router.Use(middleware.RateLimitMiddleware(60))

	// Authentication routes (with stricter limit)
	authRoutes := router.Group("/api/auth")
	authRoutes.Use(middleware.RateLimitMiddleware(10)) // 10 requests per minute for auth
	{
		authRoutes.POST("/register", controllers.Register)
		authRoutes.POST("/login", controllers.Login)
	}

	// Protected routes group
	protectedRoutes := router.Group("/api")
	protectedRoutes.Use(middleware.JWTMiddleware())
	{
		// Workspace routes
		protectedRoutes.GET("/workspaces", controllers.GetWorkspaces)
		protectedRoutes.GET("/currencies", controllers.GetCurrencies)
		protectedRoutes.PUT("/push-devices/current", controllers.UpsertCurrentPushDevice)
		protectedRoutes.DELETE("/push-devices/current", controllers.DisableCurrentPushDevice)

		// A token names its own workspace, so these do not depend on the selected one.
		protectedRoutes.GET("/profile/mcp-tokens", controllers.ListMCPTokens)
		protectedRoutes.POST("/profile/mcp-tokens", controllers.CreateMCPToken)
		protectedRoutes.DELETE("/profile/mcp-tokens/:id", controllers.RevokeMCPToken)

		protectedRoutes.Use(middleware.WorkspaceMiddleware())
		protectedRoutes.GET("/workspaces/current", controllers.GetCurrentWorkspace)
		if controllers.WorkspaceCurrencyUpdatesEnabled() {
			protectedRoutes.PATCH("/workspaces/current", controllers.UpdateCurrentWorkspaceCurrency)
		}

		// Cooking keeps physical packaging and stock separate from order estimates.
		protectedRoutes.GET("/packaging", controllers.GetPackaging)
		protectedRoutes.POST("/packaging/materials", controllers.AddMaterial)
		protectedRoutes.PUT("/packaging/materials/:id", controllers.UpdateMaterial)
		protectedRoutes.PUT("/packaging/defaults/:id", controllers.SetPackagingDefaults)
		protectedRoutes.POST("/cooking/plan-preview", controllers.PreviewCookingPlan)
		protectedRoutes.POST("/cooking/preparation-preview", controllers.PreviewCookingPreparation)
		protectedRoutes.GET("/cooking/operations/:operation_id", controllers.GetCookingOperation)
		protectedRoutes.GET("/cooking-progress", controllers.ListCookingProgress)
		protectedRoutes.GET("/cooking-runs/:id/progress", controllers.GetCookingProgress)
		protectedRoutes.PUT("/cooking-runs/:id/progress", controllers.PutCookingProgress)
		protectedRoutes.GET("/cooking-runs", controllers.ListCookingRuns)
		protectedRoutes.POST("/cooking-runs", controllers.CreateCookingRun)
		protectedRoutes.GET("/cooking-runs/:id", controllers.GetCookingRun)
		protectedRoutes.PUT("/cooking-runs/:id/plan", controllers.ReplanCookingRun)
		protectedRoutes.PUT("/cooking-runs/:id/preparation", controllers.SaveCookingPreparation)
		protectedRoutes.POST("/cooking-runs/:id/packing-preview", controllers.PreviewCookingPacking)
		protectedRoutes.POST("/cooking-runs/:id/results", controllers.SaveCookingResult)
		protectedRoutes.POST("/cooking-runs/:id/packings", controllers.SaveCookingPacking)
		protectedRoutes.POST("/cooking-runs/:id/archive", controllers.ArchiveCookingRun)
		protectedRoutes.GET("/cooking-stock", controllers.GetCookingStock)
		protectedRoutes.POST("/cooking-stock/adjustments", controllers.AdjustCookingStock)

		// Recipe routes
		protectedRoutes.GET("/recipes", controllers.GetRecipes)
		protectedRoutes.GET("/recipes/:id/yield-summary", controllers.GetRecipeYieldSummary)
		protectedRoutes.GET("/recipes/:id", controllers.GetRecipe)
		protectedRoutes.POST("/recipes", controllers.CreateRecipe)
		protectedRoutes.PATCH("/recipes/:id", controllers.UpdateRecipeYield)
		protectedRoutes.DELETE("/recipes/:id", controllers.DeleteRecipe)

		// Ingredient routes
		protectedRoutes.POST("/ingredients", controllers.CreateIngredient)
		protectedRoutes.GET("/ingredients", controllers.GetIngredients)
		protectedRoutes.GET("/ingredients/search", controllers.SearchIngredients)
		protectedRoutes.GET("/ingredients/check", controllers.CheckIngredientExists)
		protectedRoutes.GET("/workspace-ingredients", controllers.GetWorkspaceIngredients)
		protectedRoutes.POST("/workspace-ingredients", controllers.AddWorkspaceIngredient)
		protectedRoutes.PATCH("/workspace-ingredients/:id", controllers.UpdateWorkspaceIngredient)
		protectedRoutes.DELETE("/workspace-ingredients/:id", controllers.DeleteWorkspaceIngredient)

		// Recipe ingredient routes
		protectedRoutes.POST("/recipes/:id/ingredients", controllers.AddIngredientToRecipe)
		protectedRoutes.DELETE("/recipes/:id/ingredients/:ingredient_id", controllers.DeleteIngredientFromRecipe)

		// Product routes
		protectedRoutes.GET("/products", controllers.GetProducts)
		protectedRoutes.GET("/products/:id", controllers.GetProductByID)
		protectedRoutes.POST("/products", controllers.CreateProduct)
		protectedRoutes.POST("/products/cost-preview", controllers.PreviewProductCost)
		protectedRoutes.PUT("/products/:id", controllers.UpdateProduct)
		protectedRoutes.DELETE("/products/:id", controllers.DeleteProduct)

		controllers.RegisterReceiptImports(protectedRoutes)

		// Price routes
		protectedRoutes.POST("/prices", controllers.AddPrice)
		protectedRoutes.GET("/prices", controllers.GetPrices)

		// Dashboard routes
		protectedRoutes.GET("/dashboard", controllers.GetDashboardData)
		protectedRoutes.GET("/cooking/cost-settings", controllers.GetCostSettings)
		protectedRoutes.PUT("/cooking/cost-settings", controllers.UpdateCostSettings)
		protectedRoutes.POST("/cooking-runs/:id/cost-preview", controllers.PreviewProductionCosts)
		protectedRoutes.GET("/orders/:id/profit", controllers.GetProductionProfit)
		protectedRoutes.GET("/dashboard/production-profit", controllers.ProductionReport)
		protectedRoutes.GET("/dashboard/profit", controllers.GetProfitData)

		// Client routes
		protectedRoutes.GET("/clients", controllers.GetClients)
		protectedRoutes.GET("/clients/:id", controllers.GetClient)
		protectedRoutes.POST("/clients", controllers.AddClient)
		protectedRoutes.PUT("/clients/:id", controllers.UpdateClient)
		protectedRoutes.DELETE("/clients/:id", controllers.DeleteClient)

		// Order routes
		protectedRoutes.GET("/orders", controllers.GetOrders)
		protectedRoutes.GET("/orders/:id", controllers.GetOrder)
		protectedRoutes.POST("/orders/line-preview", controllers.PreviewOrderLine)
		protectedRoutes.POST("/orders", controllers.AddOrder)
		protectedRoutes.PUT("/orders/:id", controllers.UpdateOrder)
		protectedRoutes.PUT("/orders/:id/status", controllers.UpdateOrderStatus)
		protectedRoutes.DELETE("/orders/:id", controllers.DeleteOrder)

		// Package routes
		protectedRoutes.GET("/packages", controllers.GetPackages)
		protectedRoutes.POST("/packages", controllers.AddPackage)
		protectedRoutes.PATCH("/packages/:id", controllers.UpdatePackage)

		// Change password route
		protectedRoutes.POST("/profile/change-password", controllers.ChangePassword)

	}
}
