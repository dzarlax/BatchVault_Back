package services

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"math/big"
	"mobile-backend-go/database"
	"mobile-backend-go/models"
	"sort"

	"time"
)

type CookingConflict struct {
	Code    string
	Message string
}

func (e *CookingConflict) Error() string         { return e.Message }
func cookingConflict(code, message string) error { return &CookingConflict{code, message} }

type CookingService struct {
	DB          *gorm.DB
	WorkspaceID uint
	UserID      uint
}

func hashCooking(value any) string {
	b, _ := json.Marshal(value)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
func stockNumber(s string) (*big.Rat, error) { return cookingRat(s, "quantity", true) }
func stockText(r *big.Rat) string            { s, _ := cookingString(r); return s }
func subtractStock(a, b string) (string, error) {
	x, e := stockNumber(a)
	if e != nil {
		return "", e
	}
	y, e := stockNumber(b)
	if e != nil {
		return "", e
	}
	x.Sub(x, y)
	if x.Sign() < 0 {
		return "", cookingConflict("insufficient_stock", "Insufficient available stock")
	}
	return stockText(x), nil
}
func addStock(a, b string) (string, error) {
	x, e := stockNumber(a)
	if e != nil {
		return "", e
	}
	y, e := stockNumber(b)
	if e != nil {
		return "", e
	}
	return cookingString(x.Add(x, y))
}
func stockState(tx *gorm.DB, ws uint) (models.CookingWorkspaceState, error) {
	v := models.CookingWorkspaceState{WorkspaceID: ws, Version: 1}
	err := tx.Where("workspace_id = ?", ws).First(&v).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return v, nil
	}
	return v, err
}
func cookingStockView(tx *gorm.DB, ws uint) (models.CookingStock, error) {
	state, e := stockState(tx, ws)
	if e != nil {
		return models.CookingStock{}, e
	}
	out := models.CookingStock{Version: state.Version, Lots: []models.CookingStockLot{}, Events: []models.CookingEvent{}}
	if e = tx.Where("workspace_id = ?", ws).Order("id ASC").Find(&out.Lots).Error; e != nil {
		return out, e
	}
	if e = tx.Where("workspace_id = ?", ws).Order("id DESC").Limit(200).Find(&out.Events).Error; e != nil {
		return out, e
	}
	for i := range out.Lots {
		out.Lots[i].Available, e = subtractStock(out.Lots[i].Quantity, out.Lots[i].Reserved)
		if e != nil {
			return out, e
		}
	}
	return out, nil
}
func (s CookingService) Stock() (models.CookingStock, error) {
	return cookingStockView(s.DB, s.WorkspaceID)
}
func (s CookingService) Run(id uint) (models.CookingRun, error) { return s.runView(s.DB, id) }
func (s CookingService) runView(tx *gorm.DB, id uint) (models.CookingRun, error) {
	var run models.CookingRun
	if e := tx.Where("id = ? AND workspace_id = ?", id, s.WorkspaceID).First(&run).Error; e != nil {
		return run, e
	}
	if e := s.refreshPlanUses(tx, &run); e != nil {
		return run, e
	}
	run.Events = []models.CookingEvent{}
	run.Lots = []models.CookingStockLot{}
	if e := tx.Where("workspace_id = ? AND run_id = ?", s.WorkspaceID, id).Order("id ASC").Find(&run.Events).Error; e != nil {
		return run, e
	}
	if err := s.loadPackaging(tx, &run); err != nil {
		return run, err
	}
	stock, e := cookingStockView(tx, s.WorkspaceID)
	if e != nil {
		return run, e
	}
	run.StockVersion = stock.Version
	for _, l := range stock.Lots {
		if l.RunID == run.ID {
			run.Lots = append(run.Lots, l)
		}
	}
	e = s.detectOrderChanges(tx, &run)
	return run, e
}
func (s CookingService) detectOrderChanges(tx *gorm.DB, run *models.CookingRun) error {
	var e error
	var current []models.Order
	if len(run.PlanInput.OrderIDs) > 0 {
		if e = tx.Where("workspace_id = ? AND id IN ?", s.WorkspaceID, run.PlanInput.OrderIDs).Preload("Items").Order("id ASC").Find(&current).Error; e != nil {
			return e
		}
		original := map[uint]models.CookingOrderLine{}
		for _, l := range run.Plan.OrderLines {
			original[l.OrderItemID] = l
		}
		seen := map[uint]bool{}
		for _, o := range current {
			for _, i := range o.Items {
				old, ok := original[i.ID]
				if !ok {
					run.OrderChanges = append(run.OrderChanges, models.CookingIssue{Code: "order_changed", Message: "An item was added after planning", ProductID: i.ProductID})
				} else {
					seen[i.ID] = true
					if old.Quantity != i.Quantity || old.ProductID != currentVariantID(i) || o.Status == "canceled" || o.Status == "finished" {
						run.OrderChanges = append(run.OrderChanges, models.CookingIssue{Code: "order_changed", Message: "Order demand has changed since this cooking was planned", ProductID: i.ProductID})
					}
				}
			}
		}
		for id := range original {
			if !seen[id] {
				run.OrderChanges = append(run.OrderChanges, models.CookingIssue{Code: "order_changed", Message: "An original order item is no longer available"})
			}
		}
	}
	return nil
}
func (s CookingService) List(cursor uint) ([]models.CookingRun, *uint, error) {
	rows := []models.CookingRun{}
	q := s.DB.Where("workspace_id = ?", s.WorkspaceID)
	if cursor > 0 {
		q = q.Where("id < ?", cursor)
	}
	if e := q.Order("id DESC").Limit(51).Find(&rows).Error; e != nil {
		return nil, nil, e
	}
	var next *uint
	if len(rows) > 50 {
		n := rows[49].ID
		next = &n
		rows = rows[:50]
	}
	state, e := stockState(s.DB, s.WorkspaceID)
	if e != nil {
		return nil, nil, e
	}
	for i := range rows {
		if e := s.refreshPlanUses(s.DB, &rows[i]); e != nil {
			return nil, nil, e
		}
		rows[i].StockVersion = state.Version
		rows[i].Events = []models.CookingEvent{}
		rows[i].Lots = []models.CookingStockLot{}
	}
	return rows, next, nil
}
func (s CookingService) Receipt(id string) (json.RawMessage, error) {
	var event models.CookingEvent
	if e := s.DB.Where("workspace_id = ? AND operation_id = ?", s.WorkspaceID, id).First(&event).Error; e != nil {
		return nil, e
	}
	return event.Result, nil
}
func (s CookingService) mutate(kind, op string, input any, fn func(*gorm.DB, *models.CookingWorkspaceState) (uint, error)) (json.RawMessage, error) {
	parsed, parseErr := uuid.Parse(op)
	if parseErr != nil || parsed == uuid.Nil {
		return nil, cookingError("invalid_operation_id", "operation_id", "A stable UUID operation ID is required")
	}
	digest := hashCooking(input)
	var result json.RawMessage
	e := database.CookingTransaction(s.DB, s.WorkspaceID, func(tx *gorm.DB, state *models.CookingWorkspaceState) error {
		var prior models.CookingEvent
		e := tx.Where("workspace_id = ? AND operation_id = ?", s.WorkspaceID, op).First(&prior).Error
		if e == nil {
			if prior.RequestHash != digest || prior.Kind != kind {
				return cookingConflict("operation_mismatch", "This operation ID was already used for a different request")
			}
			result = prior.Result
			return nil
		}
		if !errors.Is(e, gorm.ErrRecordNotFound) {
			return e
		}
		var reused int64
		if e := tx.Model(&models.ProgressReceipt{}).Where("workspace_id = ? AND operation_id = ?", s.WorkspaceID, parsed.String()).Count(&reused).Error; e != nil {
			return e
		}
		if reused != 0 {
			return cookingConflict("operation_mismatch", "Operation ID already used for progress")
		}
		runID, e := fn(tx, state)
		if e != nil {
			return e
		}
		state.Version++
		if e = tx.Save(state).Error; e != nil {
			return e
		}
		payload, e := json.Marshal(input)
		if e != nil {
			return e
		}
		event := models.CookingEvent{WorkspaceID: s.WorkspaceID, RunID: runID, UserID: s.UserID, OperationID: op, RequestHash: digest, Kind: kind, Payload: payload}
		if e = tx.Create(&event).Error; e != nil {
			return e
		}
		var view any
		if runID == 0 || kind == "adjustment" {
			v, e := cookingStockView(tx, s.WorkspaceID)
			if e != nil {
				return e
			}
			view = v
		} else {
			v, e := s.runView(tx, runID)
			if e != nil {
				return e
			}
			view = v
		}
		result, e = json.Marshal(view)
		if e != nil {
			return e
		}
		return tx.Model(&event).Update("result", result).Error
	})
	return result, e
}
func versionCooking(actual, wanted uint) error {
	if actual != wanted {
		return cookingConflict("stale_version", "This cooking or stock changed; refresh before saving")
	}
	return nil
}
func (s CookingService) sourceLocks(tx *gorm.DB, orderIDs []uint) error {
	if tx.Dialector.Name() != "postgres" {
		return nil
	}
	for _, model := range []any{&models.Package{}, &models.Product{}, &models.Recipe{}} {
		if e := tx.Model(model).Clauses(clause.Locking{Strength: "UPDATE"}).Where("workspace_id = ?", s.WorkspaceID).Order("id ASC").Find(model).Error; e != nil {
			return e
		}
	}
	if len(orderIDs) > 0 {
		var orders []models.Order
		return tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("workspace_id = ? AND id IN ?", s.WorkspaceID, orderIDs).Order("id ASC").Find(&orders).Error
	}
	return nil
}
func (s CookingService) loadPlan(tx *gorm.DB, input models.CookingPlanInput) (cookingQuote, error) {
	out := cookingQuote{}
	out.ActiveRuns = []models.CookingActiveRun{}
	if len(input.OrderIDs) > 100 || len(input.Extras) > 100 || len(input.StockUses) > 100 {
		return out, cookingError("too_many_rows", "", "At most 100 input rows are supported")
	}
	var ownRun uint
	if input.RunID != nil {
		var ownerRun models.CookingRun
		if err := tx.Where("workspace_id = ? AND id = ?", s.WorkspaceID, *input.RunID).First(&ownerRun).Error; err != nil {
			return out, err
		}
		ownRun = ownerRun.ID
	}
	seen := map[uint]bool{}
	for _, id := range input.OrderIDs {
		if id == 0 || seen[id] {
			return out, cookingError("invalid_order", "order_ids", "Orders must be unique positive IDs")
		}
		seen[id] = true
	}
	var orders []models.Order
	if len(input.OrderIDs) > 0 {
		if e := tx.Where("workspace_id = ? AND id IN ?", s.WorkspaceID, input.OrderIDs).Preload("Items", func(db *gorm.DB) *gorm.DB { return db.Order("id ASC") }).Order("id ASC").Find(&orders).Error; e != nil {
			return out, e
		}
	}
	products := []models.Product{}
	recipes := []models.Recipe{}
	if e := tx.Where("workspace_id = ?", s.WorkspaceID).Preload("Package", "workspace_id = ?", s.WorkspaceID).Preload("CostComponents", "workspace_id = ?", s.WorkspaceID).Preload("AssortmentComponents", "workspace_id = ?", s.WorkspaceID).Order("id ASC").Find(&products).Error; e != nil {
		return out, e
	}
	if e := tx.Where("workspace_id = ?", s.WorkspaceID).Preload("RecipeIngredients", func(db *gorm.DB) *gorm.DB { return db.Order("id ASC") }).Preload("RecipeIngredients.Ingredient").Order("id ASC").Find(&recipes).Error; e != nil {
		return out, e
	}
	if err := checkCookingOrders(input.OrderIDs, orders, products, recipes); err != nil {
		return out, err
	}
	if !input.IncludeReady {
		for _, o := range orders {
			if o.Status == "ready" {
				return out, cookingError("confirm_ready", "include_ready", "Confirm adding ready orders to production")
			}
		}
	}
	raw, e := BuildCookingPlan(orders, products, recipes, input.Extras, input.BaseSelections)
	if e != nil {
		return out, e
	}
	if len(raw.Flavors) == 0 {
		return out, cookingError("empty_plan", "order_ids", "Select orders or add a recipe for make-ahead cooking")
	}
	flavorSet := map[uint]bool{}
	for _, f := range raw.Flavors {
		flavorSet[f.RecipeID] = true
	}
	for id := range input.BaseSelections {
		if !flavorSet[id] {
			return out, cookingError("invalid_base_selection", "base_selections", "Select a base only for a recipe in this plan")
		}
	}
	// Make-ahead cooking still needs package choices, without adding their demand.
	packing := map[uint]models.CookingProductSnapshot{}
	for _, v := range raw.Products {
		packing[v.ID] = v
	}
	for _, p := range products {
		if _, ok := packing[p.ID]; ok {
			continue
		}
		one := models.Order{ID: 0, Items: []models.OrderItem{{ProductID: p.ID, Quantity: 1}}}
		candidate, err := BuildCookingPlan([]models.Order{one}, products, recipes, nil, input.BaseSelections)
		if err != nil {
			continue
		}
		for _, spec := range candidate.Products {
			valid := true
			for _, c := range spec.Components {
				if !flavorSet[c.RecipeID] {
					valid = false
				}
			}
			if valid {
				packing[spec.ID] = spec
			}
		}
	}
	raw.Products = []models.CookingProductSnapshot{}
	for _, v := range packing {
		raw.Products = append(raw.Products, v)
	}
	sort.Slice(raw.Products, func(i, j int) bool { return raw.Products[i].ID < raw.Products[j].ID })
	out.catalogSignature = cookingCatalogSignature(raw, input)
	out.Plan = raw
	// Already held or handed-out packages cover the same order item, never another one.
	itemIDs := []uint{}
	for _, l := range raw.OrderLines {
		itemIDs = append(itemIDs, l.OrderItemID)
	}
	coverage := map[uint]int{}
	ownHolds := map[uint]*big.Rat{}
	if ownRun > 0 {
		var held []models.CookingStockAllocation
		if e = tx.Where("workspace_id = ? AND run_id = ? AND state = ?", s.WorkspaceID, ownRun, "held").Find(&held).Error; e != nil {
			return out, e
		}
		for _, a := range held {
			n, e := stockNumber(a.Quantity)
			if e != nil {
				return out, e
			}
			if ownHolds[a.LotID] == nil {
				ownHolds[a.LotID] = new(big.Rat)
			}
			ownHolds[a.LotID].Add(ownHolds[a.LotID], n)
		}
	}
	if len(itemIDs) > 0 {
		type coveredLine struct {
			OrderItemID uint
			Quantity    string
			RunID       uint
			State       string
			PhysicalKey string
		}
		keys := map[uint]string{}
		for _, spec := range raw.Products {
			keys[spec.ID] = spec.PhysicalKey
		}
		expected := map[uint]string{}
		for _, line := range raw.OrderLines {
			expected[line.OrderItemID] = keys[line.ProductID]
		}
		var allocs []coveredLine
		if e = tx.Table("cooking_stock_allocations AS a").Select("a.order_item_id, a.quantity, a.run_id, a.state, l.physical_key").Joins("JOIN cooking_stock_lots AS l ON l.id = a.lot_id AND l.workspace_id = a.workspace_id").Joins("JOIN order_items AS i ON i.id = a.order_item_id AND i.product_id = l.product_id AND i.deleted_at IS NULL").Where("a.workspace_id = ? AND a.kind = ? AND a.order_item_id IN ? AND a.state IN ?", s.WorkspaceID, "order", itemIDs, []string{"held", "consumed"}).Find(&allocs).Error; e != nil {
			return out, e
		}
		for _, a := range allocs {
			if expected[a.OrderItemID] != a.PhysicalKey {
				return out, cookingConflict("configuration_mismatch", "Review the package held for this order line")
			}
			n, e := stockNumber(a.Quantity)
			if e != nil {
				return out, e
			}
			if !n.IsInt() {
				return out, fmt.Errorf("invalid package allocation")
			}
			if a.RunID != ownRun || a.State != "held" {
				coverage[a.OrderItemID] += int(n.Num().Int64())
			}
		}
	}
	needs := map[uint]*big.Rat{}
	for _, f := range raw.Flavors {
		n, e := stockNumber(f.TargetFinishedG)
		if e != nil {
			return out, e
		}
		needs[f.RecipeID] = n
	}
	specs := map[uint]models.CookingProductSnapshot{}
	for _, p := range raw.Products {
		specs[p.ID] = p
	}
	for _, l := range raw.OrderLines {
		n := coverage[l.OrderItemID]
		if n > l.Quantity {
			n = l.Quantity
		}
		for _, c := range specs[l.ProductID].Components {
			v, _ := stockNumber(c.QuantityG)
			v.Mul(v, big.NewRat(int64(n), 1))
			needs[c.RecipeID].Sub(needs[c.RecipeID], v)
		}
	}
	stock, e := cookingStockView(tx, s.WorkspaceID)
	if e != nil {
		return out, e
	}
	out.Stock = stock
	out.StockVersion = stock.Version
	lots := map[uint]models.CookingStockLot{}
	for _, l := range stock.Lots {
		if held := ownHolds[l.ID]; held != nil {
			free, _ := stockNumber(l.Available)
			l.Available = stockText(free.Add(free, held))
		}
		lots[l.ID] = l
	}
	selected := map[uint]*big.Rat{}
	remainingByProduct := map[uint]int{}
	for _, l := range raw.OrderLines {
		n := l.Quantity - coverage[l.OrderItemID]
		if n > 0 {
			remainingByProduct[l.ProductID] += n
		}
	}
	orderedUses := append([]models.CookingStockUse{}, input.StockUses...)
	sort.SliceStable(orderedUses, func(i, j int) bool {
		return lots[orderedUses[i].LotID].Kind == "packaged" && lots[orderedUses[j].LotID].Kind != "packaged"
	})
	for _, use := range orderedUses {
		l, ok := lots[use.LotID]
		if !ok {
			return out, gorm.ErrRecordNotFound
		}
		if selected[l.ID] != nil {
			return out, cookingError("duplicate_source", "stock_uses", "A stock lot can only be selected once")
		}

		qty, e := cookingRat(use.Quantity, "stock_uses.quantity", false)
		if e != nil {
			return out, e
		}
		selected[l.ID] = qty
		free, err := stockNumber(l.Available)
		if err != nil {
			return out, err
		}
		if qty.Cmp(free) > 0 {
			return out, cookingConflict("insufficient_stock", "Selected stock is no longer available")
		}
		if l.Kind == "bulk" {
			target, ok := needs[l.RecipeID]
			if !ok || l.Unit != "g" || qty.Cmp(target) > 0 {
				return out, cookingError("invalid_source", "stock_uses", "Bulk stock exceeds the required flavor amount")
			}
			target.Sub(target, qty)
		} else {
			spec, ok := specs[lotKey(l)]
			if !ok || !qty.IsInt() || qty.Num().Int64() > int64(remainingByProduct[lotKey(l)]) || !matchesPack(l, spec) {
				return out, cookingError("invalid_source", "stock_uses", "Select compatible whole packages needed by the selected orders")
			}
			remainingByProduct[lotKey(l)] -= int(qty.Num().Int64())
			for _, c := range spec.Components {
				v, _ := stockNumber(c.QuantityG)
				v.Mul(v, qty)
				needs[c.RecipeID].Sub(needs[c.RecipeID], v)
			}
		}
	}
	out.StockOptions = make([]models.CookingStockOption, 0)
	for _, original := range stock.Lots {
		lot := lots[original.ID]
		if opt, relevant := planStockOption(lot, specs, remainingByProduct, needs, selected[lot.ID]); relevant {
			out.StockOptions = append(out.StockOptions, opt)
		}
	}
	for i := range out.Plan.Flavors {
		f := &out.Plan.Flavors[i]
		n := needs[f.RecipeID]
		if n.Sign() < 0 {
			n.SetInt64(0)
		}
		if f.SuggestedMeatG != nil && stockText(n) != f.TargetFinishedG {
			text, err := suggestedBaseGrams(*f, n)
			if err != nil {
				return out, err
			}
			f.SuggestedMeatG = &text
		}
		f.TargetFinishedG = stockText(n)
	}
	out.Plan.UsableYieldByIngredient, e = loadUsableYields(tx, s.WorkspaceID, out.Plan.Flavors)
	if e != nil {
		return out, e
	}
	out.Plan.ShoppingList, e = shoppingListWithYield(out.Plan.Flavors, out.Plan.UsableYieldByIngredient)
	if e != nil {
		return out, e
	}
	out.SourceSignature = cookingPreviewSignature(s.WorkspaceID, ownRun, input, out.Plan)
	if len(input.OrderIDs) > 0 {
		var links []models.CookingRunOrder
		if e = tx.Where("workspace_id = ? AND order_id IN ?", s.WorkspaceID, input.OrderIDs).Find(&links).Error; e != nil {
			return out, e
		}
		runIDs := []uint{}
		for _, l := range links {
			runIDs = append(runIDs, l.RunID)
		}
		if len(runIDs) > 0 {
			var runs []models.CookingRun
			if e = tx.Where("workspace_id = ? AND id IN ? AND state <> ?", s.WorkspaceID, runIDs, "archived").Order("id ASC").Find(&runs).Error; e != nil {
				return out, e
			}
			for _, r := range runs {
				if r.ID != ownRun {
					out.ActiveRuns = append(out.ActiveRuns, models.CookingActiveRun{ID: r.ID, Title: r.Title})
				}
			}
		}
	}
	return out, nil
}
func (s CookingService) Plan(input models.CookingPlanInput) (models.CookingPlanPreview, error) {
	var out models.CookingPlanPreview
	e := database.CostingTransaction(s.DB, true, func(tx *gorm.DB) error { v, e := s.loadPlan(tx, input); out = v.CookingPlanPreview; return e })
	return out, e
}
func (s CookingService) Create(input models.CookingCreateInput) (json.RawMessage, error) {
	return s.mutate("plan", input.OperationID, input, func(tx *gorm.DB, state *models.CookingWorkspaceState) (uint, error) {
		if input.RunID != nil {
			return 0, cookingError("invalid_run_id", "run_id", "New cooking cannot reuse another cooking reservation")
		}
		if e := versionCooking(state.Version, input.StockVersion); e != nil {
			return 0, e
		}
		if e := s.sourceLocks(tx, input.OrderIDs); e != nil {
			return 0, e
		}
		preview, e := s.loadPlan(tx, input.CookingPlanInput)
		if e != nil {
			return 0, e
		}
		if preview.SourceSignature != input.SourceSignature {
			return 0, cookingConflict("stale_source", "Recipe, product or order changed; calculate the plan again")
		}
		if e := requireCookingBases(preview.Plan); e != nil {
			return 0, e
		}
		acknowledged := map[uint]bool{}
		for _, id := range input.AcknowledgedRunIDs {
			acknowledged[id] = true
		}
		for _, run := range preview.ActiveRuns {
			if !acknowledged[run.ID] {
				return 0, cookingConflict("already_planned", "These orders are already part of another cooking; review and acknowledge it")
			}
		}
		date, e := cookingDate(input.Date, time.Now())
		if e != nil {
			return 0, e
		}
		if len(input.Title) > 200 {
			return 0, cookingError("invalid_title", "title", "Title must be at most 200 characters")
		}
		if input.Title == "" {
			input.Title = "Cooking " + date.Format("2006-01-02")
		}
		run := models.CookingRun{WorkspaceID: s.WorkspaceID, UserID: s.UserID, Date: date, Title: input.Title, State: "draft", Version: 1, SourceSignature: preview.catalogSignature, Plan: preview.Plan, PlanInput: input.CookingPlanInput, ActualOutput: []models.CookingComponent{}}
		if e = tx.Create(&run).Error; e != nil {
			return 0, e
		}
		for _, f := range run.Plan.Flavors {
			if e = tx.Create(&models.CookingRunFlavor{WorkspaceID: s.WorkspaceID, RunID: run.ID, RecipeID: f.RecipeID, ActualMeatG: "0", RecipeSnapshot: f.RecipeSnapshot}).Error; e != nil {
				return 0, e
			}
		}
		for _, l := range run.Plan.OrderLines {
			if e = tx.Create(&models.CookingRunOrder{WorkspaceID: s.WorkspaceID, RunID: run.ID, OrderID: l.OrderID, OrderItemID: l.OrderItemID, Quantity: l.Quantity}).Error; e != nil {
				return 0, e
			}
		}
		if e = s.holdPlanStock(tx, &run, input.StockUses); e != nil {
			return 0, e
		}
		return run.ID, nil
	})
}
func (s CookingService) PreparationPreview(input models.CookingPreparationInput) (models.CookingPreparation, error) {
	var plan models.CookingPlan
	if input.RunID != nil {
		run, e := s.Run(*input.RunID)
		if e != nil {
			return models.CookingPreparation{}, e
		}
		if input.Cost != nil {
			prep, e := CalculateCookingPreparation(run.Plan, input)
			if e != nil {
				return prep, e
			}
			run.Preparation = &prep
			e = database.CostingTransaction(s.DB, true, func(tx *gorm.DB) error {
				costs, e := s.costPlan(tx, run, input.Cost, nil, nil, false)
				if e == nil {
					prep.CostPreview = &costs.CookingCostPreview
				}
				return e
			})
			return prep, e
		}
		plan = run.Plan
	} else {
		if input.Cost != nil {
			return models.CookingPreparation{}, expenseError()
		}
		if input.RecipeID == nil {
			return models.CookingPreparation{}, cookingError("missing_recipe", "recipe_id", "A recipe or cooking run is required")
		}
		v, e := s.Plan(models.CookingPlanInput{Extras: []models.CookingExtraInput{{RecipeID: *input.RecipeID, FinishedG: "0"}}})
		if e != nil {
			return models.CookingPreparation{}, e
		}
		plan = v.Plan
	}
	return CalculateCookingPreparation(plan, input)
}
func (s CookingService) Prepare(id uint, input models.CookingPreparationInput) (json.RawMessage, error) {
	return s.mutate("preparation", input.OperationID, struct {
		RunID uint
		Input models.CookingPreparationInput
	}{id, input}, func(tx *gorm.DB, state *models.CookingWorkspaceState) (uint, error) {
		var run models.CookingRun
		if e := tx.Where("id = ? AND workspace_id = ?", id, s.WorkspaceID).First(&run).Error; e != nil {
			return 0, e
		}
		if e := versionCooking(run.Version, input.Version); e != nil {
			return 0, e
		}
		if e := ensureNoTracking(tx, run); e != nil {
			return 0, e
		}
		if run.State == "cooked" || run.State == "archived" {
			return 0, cookingConflict("state_conflict", "Preparation is immutable after output is recorded")
		}
		if e := s.sourceLocks(tx, run.PlanInput.OrderIDs); e != nil {
			return 0, e
		}
		// An existing run already records the selected orders.
		sourceInput := run.PlanInput
		sourceInput.IncludeReady = true
		sourceInput.StockUses = nil
		source, e := s.loadPlan(tx, sourceInput)
		if e != nil {
			return 0, e
		}
		if source.catalogSignature != run.SourceSignature || input.SourceSignature != run.SourceSignature {
			return 0, cookingConflict("stale_source", "The recipe or order changed; review a new cooking plan")
		}
		prep, e := CalculateCookingPreparation(run.Plan, input)
		if e != nil {
			return 0, e
		}
		for _, f := range prep.Flavors {
			for _, ri := range f.RecipeSnapshot.Ingredients {
				if e = database.RequireWorkspaceIngredient(tx, s.WorkspaceID, ri.IngredientID); e != nil {
					return 0, cookingError("inactive_ingredient", "ingredient_id", "A recipe ingredient is not active in this workspace")
				}
			}
		}
		run.Preparation = &prep
		if input.Cost != nil {
			costs, e := s.costPlan(tx, run, input.Cost, nil, nil, true)
			if e != nil {
				return 0, e
			}
			prep.CostPreview = &costs.CookingCostPreview
			if e = costs.record(tx, run, input.OperationID); e != nil {
				return 0, e
			}
		}
		run.State = "prepared"
		run.Version++
		if e = tx.Omit("Events", "Lots").Save(&run).Error; e != nil {
			return 0, e
		}
		if input.TrackProgress {
			if e = s.initializeProgress(tx, run); e != nil {
				return 0, e
			}
		}
		for _, f := range prep.Flavors {
			if e = tx.Model(&models.CookingRunFlavor{}).Where("workspace_id = ? AND run_id = ? AND recipe_id = ?", s.WorkspaceID, id, f.RecipeID).Updates(map[string]any{"actual_meat_g": f.ActualMeatG, "recipe_snapshot": mustCookingJSON(f.RecipeSnapshot)}).Error; e != nil {
				return 0, e
			}
		}
		return id, nil
	})
}
func mustCookingJSON(v any) string { b, _ := json.Marshal(v); return string(b) }
