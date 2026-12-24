package controllers

import (
	"testing"
	"time"

	"gorm.io/gorm"
	"mobile-backend-go/database"
	"mobile-backend-go/models"
)

// Another edit lands after PatchOrder reads the order and before it takes the lock.
func TestPatchOrderDetectsChangeAfterRead(t *testing.T) {
	fixture, actor, _ := setupOperations(t)
	var order models.Order
	if err := database.DB.First(&order, fixture.PersonalOrder.ID).Error; err != nil {
		t.Fatal(err)
	}
	db, done := database.DB, false
	if err := db.Callback().Query().After("gorm:after_query").Register("test:concurrent_edit", func(tx *gorm.DB) {
		if done || tx.Statement.Table != "orders" {
			return
		}
		done = true
		if err := db.Session(&gorm.Session{NewDB: true}).Exec("UPDATE orders SET comment = 'theirs', updated_at = ? WHERE id = ?", order.UpdatedAt.Add(time.Second), order.ID).Error; err != nil {
			t.Error(err)
		}
	}); err != nil {
		t.Fatal(err)
	}
	comment := "mine"
	err := PatchOrder(actor, order.ID, OrderPatch{ExpectedUpdatedAt: order.UpdatedAt, Comment: &comment})
	if !done || publicCode(err) != "order_changed" {
		t.Fatalf("edited = %v err = %v", done, err)
	}
	if err := db.First(&order, order.ID).Error; err != nil || order.Comment != "theirs" {
		t.Fatalf("order = %+v err = %v", order, err)
	}
}
