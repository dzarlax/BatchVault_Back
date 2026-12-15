package models

type OrderPortion struct {
	RecipeName string `json:"recipe_name,omitempty"`
	RecipeID   uint   `json:"recipe_id"`
	Grams      string `json:"grams"`
	Count      int    `json:"count"`
}
type OrderConfiguration struct {
	Version  int            `json:"version"`
	Portions []OrderPortion `json:"portions"`
	Note     string         `json:"note"`
}
type ShoppingItem struct {
	IngredientID uint   `json:"ingredient_id"`
	Name         string `json:"name"`
	QuantityG    string `json:"quantity_g"`
}
