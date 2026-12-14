package controllers_test

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"mobile-backend-go/controllers"
	"mobile-backend-go/database"
	"mobile-backend-go/models"
	"mobile-backend-go/services"
)

func TestConcurrentRecipePairPostgres(t *testing.T) {
	t.Run("same recipe", func(t *testing.T) { checkConcurrentRecipePostgres(t, false) })
	t.Run("membership created by another writer", func(t *testing.T) { checkConcurrentRecipePostgres(t, true) })
}

func checkConcurrentRecipePostgres(t *testing.T, concurrentLink bool) {
	db, admin, schema := packageRaceDatabase(t)
	previous := database.DB
	database.DB = db
	t.Cleanup(func() { database.DB = previous })
	t.Setenv("STRICT_WORKSPACE_INGREDIENTS", "false")
	if err := db.AutoMigrate(&models.WorkspaceIngredient{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("CREATE UNIQUE INDEX test_workspace_pair ON workspace_ingredients(workspace_id,ingredient_id) WHERE deleted_at IS NULL").Error; err != nil {
		t.Fatal(err)
	}
	ws := models.Workspace{Name: "Fixture", Slug: "fixture"}
	user := models.User{Username: "fixture", Password: "unused"}
	ing := models.Ingredient{Name: "Salt", Type: "spice"}
	for _, v := range []any{&ws, &user, &ing} {
		if err := db.Create(v).Error; err != nil {
			t.Fatal(err)
		}
	}
	recipe := models.Recipe{WorkspaceID: &ws.ID, UserID: user.ID, Name: "Test", PlannedYieldG: decimal("100")}
	price := models.Price{WorkspaceID: &ws.ID, UserID: user.ID, IngredientID: ing.ID, Price: 600, Unit: "kg", Quantity: 1, Date: time.Now()}
	for _, v := range []any{&recipe, &price} {
		if err := db.Create(v).Error; err != nil {
			t.Fatal(err)
		}
	}
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(func(c *gin.Context) { c.Set("workspaceID", ws.ID); c.Set("userID", user.ID) })
	router.POST("/recipes/:id/ingredients", controllers.AddIngredientToRecipe)
	// Block requests on either the parent recipe or the first workspace membership insert.
	barrier := db.Begin()
	if barrier.Error != nil {
		t.Fatal(barrier.Error)
	}
	defer barrier.Rollback()
	writers := 2
	if concurrentLink {
		writers = 1
		if err := barrier.Create(&models.WorkspaceIngredient{WorkspaceID: ws.ID, IngredientID: ing.ID, Active: true}).Error; err != nil {
			t.Fatal(err)
		}
	} else if err := barrier.Exec("SELECT id FROM recipes WHERE id = ? FOR UPDATE", recipe.ID).Error; err != nil {
		t.Fatal(err)
	}
	responses := make(chan *httptest.ResponseRecorder, 2)
	for range writers {
		go func() {
			req := httptest.NewRequest("POST", fmt.Sprintf("/recipes/%d/ingredients", recipe.ID), strings.NewReader(fmt.Sprintf(`{"ingredient_id":%d,"quantity":"20","unit":"g"}`, ing.ID)))
			req.Header.Set("Content-Type", "application/json")
			result := httptest.NewRecorder()
			router.ServeHTTP(result, req)
			responses <- result
		}()
	}
	var waiting int64
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if err := admin.Raw("SELECT count(*) FROM pg_stat_activity WHERE application_name = ? AND wait_event_type = 'Lock'", schema).Scan(&waiting).Error; err != nil {
			t.Fatal(err)
		}
		if waiting == int64(writers) {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if err := barrier.Commit().Error; err != nil {
		t.Fatal(err)
	}
	codes := map[int]int{}
	for range writers {
		select {
		case r := <-responses:
			codes[r.Code]++
			if r.Code == 409 {
				var resp map[string]string
				if json.Unmarshal(r.Body.Bytes(), &resp) != nil || resp["code"] != "duplicate_recipe_ingredient" {
					t.Errorf("unexpected conflict %s", r.Body)
				}
			}
		case <-time.After(8 * time.Second):
			t.Fatal("timed out waiting for recipe writes")
		}
	}
	if waiting != int64(writers) || codes[201] != 1 || codes[409] != writers-1 {
		t.Fatalf("waiting=%d responses=%v", waiting, codes)
	}
	rows := []models.Recipe{recipe}
	if err := services.NewCosting(db, ws.ID).AttachRecipes(rows); err != nil {
		t.Fatal(err)
	}
	if len(rows[0].RecipeIngredients) != 1 || rows[0].TotalCost != 12 {
		t.Fatalf("lines=%d total=%v", len(rows[0].RecipeIngredients), rows[0].TotalCost)
	}
}
