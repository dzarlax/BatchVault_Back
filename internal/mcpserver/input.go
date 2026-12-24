package mcpserver

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"mobile-backend-go/controllers"
)

const (
	defaultLimit    = 20
	maxLimit        = 100
	maxRequestIDLen = 128
	dateLayout      = "2006-01-02"
)

func pageLimit(limit int) (int, error) {
	switch {
	case limit < 0:
		return 0, invalidArgument("limit must not be negative")
	case limit == 0:
		return defaultLimit, nil
	}
	return min(limit, maxLimit), nil
}

// parseDate reads a UTC calendar day. An empty value yields the zero time.
func parseDate(field, value string) (time.Time, error) {
	if value == "" {
		return time.Time{}, nil
	}
	date, err := time.Parse(dateLayout, value)
	if err != nil {
		return time.Time{}, invalidArgument("%s must be a date in YYYY-MM-DD format", field)
	}
	return date, nil
}

// requestKey binds a request_id to the normalized input, which must not contain the ID itself.
func requestKey(tool, requestID string, input any) (*controllers.RequestKey, error) {
	requestID = strings.TrimSpace(requestID)
	if n := utf8.RuneCountInString(requestID); n == 0 || n > maxRequestIDLen {
		return nil, invalidArgument("request_id must have 1 to %d characters", maxRequestIDLen)
	}
	payload, err := json.Marshal(input)
	if err != nil {
		return nil, err
	}
	hash := sha256.Sum256(payload)
	return &controllers.RequestKey{Tool: tool, RequestID: requestID, PayloadHash: hex.EncodeToString(hash[:])}, nil
}

func money(value float64) float64 { return math.Round(value*100) / 100 }
