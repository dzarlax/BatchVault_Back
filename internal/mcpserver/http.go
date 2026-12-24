package mcpserver

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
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
)

const (
	maxBodyBytes      = 1 << 20
	requestsPerMinute = 60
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
		Handler:           newHandler(cfg, time.Now),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
}

func newHandler(cfg Config, now func() time.Time) http.Handler {
	server := newServer()
	transport := mcp.NewStreamableHTTPHandler(
		func(*http.Request) *mcp.Server { return server },
		&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true, MaxRequestBodyBytes: maxBodyBytes},
	)
	mux := http.NewServeMux()
	mux.Handle("/mcp", authenticate(cfg, &limiter{now: now}, rejectBatches(transport)))
	return mux
}

// authenticate rejects the request before its body is read.
func authenticate(cfg Config, limit *limiter, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !validToken(r.Header.Values("Authorization"), cfg.TokenHash) {
			w.Header().Set("WWW-Authenticate", `Bearer realm="batchvault-mcp"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		// Browsers always send Origin on cross-site calls, and none is a client here.
		if len(r.Header.Values("Origin")) > 0 {
			http.Error(w, "browser requests are not allowed", http.StatusForbidden)
			return
		}
		if !limit.allow() {
			http.Error(w, "too many requests", http.StatusTooManyRequests)
			return
		}
		// Checked on every request so that removing the membership revokes access.
		member, found, err := database.FindWorkspaceMember(database.DB, cfg.UserID, cfg.WorkspaceID)
		if err != nil {
			log.Printf("mcp: resolve workspace membership: %v", err)
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		if !found {
			http.Error(w, "workspace access denied", http.StatusForbidden)
			return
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

func validToken(headers []string, want [sha256.Size]byte) bool {
	if len(headers) != 1 {
		return false
	}
	scheme, token, ok := strings.Cut(headers[0], " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") || token == "" {
		return false
	}
	got := sha256.Sum256([]byte(token))
	return subtle.ConstantTimeCompare(got[:], want[:]) == 1
}

// limiter allows requestsPerMinute requests in any sliding one-minute window.
type limiter struct {
	now  func() time.Time
	mu   sync.Mutex
	seen []time.Time
}

func (l *limiter) allow() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	for len(l.seen) > 0 && now.Sub(l.seen[0]) >= time.Minute {
		l.seen = l.seen[1:]
	}
	if len(l.seen) >= requestsPerMinute {
		return false
	}
	l.seen = append(l.seen, now)
	return true
}
