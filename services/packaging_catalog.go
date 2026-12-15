package services

import (
	"math/big"
	"strings"
	"unicode/utf8"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"mobile-backend-go/database"
	"mobile-backend-go/models"
)

func packagingError(msg string) error { return cookingError("invalid_packaging", "packaging", msg) }

// ISO accounting minor units, independent of cash rounding conventions.
func moneyScale(code string) int {
	switch code {
	case "BIF", "CLP", "DJF", "GNF", "ISK", "JPY", "KMF", "KRW", "PYG", "RWF", "UGX", "UYI", "VND", "VUV", "XAF", "XOF", "XPF":
		return 0
	case "BHD", "IQD", "JOD", "KWD", "LYD", "OMR", "TND":
		return 3
	case "CLF", "UYW":
		return 4
	default:
		return 2
	}
}

func (s CookingService) packagingCurrency(tx *gorm.DB, lock bool) (string, error) {
	var w models.Workspace
	q := tx.Select("currency")
	if lock && tx.Dialector.Name() == "postgres" {
		q = q.Clauses(clause.Locking{Strength: "SHARE"})
	}
	err := q.First(&w, s.WorkspaceID).Error
	return w.Currency, err
}
func (s CookingService) catalog(tx *gorm.DB) (models.PackagingCatalog, error) {
	var c models.PackagingCatalog
	var err error
	c.Currency, err = s.packagingCurrency(tx, false)
	if err != nil {
		return c, err
	}
	if err = tx.Where("workspace_id = ? AND archived = ?", s.WorkspaceID, false).Order("id").Find(&c.Materials).Error; err != nil {
		return c, err
	}
	for i, m := range c.Materials {
		if m.Currency != c.Currency {
			c.Materials[i].UnitCost = nil
		}
	}
	err = tx.Where("workspace_id = ?", s.WorkspaceID).Order("product_id,material_id,half").Find(&c.Defaults).Error
	return c, err
}
func (s CookingService) PackagingCatalog() (models.PackagingCatalog, error) {
	var out models.PackagingCatalog
	err := database.CostingTransaction(s.DB, true, func(tx *gorm.DB) error { var e error; out, e = s.catalog(tx); return e })
	return out, err
}

func (s CookingService) SaveMaterial(m models.PackagingMaterial) (models.PackagingMaterial, error) {
	m.WorkspaceID = s.WorkspaceID
	m.Name = strings.TrimSpace(m.Name)
	if m.Name == "" || utf8.RuneCountInString(m.Name) > 120 {
		return m, packagingError("Enter a material name up to 120 characters")
	}
	if m.UnitCost != nil {
		price, err := ParseCostDecimal(*m.UnitCost)
		if err != nil || price.Sign() < 0 || price.Cmp(big.NewRat(1000000000000, 1)) >= 0 || !new(big.Rat).Mul(price, big.NewRat(10000, 1)).IsInt() {
			return m, packagingError("Use a nonnegative price with at most four decimal places")
		}
		value := price.FloatString(4)
		m.UnitCost = &value
	}
	err := database.CookingTransaction(s.DB, s.WorkspaceID, func(tx *gorm.DB, _ *models.CookingWorkspaceState) error {
		code, err := s.packagingCurrency(tx, true)
		if err != nil {
			return err
		}
		if m.Currency != code {
			return cookingConflict("currency_changed", "Refresh the workspace currency")
		}
		if m.ID == 0 {
			if m.Archived {
				return packagingError("Cannot create an archived material")
			}
			return tx.Create(&m).Error
		}
		var existing models.PackagingMaterial
		if err := tx.Where("workspace_id = ? AND id = ? AND archived = ?", s.WorkspaceID, m.ID, false).First(&existing).Error; err != nil {
			return err
		}
		if m.Archived {
			if err := tx.Where("workspace_id = ? AND material_id = ?", s.WorkspaceID, m.ID).Delete(&models.PackagingDefault{}).Error; err != nil {
				return err
			}
		}
		return tx.Model(&existing).Where("workspace_id = ?", s.WorkspaceID).Select("name", "currency", "unit_cost", "archived").Updates(&m).Error
	})
	return m, err
}
func (s CookingService) SavePackagingDefaults(product uint, rows []models.PackagingDefault) error {
	if rows == nil || len(rows) > 100 {
		return packagingError("Provide an array of up to 100 material defaults")
	}
	return database.CookingTransaction(s.DB, s.WorkspaceID, func(tx *gorm.DB, _ *models.CookingWorkspaceState) error {
		var p models.Product
		if err := tx.Where("workspace_id = ? AND id = ?", s.WorkspaceID, product).First(&p).Error; err != nil {
			return err
		}
		seen := map[struct {
			id   uint
			half bool
		}]bool{}
		for i, r := range rows {
			key := struct {
				id   uint
				half bool
			}{r.MaterialID, r.Half}
			if seen[key] || r.Count <= 0 || r.Count > 1000000 || r.ProductID != 0 && r.ProductID != product {
				return packagingError("Use unique materials and positive whole counts per unit")
			}
			seen[key] = true
			rows[i].WorkspaceID = s.WorkspaceID
			rows[i].ProductID = product
			var m models.PackagingMaterial
			if err := tx.Where("workspace_id = ? AND id = ? AND archived = ?", s.WorkspaceID, r.MaterialID, false).First(&m).Error; err != nil {
				return err
			}
		}
		if err := tx.Where("workspace_id = ? AND product_id = ?", s.WorkspaceID, product).Delete(&models.PackagingDefault{}).Error; err != nil {
			return err
		}
		if len(rows) == 0 {
			return nil
		}
		return tx.Create(&rows).Error
	})
}
