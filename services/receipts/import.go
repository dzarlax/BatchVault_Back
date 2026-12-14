package receipts

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"mobile-backend-go/constants"
	"mobile-backend-go/models"
)

var (
	ErrSelection = errors.New("invalid selection or incompatible units")
	ErrStale     = errors.New("receipt details changed")
	ErrConflict  = errors.New("receipt or request already confirmed")
	ErrDenied    = errors.New("workspace unavailable for receipt import")
)

type Scope struct{ WorkspaceID, UserID uint }

type IngredientInput struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

type Selection struct {
	GroupID       string           `json:"group_id"`
	Selected      string           `json:"selected_quantity"`
	PackSize      string           `json:"pack_size"`
	PackUnit      string           `json:"pack_unit"`
	IngredientID  uint             `json:"ingredient_id"`
	New           *IngredientInput `json:"new_ingredient,omitempty"`
	MappingAction string           `json:"mapping_action"`
}

type Mapping struct {
	Suggested    bool   `json:"suggested,omitempty"`
	IngredientID uint   `json:"ingredient_id"`
	PackSize     string `json:"pack_size"`
	PackUnit     string `json:"pack_unit"`
}

type PreviewGroup struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Code       string   `json:"code"`
	Unit       string   `json:"unit"`
	Quantity   string   `json:"quantity"`
	UnitPrice  string   `json:"unit_price"`
	TotalMinor int64    `json:"total_minor"`
	Mapping    *Mapping `json:"mapping,omitempty"`
}

type Previous struct {
	Price    float64 `json:"price"`
	Quantity float64 `json:"quantity"`
	Unit     string  `json:"unit"`
}

type ResultPrice struct {
	IngredientID uint      `json:"ingredient_id"`
	Name         string    `json:"name"`
	Quantity     string    `json:"quantity"`
	Unit         string    `json:"unit"`
	TotalMinor   int64     `json:"total_minor"`
	Previous     *Previous `json:"previous,omitempty"`
	Latest       bool      `json:"latest"`
	PriceID      uint      `json:"price_id,omitempty"`
}

type Summary struct {
	ImportID   uint          `json:"import_id"`
	Merchant   string        `json:"merchant"`
	FiscalTime time.Time     `json:"fiscal_time"`
	TotalMinor int64         `json:"total_minor"`
	Prices     []ResultPrice `json:"prices"`
}

func digest(parts ...string) string {
	data, _ := json.Marshal(parts)
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:])
}

func invoiceKey(inv Invoice) string { return digest(inv.PIB, inv.Number) }

func productKey(inv Invoice, g Group) string {
	// Include the full normalized label to invalidate a changed advertised pack.
	return digest(inv.PIB, g.GTIN, g.Code, strings.ToLower(strings.Join(strings.Fields(g.Name), " ")), g.Unit)
}

func CanWrite(role string) bool {
	return constants.IsValidWorkspaceRole(role) && role != constants.WorkspaceRoleViewer
}

func (s Scope) Existing(db *gorm.DB, inv Invoice) (uint, error) {
	var row models.ReceiptImport
	err := db.Select("id").Where("workspace_id = ? AND invoice_digest = ?", s.WorkspaceID, invoiceKey(inv)).Find(&row).Error
	return row.ID, err
}

type Revision struct{ ID, Version uint }

type Revisions map[string]Revision

func (s Scope) Preview(db *gorm.DB, inv Invoice) ([]PreviewGroup, Revisions, error) {
	keys := make([]string, len(inv.Groups))
	for i, g := range inv.Groups {
		keys[i] = productKey(inv, g)
	}
	var rules []models.ReceiptMapping
	if err := db.Where("workspace_id = ? AND product_key IN ?", s.WorkspaceID, keys).Find(&rules).Error; err != nil {
		return nil, nil, err
	}
	byKey := make(map[string]models.ReceiptMapping)
	ids := make([]uint, 0, len(rules))
	rev := Revisions{}
	for _, r := range rules {
		byKey[r.ProductKey] = r
		ids = append(ids, r.IngredientID)
		rev[r.ProductKey] = Revision{r.ID, r.Revision}
	}
	var links []models.WorkspaceIngredient
	if len(ids) > 0 {
		if err := db.Preload("Ingredient").Where("workspace_id = ? AND active = ? AND ingredient_id IN ?", s.WorkspaceID, true, ids).Find(&links).Error; err != nil {
			return nil, nil, err
		}
	}
	active := map[uint]models.WorkspaceIngredient{}
	for _, l := range links {
		if l.Ingredient.ID != 0 {
			active[l.IngredientID] = l
		}
	}
	out := make([]PreviewGroup, len(keys))
	for i, g := range inv.Groups {
		p := PreviewGroup{g.ID, g.Name, g.Code, g.Unit, g.Quantity, g.UnitPrice, g.TotalMinor, nil}
		r := byKey[keys[i]]
		if link, ok := active[r.IngredientID]; ok {
			units := constants.ResolveIngredientUnitContract(link.Ingredient.Type, link.Category)
			if slices.Contains(units.AllowedUnits, r.PackUnit) {
				p.Mapping = &Mapping{IngredientID: r.IngredientID, PackSize: r.PackSize, PackUnit: r.PackUnit, Suggested: g.Unit == "unknown" || (g.Code == "" && g.GTIN == "")}
			}
		}
		out[i] = p
	}
	return out, rev, nil
}

func lock(db *gorm.DB, write bool) *gorm.DB {
	if write {
		return db.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	return db
}

type target struct {
	item       models.Ingredient
	link       models.WorkspaceIngredient
	allocation Allocation
	latest     models.Price
}

func (s Scope) lookup(db *gorm.DB, in Selection, write bool) (target, error) {
	var t target
	if (in.IngredientID == 0) == (in.New == nil) {
		return t, ErrSelection
	}
	q := lock(db, write)
	if in.New != nil {
		name, typ := strings.TrimSpace(in.New.Name), strings.TrimSpace(in.New.Type)
		if name == "" || typ == "" || len(name) > 240 || len(typ) > 80 {
			return t, ErrSelection
		}
		if err := q.Where("name = ?", name).Find(&t.item).Error; err != nil {
			return t, err
		}
		if t.item.ID == 0 {
			t.item = models.Ingredient{Name: name, Type: typ}
			return t, nil
		}
		if t.item.Type != typ {
			return t, ErrSelection
		}
	} else {
		if err := q.Where("id = ?", in.IngredientID).Find(&t.item).Error; err != nil {
			return t, err
		}
		if t.item.ID == 0 {
			return t, ErrSelection
		}
	}
	if err := lock(db, write).Where("workspace_id = ? AND ingredient_id = ?", s.WorkspaceID, t.item.ID).Find(&t.link).Error; err != nil {
		return t, err
	}
	if in.New == nil && !t.link.Active {
		return t, ErrSelection
	}
	if err := db.Where("workspace_id = ? AND ingredient_id = ?", s.WorkspaceID, t.item.ID).Order("date DESC, created_at DESC, id DESC").Limit(1).Find(&t.latest).Error; err != nil {
		return t, err
	}
	return t, nil
}
