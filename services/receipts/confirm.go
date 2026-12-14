package receipts

import (
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"mobile-backend-go/constants"
	"mobile-backend-go/database"
	"mobile-backend-go/models"
)

// Quote retains a server-only selection and revision for the confirmation check.
type Quote struct {
	Prices        []ResultPrice `json:"prices"`
	TotalMinor    int64         `json:"total_minor"`
	ExcludedMinor int64         `json:"excluded_minor"`
	selections    []Selection
	revision      string
}
type workLine struct {
	group     Group
	selection Selection
	value     Allocation
	index     int
	key       string
}
type batch struct {
	targets []target
	lines   []workLine
	quote   Quote
}

func (s Scope) Quote(db *gorm.DB, inv Invoice, rev Revisions, selections []Selection) (Quote, error) {
	b, err := s.prepare(db, inv, rev, selections, false)
	return b.quote, err
}

func (s Scope) prepare(db *gorm.DB, inv Invoice, rev Revisions, selections []Selection, write bool) (batch, error) {
	var b batch
	if len(selections) == 0 || len(selections) > len(inv.Groups) || len(selections) > 100 {
		return b, ErrSelection
	}
	groups := map[string]Group{}
	for _, g := range inv.Groups {
		groups[g.ID] = g
	}
	byName := map[string]int{}
	rules := map[string]Selection{}
	var stamps []string
	// Check even unchanged mappings. A second device may have forgotten or
	// reassigned a preselected product since this draft was opened.
	keys := make([]string, 0, len(selections))
	for _, in := range selections {
		if g, ok := groups[in.GroupID]; ok {
			keys = append(keys, productKey(inv, g))
		}
	}
	var current []models.ReceiptMapping
	if err := db.Where("workspace_id = ? AND product_key IN ?", s.WorkspaceID, keys).Find(&current).Error; err != nil {
		return b, err
	}
	versions := Revisions{}
	for _, r := range current {
		versions[r.ProductKey] = Revision{r.ID, r.Revision}
	}
	for _, key := range keys {
		if versions[key] != rev[key] {
			return b, ErrStale
		}
	}
	for _, in := range selections {
		in.PackSize = strings.ReplaceAll(in.PackSize, ",", ".")
		g, ok := groups[in.GroupID]
		if !ok {
			return b, ErrSelection
		}
		delete(groups, in.GroupID)
		key := productKey(inv, g)
		switch in.MappingAction {
		case "save", "forget":
			if old, exists := rules[key]; exists {
				if old.MappingAction != in.MappingAction || old.IngredientID != in.IngredientID || old.PackSize != in.PackSize || old.PackUnit != in.PackUnit || !sameInput(old.New, in.New) {
					return b, ErrSelection
				}
			} else {
				rules[key] = in
			}
		case "keep":
		default:
			return b, ErrSelection
		}
		a, err := Allocate(g, in.Selected, in.PackSize, in.PackUnit)
		if err != nil {
			return b, ErrSelection
		}
		t, err := s.lookup(db, in, write)
		if err != nil {
			return b, err
		}
		if !slices.Contains(constants.ResolveIngredientUnitContract(t.item.Type, t.link.Category).AllowedUnits, a.Unit) {
			return b, ErrSelection
		}
		idx, ok := byName[t.item.Name]
		if !ok {
			idx = len(b.targets)
			byName[t.item.Name] = idx
			b.targets = append(b.targets, t)
		} else if b.targets[idx].item.Type != t.item.Type || b.targets[idx].item.ID != t.item.ID {
			return b, ErrSelection
		}
		entry := &b.targets[idx]
		entry.allocation, err = Combine(entry.allocation, a)
		if err != nil {
			return b, ErrSelection
		}
		b.lines = append(b.lines, workLine{g, in, a, idx, key})
	}
	for _, t := range b.targets {
		a := t.allocation
		p := ResultPrice{
			IngredientID: t.item.ID,
			Name:         t.item.Name,
			Quantity:     a.Quantity,
			Unit:         a.Unit,
			TotalMinor:   a.TotalMinor,
			Latest:       !inv.FiscalTime.Before(t.latest.Date),
		}
		if t.latest.ID != 0 {
			p.Previous = &Previous{t.latest.Price, t.latest.Quantity, t.latest.Unit}
		}
		stamp, err := json.Marshal([]any{t.item.ID, t.item.UpdatedAt, t.link.ID, t.link.Active, t.link.UpdatedAt, t.latest.ID, t.latest.UpdatedAt, p})
		if err != nil {
			return b, err
		}
		stamps = append(stamps, string(stamp))
		b.quote.Prices = append(b.quote.Prices, p)
		if a.TotalMinor > inv.TotalMinor-b.quote.TotalMinor {
			return b, ErrSelection
		}
		b.quote.TotalMinor += a.TotalMinor
	}
	b.quote.ExcludedMinor = inv.TotalMinor - b.quote.TotalMinor
	b.quote.selections = selections
	b.quote.revision = digest(stamps...)
	return b, nil
}

func sameInput(a, b *IngredientInput) bool { return a == b || a != nil && b != nil && *a == *b }

func summary(row models.ReceiptImport) (Summary, error) {
	out := Summary{ImportID: row.ID, Merchant: row.Merchant, FiscalTime: row.FiscalTime, TotalMinor: row.TotalMinor}
	err := json.Unmarshal([]byte(row.PricesJSON), &out.Prices)
	return out, err
}

func (s Scope) Summary(db *gorm.DB, id uint) (Summary, error) {
	var row models.ReceiptImport
	if err := db.Where("workspace_id = ? AND id = ?", s.WorkspaceID, id).First(&row).Error; err != nil {
		return Summary{}, err
	}
	return summary(row)
}

func (s Scope) Replay(db *gorm.DB, key, token string) (Summary, error) {
	var row models.ReceiptImport
	if err := db.Where("workspace_id = ? AND user_id = ? AND key_digest = ?", s.WorkspaceID, s.UserID, digest(key)).Find(&row).Error; err != nil {
		return Summary{}, err
	}
	if row.ID == 0 {
		return Summary{}, nil
	}
	if row.QuoteDigest != digest(token) {
		return Summary{}, ErrConflict
	}
	return summary(row)
}

// Confirm serializes competing imports per workspace. Replay is checked inside
// the lock as well as before looking up a possibly expired draft.
func (s Scope) Confirm(db *gorm.DB, inv Invoice, rev Revisions, q Quote, key, token string) (out Summary, created bool, err error) {
	err = db.Transaction(func(tx *gorm.DB) error {
		var w models.Workspace
		var m models.WorkspaceMember
		if e := lock(tx, true).Where("id = ?", s.WorkspaceID).Find(&w).Error; e != nil {
			return e
		}
		if e := lock(tx, true).Where("workspace_id = ? AND user_id = ?", s.WorkspaceID, s.UserID).Find(&m).Error; e != nil {
			return e
		}
		if w.Currency != "RSD" || !CanWrite(m.Role) {
			return ErrDenied
		}
		prior, e := s.Replay(tx, key, token)
		if e != nil {
			return e
		}
		if prior.ImportID != 0 {
			out = prior
			return nil
		}
		id, e := s.Existing(tx, inv)
		if e != nil {
			return e
		}
		if id != 0 {
			out.ImportID = id
			return ErrConflict
		}
		b, e := s.prepare(tx, inv, rev, q.selections, true)
		if errors.Is(e, ErrSelection) {
			return ErrStale
		}
		if e != nil {
			return e
		}
		if b.quote.revision != q.revision {
			return ErrStale
		}
		row := models.ReceiptImport{
			WorkspaceID:   s.WorkspaceID,
			UserID:        s.UserID,
			Merchant:      inv.Merchant,
			FiscalTime:    inv.FiscalTime,
			TotalMinor:    q.TotalMinor,
			InvoiceDigest: invoiceKey(inv),
			KeyDigest:     digest(key),
			QuoteDigest:   digest(token),
		}
		if e = tx.Create(&row).Error; e != nil {
			return e
		}
		if e = s.write(tx, &row, b); e != nil {
			return e
		}
		out, e = summary(row)
		created = e == nil
		return e
	})
	return
}

func (s Scope) write(tx *gorm.DB, row *models.ReceiptImport, b batch) error {
	for i, t := range b.targets {
		if t.item.ID == 0 {
			res := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&t.item)
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected != 1 {
				return ErrStale
			}
		}
		if !t.link.Active {
			if _, err := database.EnsureWorkspaceIngredient(tx, s.WorkspaceID, t.item.ID); err != nil {
				return err
			}
		}
		p := &b.quote.Prices[i]
		qty, err := strconv.ParseFloat(p.Quantity, 64)
		if err != nil || qty <= 0 {
			return ErrSelection
		}
		price := models.Price{
			IngredientID: t.item.ID,
			UserID:       s.UserID,
			WorkspaceID:  &s.WorkspaceID,
			Price:        float64(p.TotalMinor) / 100,
			Quantity:     qty,
			Unit:         p.Unit,
			Date:         row.FiscalTime,
		}
		if err = tx.Create(&price).Error; err != nil {
			return err
		}
		p.IngredientID = t.item.ID
		p.PriceID = price.ID
	}
	done := map[string]bool{}
	for _, l := range b.lines {
		p := b.quote.Prices[l.index]
		in := l.selection
		for _, part := range l.value.Lines {
			line := models.ReceiptImportLine{
				ReceiptImportID: row.ID,
				PriceID:         p.PriceID,
				ProductKey:      l.key,
				ProductName:     l.group.Name,
				GroupID:         l.group.ID,
				SourceIndex:     part.Index,
				Selected:        part.Selected,
				SourceUnit:      l.group.Unit,
				PackSize:        in.PackSize,
				PackUnit:        in.PackUnit,
				Quantity:        part.Quantity,
				Unit:            p.Unit,
				TotalMinor:      part.TotalMinor,
			}
			if err := tx.Create(&line).Error; err != nil {
				return err
			}
		}
		if done[l.key] || in.MappingAction == "keep" {
			continue
		}
		done[l.key] = true
		if in.MappingAction == "forget" {
			if err := tx.Where("workspace_id = ? AND product_key = ?", s.WorkspaceID, l.key).Delete(&models.ReceiptMapping{}).Error; err != nil {
				return err
			}
			continue
		}
		rule := models.ReceiptMapping{
			WorkspaceID:  s.WorkspaceID,
			ProductKey:   l.key,
			IngredientID: p.IngredientID,
			PackSize:     in.PackSize,
			PackUnit:     in.PackUnit,
			Revision:     1,
		}
		update := map[string]any{"ingredient_id": p.IngredientID, "pack_size": in.PackSize, "pack_unit": in.PackUnit, "revision": gorm.Expr("receipt_mappings.revision + 1")}
		if err := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "workspace_id"}, {Name: "product_key"}}, DoUpdates: clause.Assignments(update)}).Create(&rule).Error; err != nil {
			return err
		}
	}
	raw, err := json.Marshal(b.quote.Prices)
	if err != nil {
		return err
	}
	row.PricesJSON = string(raw)
	return tx.Model(row).Update("prices_json", row.PricesJSON).Error
}
