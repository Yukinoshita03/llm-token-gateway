package middleware

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Yukinoshita03/llm-token-gateway/internal/model"
	"github.com/Yukinoshita03/llm-token-gateway/internal/store"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

var _ KeyLookup = (*store.ApiKeyRepository)(nil)

func TestParseBearer(t *testing.T) {
	tests := []struct {
		name   string
		header string
		want   string
		ok     bool
	}{
		{"valid", "Bearer sk-AbC123", "sk-AbC123", true},
		{"lowercase_scheme", "bearer sk-AbC123", "sk-AbC123", true},
		{"multiple_spaces", "Bearer   sk-AbC123", "sk-AbC123", true},
		{"missing", "", "", false},
		{"wrong_scheme", "Basic sk-AbC123", "", false},
		{"no_key", "Bearer", "", false},
		{"empty_key", "Bearer   ", "", false},
		{"missing_prefix", "Bearer AbC123", "", false},
		{"prefix_only", "Bearer sk-", "", false},
		{"extra_field", "Bearer sk-AbC123 extra", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := parseBearer(tt.header)
			if got != tt.want || ok != tt.ok {
				t.Errorf("parseBearer() = (%q, %t), want (%q, %t)", got, ok, tt.want, tt.ok)
			}
		})
	}
}

type lookupFunc func(context.Context, string) (*model.ApiKeys, error)

func (f lookupFunc) GetKeyByHash(ctx context.Context, hash string) (*model.ApiKeys, error) {
	return f(ctx, hash)
}

func TestAPIKeyAuth(t *testing.T) {
	const valid = "Bearer sk-AbC123"
	tests := []struct {
		name, header            string
		key                     *model.ApiKeys
		err                     error
		wantStatus, wantLookups int
	}{
		{"missing", "", nil, nil, http.StatusUnauthorized, 0},
		{"malformed", "Basic sk-AbC123", nil, nil, http.StatusUnauthorized, 0},
		{"not_found", valid, nil, fmt.Errorf("lookup: %w", gorm.ErrRecordNotFound), http.StatusUnauthorized, 1},
		{"database_error", valid, nil, errors.New("database unavailable"), http.StatusInternalServerError, 1},
		{"nil_record", valid, nil, nil, http.StatusInternalServerError, 1},
		{"disabled", valid, &model.ApiKeys{Status: 0}, nil, http.StatusForbidden, 1},
		{"unknown_status", valid, &model.ApiKeys{Status: 2}, nil, http.StatusForbidden, 1},
		{"enabled", valid, &model.ApiKeys{Id: 42, Status: 1}, nil, http.StatusNoContent, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", nil)
			if tt.header != "" {
				req.Header.Set("Authorization", tt.header)
			}
			lookups := 0
			repo := lookupFunc(func(ctx context.Context, hash string) (*model.ApiKeys, error) {
				lookups++
				if ctx != req.Context() || hash != store.HashRawKey("sk-AbC123") {
					t.Error("unexpected request context or API key hash")
				}
				return tt.key, tt.err
			})
			called := false
			router := gin.New()
			router.POST(req.URL.Path, APIKeyAuth(repo), func(c *gin.Context) {
				called = true
				if key, ok := GetAPIKey(c); !ok || key != tt.key {
					t.Error("authenticated key missing or incorrect")
				}
				c.Status(http.StatusNoContent)
			})
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)
			if w.Code != tt.wantStatus || lookups != tt.wantLookups || called != (tt.wantStatus == http.StatusNoContent) {
				t.Fatalf("status=%d, lookups=%d, downstream=%t", w.Code, lookups, called)
			}
			if w.Code == http.StatusUnauthorized && w.Header().Get("WWW-Authenticate") != "Bearer" {
				t.Error("missing Bearer challenge")
			}
		})
	}
}
