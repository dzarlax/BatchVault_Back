package mcpserver

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"mobile-backend-go/controllers"
	"mobile-backend-go/database"
	"mobile-backend-go/models"
)

const (
	maxBodyBytes      = 1 << 20
	requestsPerMinute = 60
	// Last use is shown to people, so it does not need a write on every request.
	lastUsePrecision = time.Minute
)

// session is the identity resolved for one HTTP request.
type session struct {
	actor    controllers.Actor
	currency string
}

type sessionKey struct{}

func sessionFrom(ctx context.Context) (session, bool) {
	s, ok := ctx.Value(sessionKey{}).(session)
	return s, ok
}

// NewHTTPServer builds the MCP listener, which is separate from the public API.
func NewHTTPServer(cfg Config) *http.Server {
	return &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           newHandler(time.Now),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
}

func newHandler(now func() time.Time) http.Handler {
	server := newServer()
	transport := mcp.NewStreamableHTTPHandler(
		func(*http.Request) *mcp.Server { return server },
		&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true, MaxRequestBodyBytes: maxBodyBytes},
	)
	mux := http.NewServeMux()
	mux.Handle("/mcp", authenticate(&limiters{now: now, byUser: map[uint]*limiter{}}, rejectBatches(transport)))
	return mux
}

// authenticate rejects the request before its body is read.
func authenticate(limits *limiters, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token, found, err := findToken(r.Header.Values("Authorization"), limits.now())
		if err != nil {
			log.Printf("mcp: find token: %v", err)
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		if !found {
			w.Header().Set("WWW-Authenticate", `Bearer realm="batchvault-mcp"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		// Browsers always send Origin on cross-site calls, and none is a client here.
		if len(r.Header.Values("Origin")) > 0 {
			http.Error(w, "browser requests are not allowed", http.StatusForbidden)
			return
		}
		if !limits.allow(token.UserID) {
			http.Error(w, "too many requests", http.StatusTooManyRequests)
			return
		}
		// Checked on every request so that removing the membership revokes access.
		member, found, err := database.FindWorkspaceMember(database.DB, token.UserID, token.WorkspaceID)
		if err != nil {
			log.Printf("mcp: resolve workspace membership: %v", err)
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		if !found {
			http.Error(w, "workspace access denied", http.StatusForbidden)
			return
		}
		if err := markUsed(token, limits.now()); err != nil {
			log.Printf("mcp: record token use: %v", err)
		}
		s := session{
			actor:    controllers.Actor{UserID: member.UserID, WorkspaceID: member.WorkspaceID, Role: member.Role},
			currency: member.Workspace.Currency,
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), sessionKey{}, s)))
	})
}

// rejectBatches refuses JSON-RPC batches, which the SDK still accepts from old
// clients and which would run many calls as a single rate-limited request.
func rejectBatches(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
		if err != nil {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
				return
			}
			http.Error(w, "unreadable request body", http.StatusBadRequest)
			return
		}
		if bytes.HasPrefix(bytes.TrimLeft(body, " \t\r\n"), []byte("[")) {
			http.Error(w, "batch requests are not supported", http.StatusBadRequest)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		next.ServeHTTP(w, r)
	})
}

func findToken(headers []string, now time.Time) (models.MCPToken, bool, error) {
	var token models.MCPToken
	if len(headers) != 1 {
		return token, false, nil
	}
	scheme, secret, _ := strings.Cut(headers[0], " ")
	hash, ok := models.HashMCPToken(secret)
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return token, false, nil
	}
	result := database.DB.Where("token_hash = ?", hash).Limit(1).Find(&token)
	if result.Error != nil || result.RowsAffected == 0 {
		return token, false, result.Error
	}
	return token, token.ExpiresAt == nil || now.Before(*token.ExpiresAt), nil
}

func markUsed(token models.MCPToken, now time.Time) error {
	if token.LastUsedAt != nil && now.Sub(*token.LastUsedAt) < lastUsePrecision {
		return nil
	}
	return database.DB.Model(&models.MCPToken{}).Where("id = ?", token.ID).Update("last_used_at", now.UTC()).Error
}

// limiters keeps a separate request limit for each user, so a new token does not reset it.
type limiters struct {
	now    func() time.Time
	mu     sync.Mutex
	byUser map[uint]*limiter
}

func (l *limiters) allow(userID uint) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.byUser[userID] == nil {
		l.byUser[userID] = &limiter{}
	}
	return l.byUser[userID].allow(l.now())
}

// limiter allows requestsPerMinute requests in any sliding one-minute window.
type limiter struct{ seen []time.Time }

func (l *limiter) allow(now time.Time) bool {
	for len(l.seen) > 0 && now.Sub(l.seen[0]) >= time.Minute {
		l.seen = l.seen[1:]
	}
	if len(l.seen) >= requestsPerMinute {
		return false
	}
	l.seen = append(l.seen, now)
	return true
}
