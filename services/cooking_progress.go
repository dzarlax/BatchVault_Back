package services

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"mobile-backend-go/constants"
	"mobile-backend-go/database"
	"mobile-backend-go/models"
)

var ErrProgressForbidden = errors.New("cooking progress access denied")

// Disabling new journals leaves existing drafts recoverable.
func ProgressEnabled() bool {
	return strings.EqualFold(strings.TrimSpace(os.Getenv("COOKING_ENABLED")), "true") && !strings.EqualFold(strings.TrimSpace(os.Getenv("COOKING_PROGRESS_ENABLED")), "false")
}

func (s CookingService) progressAccess(tx *gorm.DB, write bool) error {
	var member models.WorkspaceMember
	query := tx.Where("workspace_id = ? AND user_id = ?", s.WorkspaceID, s.UserID)
	if write && tx.Dialector.Name() == "postgres" {
		query = query.Clauses(clause.Locking{Strength: "SHARE"})
	}
	if err := query.First(&member).Error; err != nil {
		return err
	}
	if !constants.IsValidWorkspaceRole(member.Role) || (write && member.Role == constants.WorkspaceRoleViewer) {
		return ErrProgressForbidden
	}
	return nil
}

func readProgress(tx *gorm.DB, ws, id uint) (models.CookingProgress, error) {
	var p models.CookingProgress
	err := tx.Where("workspace_id = ? AND run_id = ?", ws, id).Limit(1).Find(&p).Error
	return p, err
}

func (s CookingService) Progress(id uint) (models.CookingProgress, error) {
	var run models.CookingRun
	if err := s.progressAccess(s.DB, false); err != nil {
		return models.CookingProgress{}, err
	}
	if err := s.DB.Select("id").Where("workspace_id = ? AND id = ?", s.WorkspaceID, id).First(&run).Error; err != nil {
		return models.CookingProgress{}, err
	}
	return readProgress(s.DB, s.WorkspaceID, id)
}

func (s CookingService) ActiveProgress() ([]models.CookingProgress, error) {
	if err := s.progressAccess(s.DB, false); err != nil {
		return nil, err
	}
	items := []models.CookingProgress{}
	err := s.DB.Where("workspace_id = ? AND closed = ?", s.WorkspaceID, false).Order("run_id").Find(&items).Error
	return items, err
}

func ensureNoTracking(tx *gorm.DB, run models.CookingRun) error {
	p, err := readProgress(tx, run.WorkspaceID, run.ID)
	if err != nil {
		return err
	}
	if p.Revision != 0 && !p.Closed {
		return cookingConflict("progress_active", "Finish or release tracking before changing this run")
	}
	return nil
}

func (s CookingService) initializeProgress(tx *gorm.DB, run models.CookingRun) error {
	if !ProgressEnabled() {
		return cookingConflict("progress_disabled", "New tracking is disabled")
	}
	if err := s.progressAccess(tx, true); err != nil {
		return err
	}
	prev, err := readProgress(tx, s.WorkspaceID, run.ID)
	if err != nil {
		return err
	}
	if prev.Revision != 0 {
		return cookingConflict("progress_closed", "This run already has tracking history")
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	j := models.ProgressJournal{Version: run.Version, Signature: run.SourceSignature, Marinade: map[uint]models.ProgressTimer{}, Loads: []models.ProgressLoad{}, Counts: map[string]int{}}
	for _, f := range run.Preparation.Flavors {
		v, e := stockNumber(f.ActualMeatG)
		if e != nil {
			return e
		}
		if v.Sign() > 0 {
			j.Marinade[f.RecipeID] = models.ProgressTimer{Start: now, Minutes: 180}
		}
	}
	if len(j.Marinade) == 0 {
		return cookingError("empty_preparation", "flavors", "Allocate some weight before starting tracking")
	}
	return tx.Create(&models.CookingProgress{WorkspaceID: s.WorkspaceID, RunID: run.ID, Revision: 1, Journal: j}).Error
}

// SaveProgress takes the stock lock for ordering with Results but never bumps
// run or stock versions. Its receipt and snapshot are one atomic write.
func (s CookingService) SaveProgress(id uint, input models.ProgressInput) (json.RawMessage, error) {
	op, err := uuid.Parse(input.OperationID)
	if err != nil || op == uuid.Nil || input.ExpectedRevision == nil {
		return nil, cookingError("invalid_progress", "operation_id", "Provide a UUID and expected revision")
	}
	input.OperationID = op.String()
	digest := hashCooking(input)
	var result json.RawMessage
	err = database.CookingTransaction(s.DB, s.WorkspaceID, func(tx *gorm.DB, _ *models.CookingWorkspaceState) error {
		if e := s.progressAccess(tx, true); e != nil {
			return e
		}
		var receipt models.ProgressReceipt
		e := tx.Where("workspace_id = ? AND operation_id = ?", s.WorkspaceID, input.OperationID).First(&receipt).Error
		if e == nil {
			if receipt.UserID != s.UserID || receipt.RunID != id || receipt.RequestHash != digest {
				return cookingConflict("operation_mismatch", "Progress request does not match its receipt")
			}
			result = receipt.Result
			return nil
		}
		if !errors.Is(e, gorm.ErrRecordNotFound) {
			return e
		}
		var used int64
		if e = tx.Model(&models.CookingEvent{}).Where("workspace_id = ? AND LOWER(operation_id) IN ?", s.WorkspaceID, []string{op.String(), op.URN(), "{" + op.String() + "}", strings.ReplaceAll(op.String(), "-", "")}).Count(&used).Error; e != nil {
			return e
		}
		if used > 0 {
			return cookingConflict("operation_mismatch", "Operation ID already used for inventory")
		}
		var run models.CookingRun
		if e = tx.Where("id = ? AND workspace_id = ?", id, s.WorkspaceID).First(&run).Error; e != nil {
			return e
		}
		p, e := readProgress(tx, s.WorkspaceID, id)
		if e != nil {
			return e
		}
		if p.Revision != *input.ExpectedRevision || p.Closed {
			return cookingConflict("stale_progress", "Refresh the saved progress before editing")
		}
		if p.Revision == 0 && !ProgressEnabled() {
			return cookingConflict("progress_disabled", "New tracking is disabled")
		}
		if input.Journal.Released {
			if p.Revision == 0 || input.Journal.Version != p.Journal.Version || input.Journal.Signature != p.Journal.Signature {
				return cookingConflict("stale_progress", "No matching draft to release")
			}
			// Releasing equipment never replaces the last acknowledged draft.
			p.Journal.Released = true
			p.Closed = true
		} else {
			if err := s.checkProgressOrders(tx, &run); err != nil {
				return err
			}
			var rows []models.CookingProgress
			if e = tx.Where("workspace_id = ? AND run_id <> ? AND closed = ?", s.WorkspaceID, id, false).Find(&rows).Error; e != nil {
				return e
			}
			others := make([]models.ProgressJournal, 0, len(rows))
			for _, other := range rows {
				others = append(others, other.Journal)
			}
			var old *models.ProgressJournal
			if p.Revision != 0 {
				old = &p.Journal
			}
			if e = s.packingCoverage(tx, &run); e != nil {
				return e
			}
			if e = validateProgress(run, input.Journal, old, others, time.Now()); e != nil {
				return e
			}
			p.Journal = input.Journal
		}
		p.WorkspaceID = s.WorkspaceID
		p.RunID = id
		p.Revision++
		if e = tx.Save(&p).Error; e != nil {
			return e
		}
		result, e = json.Marshal(p)
		if e != nil {
			return e
		}
		return tx.Create(&models.ProgressReceipt{WorkspaceID: s.WorkspaceID, UserID: s.UserID, RunID: id, OperationID: input.OperationID, RequestHash: digest, Result: result}).Error
	})
	return result, err
}

func (s CookingService) checkProgressOrders(tx *gorm.DB, run *models.CookingRun) error {
	if err := s.detectOrderChanges(tx, run); err != nil {
		return err
	}
	if len(run.OrderChanges) > 0 {
		return cookingConflict("stale_source", "Order demand has changed")
	}
	return nil
}

func (s CookingService) closeProgress(tx *gorm.DB, run models.CookingRun, input models.CookingResultInput) (map[string]int, error) {
	p, err := readProgress(tx, s.WorkspaceID, run.ID)
	if err != nil {
		return nil, err
	}
	if p.Revision == 0 || p.Closed {
		if input.ProgressRevision != nil || input.ConfirmedCounts != nil || input.OutputSources != nil || input.RemainderG != nil {
			return nil, cookingConflict("stale_progress", "Tracking is not active")
		}
		return nil, nil
	}
	if err = s.progressAccess(tx, true); err != nil {
		return nil, err
	}
	if input.ProgressRevision == nil || *input.ProgressRevision != p.Revision {
		return nil, cookingConflict("stale_progress", "Review the latest progress before saving results")
	}
	if err = s.checkProgressOrders(tx, &run); err != nil {
		return nil, err
	}
	if err = s.packingCoverage(tx, &run); err != nil {
		return nil, err
	}
	if input.ConfirmedCounts != nil && p.Journal.FirstPack != nil {
		if run.Preparation == nil || !run.Preparation.ByFlavor || !maps.Equal(input.ConfirmedCounts, p.Journal.Counts) {
			return nil, progressInvalid("Confirmed units differ from the saved draft")
		}
	} else if input.ConfirmedCounts != nil {
		if run.Preparation == nil || !run.Preparation.ByFlavor || len(p.Journal.Counts) != 0 || len(input.ConfirmedCounts) == 0 {
			return nil, progressInvalid("Confirm only new units when no packing draft exists")
		}
		now := time.Now().UTC()
		p.Journal.FirstPack = &now
		p.Journal.Counts = input.ConfirmedCounts
		for _, l := range run.Plan.OrderLines {
			key := fmt.Sprintf("%d-%d", l.OrderID, l.OrderItemID)
			if p.Journal.Counts[key] != l.Quantity-run.PrepackedUnits[key] {
				return nil, progressInvalid("Review missing packs before confirming")
			}
		}
		if err = validateProgress(run, p.Journal, nil, nil, now); err != nil {
			return nil, err
		}
	}
	if run.Preparation != nil && run.Preparation.ByFlavor && p.Journal.FirstPack != nil && input.ConfirmedCounts == nil {
		for _, line := range run.Plan.OrderLines {
			key := fmt.Sprintf("%d-%d", line.OrderID, line.OrderItemID)
			if p.Journal.Counts[key] < line.Quantity-run.PrepackedUnits[key] {
				return nil, progressInvalid("Confirm partial packing before posting inventory")
			}
		}
	}
	if err = validateProgressResults(run, p.Journal, input); err != nil {
		return nil, err
	}
	p.Closed = true
	p.Revision++
	return p.Journal.Counts, tx.Save(&p).Error
}
