package controllers

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"mobile-backend-go/database"
	"mobile-backend-go/models"
	"mobile-backend-go/services/receipts"
)

type receiptDraft struct {
	scope     receipts.Scope
	invoice   receipts.Invoice
	revisions receipts.Revisions
	expiry    time.Time
	quoteID   string
	quote     receipts.Quote
}

type receiptAPI struct {
	verify func(context.Context, string) (receipts.Invoice, error)
	mu     sync.Mutex
	drafts map[string]receiptDraft
}

func RegisterReceiptImports(parent *gin.RouterGroup) {
	api := &receiptAPI{verify: receipts.Verify, drafts: map[string]receiptDraft{}}
	api.register(parent)
}

func (api *receiptAPI) register(parent *gin.RouterGroup) {
	r := parent.Group("/receipt-imports", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		if strings.TrimSpace(c.GetHeader("X-Workspace-ID")) == "" {
			c.AbortWithStatusJSON(400, gin.H{"code": "workspace_required", "error": "Select a workspace"})
			return
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 64<<10)
	})
	r.GET("/capabilities", api.capabilities)
	r.Use(func(c *gin.Context) {
		if !receiptReady(c) {
			c.Abort()
		}
	})
	r.POST("/preview", api.preview)
	r.POST("/quote", api.quote)
	r.POST("/cancel", api.cancel)
	r.POST("/confirm", api.confirm)
	r.GET("/:id", api.summary)
}

func receiptScope(c *gin.Context) receipts.Scope {
	return receipts.Scope{WorkspaceID: c.MustGet("workspaceID").(uint), UserID: c.MustGet("userID").(uint)}
}

func receiptEnabled(c *gin.Context) bool {
	w := c.MustGet("workspace").(models.Workspace)
	if !strings.EqualFold(strings.TrimSpace(os.Getenv("RECEIPT_IMPORT_ENABLED")), "true") || w.Currency != "RSD" || !receipts.CanWrite(c.GetString("workspaceRole")) {
		return false
	}
	uid := c.MustGet("userID").(uint)
	if uid == 0 || w.ID == 0 || w.PersonalUserID == nil || *w.PersonalUserID != uid {
		return false
	}
	return receiptAllowedID("RECEIPT_IMPORT_USER_IDS", uid) && receiptAllowedID("RECEIPT_IMPORT_WORKSPACE_IDS", w.ID)
}

func receiptAllowedID(key string, id uint) bool {
	found := false
	for _, raw := range strings.Split(os.Getenv(key), ",") {
		value, err := strconv.ParseUint(strings.TrimSpace(raw), 10, 64)
		if err != nil || value == 0 {
			return false
		}
		found = found || value == uint64(id)
	}
	return found
}

func receiptFail(c *gin.Context, status int, code, message string) {
	c.JSON(status, gin.H{"code": code, "error": message})
}

func receiptError(c *gin.Context, e error) {
	switch {
	case errors.Is(e, receipts.ErrPending):
		c.Header("Retry-After", "30")
		c.JSON(202, gin.H{"code": "pending", "retry_after_seconds": 30})
	case errors.Is(e, receipts.ErrInvalid):
		receiptFail(c, 422, "invalid_receipt", "Unsupported or invalid fiscal receipt")
	case errors.Is(e, receipts.ErrUnavailable):
		receiptFail(c, 503, "unavailable", "Receipt verification unavailable")
	case errors.Is(e, receipts.ErrSelection):
		receiptFail(c, 422, "invalid_selection", "Check ingredients, quantities and units")
	case errors.Is(e, receipts.ErrStale):
		receiptFail(c, 409, "stale_quote", "Refresh the receipt and review changes")
	case errors.Is(e, receipts.ErrConflict):
		receiptFail(c, 409, "conflict", "Request already used")
	case errors.Is(e, receipts.ErrDenied):
		receiptFail(c, 403, "read_only", "Receipt import not allowed")
	case errors.Is(e, gorm.ErrRecordNotFound):
		receiptFail(c, 404, "not_found", "Import not found")
	default:
		receiptFail(c, 500, "import_failed", "Receipt import failed")
	}
}

func receiptRead(c *gin.Context, dst any) bool {
	dec := json.NewDecoder(c.Request.Body)
	dec.DisallowUnknownFields()
	if dec.Decode(dst) != nil || dec.Decode(new(any)) != io.EOF {
		receiptFail(c, 400, "invalid_request", "Invalid receipt request")
		return false
	}
	return true
}

func receiptReady(c *gin.Context) bool {
	if !receiptEnabled(c) {
		receiptFail(c, 503, "disabled", "Receipt import unavailable")
		return false
	}
	return true
}

func receiptExpired(c *gin.Context) { receiptFail(c, 410, "expired", "Scan the receipt again") }

// @Summary Check receipt support for the selected workspace
// @Tags Receipt imports
// @Security BearerAuth
// @Param X-Workspace-ID header int true "Workspace"
// @Success 200 {object} map[string]interface{}
// @Router /api/receipt-imports/capabilities [get]
func (api *receiptAPI) capabilities(c *gin.Context) {
	c.JSON(200, gin.H{"enabled": receiptEnabled(c), "version": 1, "currency": "RSD"})
}

type ReceiptPreviewInput struct {
	URL string `json:"verification_url"`
}

type ReceiptPreviewOutput struct {
	ID         string                  `json:"preview_id"`
	Expires    time.Time               `json:"expires_at"`
	Merchant   string                  `json:"merchant"`
	FiscalTime time.Time               `json:"fiscal_time"`
	Currency   string                  `json:"currency"`
	Total      int64                   `json:"total_minor"`
	Groups     []receipts.PreviewGroup `json:"groups"`
}

func (api *receiptAPI) remove(id string, s receipts.Scope) {
	api.mu.Lock()
	defer api.mu.Unlock()
	if d, ok := api.drafts[id]; ok && d.scope == s {
		delete(api.drafts, id)
	}
}

func (api *receiptAPI) add(d receiptDraft) string {
	api.mu.Lock()
	defer api.mu.Unlock()
	if len(api.drafts) >= 128 {
		return ""
	}
	count := 0
	for _, v := range api.drafts {
		if d.scope == v.scope {
			count++
		}
	}
	if count >= 8 {
		return ""
	}
	id := rand.Text()
	api.drafts[id] = d
	scope := d.scope
	time.AfterFunc(time.Until(d.expiry), func() { api.remove(id, scope) })
	return id
}

// @Summary Verify an ordinary Serbian sale without writing prices
// @Tags Receipt imports
// @Security BearerAuth
// @Param X-Workspace-ID header int true "Workspace"
// @Param request body ReceiptPreviewInput true "Fiscal URL"
// @Success 200 {object} ReceiptPreviewOutput
// @Success 202 {object} map[string]interface{}
// @Router /api/receipt-imports/preview [post]
func (api *receiptAPI) preview(c *gin.Context) {
	var in ReceiptPreviewInput
	if !receiptRead(c, &in) {
		return
	}
	inv, e := api.verify(c.Request.Context(), in.URL)
	if e != nil {
		receiptError(c, e)
		return
	}
	s := receiptScope(c)
	db := database.DB.WithContext(c.Request.Context())
	id, e := s.Existing(db, inv)
	if e != nil {
		receiptError(c, e)
		return
	}
	if id != 0 {
		c.JSON(200, gin.H{"import_id": id})
		return
	}
	groups, rev, e := s.Preview(db, inv)
	if e != nil {
		receiptError(c, e)
		return
	}
	expires := time.Now().UTC().Add(15 * time.Minute)
	token := api.add(receiptDraft{scope: s, invoice: inv, revisions: rev, expiry: expires})
	if token == "" {
		receiptFail(c, 429, "draft_limit", "Too many open receipts")
		return
	}
	c.JSON(200, ReceiptPreviewOutput{token, expires, inv.Merchant, inv.FiscalTime, "RSD", inv.TotalMinor, groups})
}

type ReceiptCancelInput struct {
	ID string `json:"preview_id"`
}

// @Summary Discard a receipt draft
// @Tags Receipt imports
// @Security BearerAuth
// @Param X-Workspace-ID header int true "Workspace"
// @Param request body ReceiptCancelInput true "Draft"
// @Success 204
// @Router /api/receipt-imports/cancel [post]
func (api *receiptAPI) cancel(c *gin.Context) {
	var in ReceiptCancelInput
	if !receiptRead(c, &in) {
		return
	}
	api.remove(in.ID, receiptScope(c))
	c.Status(204)
}

type ReceiptQuoteInput struct {
	ID         string               `json:"preview_id"`
	Selections []receipts.Selection `json:"selections"`
}

type ReceiptQuoteOutput struct {
	ID      string    `json:"quote_id"`
	Expires time.Time `json:"expires_at"`
	receipts.Quote
}

// @Summary Calculate the selected production share
// @Tags Receipt imports
// @Security BearerAuth
// @Param X-Workspace-ID header int true "Workspace"
// @Param request body ReceiptQuoteInput true "Selected groups"
// @Success 200 {object} ReceiptQuoteOutput
// @Router /api/receipt-imports/quote [post]
func (api *receiptAPI) quote(c *gin.Context) {
	var in ReceiptQuoteInput
	if !receiptRead(c, &in) {
		return
	}
	s := receiptScope(c)
	api.mu.Lock()
	d, ok := api.drafts[in.ID]
	api.mu.Unlock()
	if !ok || s != d.scope || !time.Now().Before(d.expiry) {
		receiptExpired(c)
		return
	}
	q, e := s.Quote(database.DB.WithContext(c.Request.Context()), d.invoice, d.revisions, in.Selections)
	if e != nil {
		receiptError(c, e)
		return
	}
	api.mu.Lock()
	current, ok := api.drafts[in.ID]
	if !ok || !time.Now().Before(d.expiry) {
		api.mu.Unlock()
		receiptExpired(c)
		return
	}
	if current.quoteID != d.quoteID {
		api.mu.Unlock()
		receiptError(c, receipts.ErrStale)
		return
	}
	d.quoteID = rand.Text()
	d.quote = q
	api.drafts[in.ID] = d
	api.mu.Unlock()
	c.JSON(200, ReceiptQuoteOutput{d.quoteID, d.expiry, q})
}

type ReceiptConfirmInput struct {
	ID string `json:"quote_id"`
}

// @Summary Commit a reviewed purchase exactly once
// @Tags Receipt imports
// @Security BearerAuth
// @Param X-Workspace-ID header int true "Workspace"
// @Param Idempotency-Key header string true "Unique confirmation key"
// @Param request body ReceiptConfirmInput true "Quote"
// @Success 201 {object} receipts.Summary
// @Success 200 {object} receipts.Summary
// @Router /api/receipt-imports/confirm [post]
func (api *receiptAPI) confirm(c *gin.Context) {
	var in ReceiptConfirmInput
	if !receiptRead(c, &in) {
		return
	}
	key := strings.TrimSpace(c.GetHeader("Idempotency-Key"))
	if len(key) < 8 || len(key) > 128 || in.ID == "" {
		receiptFail(c, 400, "invalid_request", "Quote and idempotency key required")
		return
	}
	s := receiptScope(c)
	db := database.DB.WithContext(c.Request.Context())
	prior, e := s.Replay(db, key, in.ID)
	if e != nil {
		receiptError(c, e)
		return
	}
	if prior.ImportID != 0 {
		c.JSON(200, prior)
		return
	}

	api.mu.Lock()
	var d receiptDraft
	var id string
	for token, v := range api.drafts {
		if v.scope == s && v.quoteID == in.ID {
			id = token
			d = v
			break
		}
	}
	api.mu.Unlock()
	if id == "" || !time.Now().Before(d.expiry) {
		// A concurrent request may have committed and removed the draft.
		prior, e = s.Replay(db, key, in.ID)
		if e != nil {
			receiptError(c, e)
			return
		}
		if prior.ImportID != 0 {
			c.JSON(200, prior)
			return
		}
		receiptExpired(c)
		return
	}
	out, created, e := s.Confirm(db, d.invoice, d.revisions, d.quote, key, in.ID)
	if errors.Is(e, receipts.ErrConflict) && out.ImportID != 0 {
		api.remove(id, s)
		c.JSON(409, gin.H{"code": "duplicate", "error": "Receipt already imported", "import_id": out.ImportID})
		return
	}
	if e != nil {
		receiptError(c, e)
		return
	}
	api.remove(id, s)
	status := 200
	if created {
		status = 201
	}
	c.JSON(status, out)
}

// @Summary Read the selected share of an imported receipt
// @Tags Receipt imports
// @Security BearerAuth
// @Param X-Workspace-ID header int true "Workspace"
// @Param id path int true "Import ID"
// @Success 200 {object} receipts.Summary
// @Router /api/receipt-imports/{id} [get]
func (api *receiptAPI) summary(c *gin.Context) {
	id, e := strconv.ParseUint(c.Param("id"), 10, 63)
	if e != nil || id == 0 {
		receiptError(c, gorm.ErrRecordNotFound)
		return
	}
	out, e := receiptScope(c).Summary(database.DB.WithContext(c.Request.Context()), uint(id))
	if e != nil {
		receiptError(c, e)
		return
	}
	c.JSON(200, out)
}
