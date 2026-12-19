package http

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"goodfood/promo-service/internal/application"
	"goodfood/promo-service/internal/domain"
)

// brokenRepo makes every lookup fail with a non-domain error.
type brokenRepo struct{ *memRepo }

func (brokenRepo) GetByCode(context.Context, string) (*domain.PromoCode, error) {
	return nil, errors.New("db down")
}
func (brokenRepo) Release(context.Context, string, time.Time) error { return errors.New("db down") }

func routerFor(repo domain.PromoRepository) http.Handler {
	return NewRouter(NewPromoHandler(application.NewUseCases(repo)), testJWT, serviceKey, zerolog.Nop(),
		func(context.Context) error { return nil })
}

func TestReadyz(t *testing.T) {
	h := NewRouter(NewPromoHandler(application.NewUseCases(newMemRepo())), testJWT, serviceKey, zerolog.Nop(),
		func(context.Context) error { return errors.New("down") })
	rec, body := call(t, h, "GET", "/readyz", nil, nil)
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
	assert.Equal(t, "db unavailable", body["status"])

	rec, body = call(t, newRouter(newMemRepo()), "GET", "/readyz", nil, nil)
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "ready", body["status"])
}

func TestAuthRejections(t *testing.T) {
	h := newRouter(newMemRepo())
	tests := map[string]map[string]string{
		"missing token": nil,
		"garbage token": {"Authorization": "Bearer nope"},
		"no subject":    {"Authorization": "Bearer " + signTestToken(t, map[string]any{"sub": ""})},
	}
	for name, headers := range tests {
		t.Run(name, func(t *testing.T) {
			rec, body := call(t, h, "GET", "/api/promos", headers, nil)
			assert.Equal(t, http.StatusUnauthorized, rec.Code)
			assert.NotEmpty(t, body["error"])
		})
	}
}

func TestAuthAcceptsCookie(t *testing.T) {
	h := newRouter(newMemRepo())
	req := httptest.NewRequest("GET", "/api/promos", nil)
	req.AddCookie(&http.Cookie{Name: "auth_token", Value: signTestToken(t, map[string]any{"sub": "adm", "role_slugs": []string{"admin"}})})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code)
}

func TestOptionalAuthIgnoresBadTokenAndReadsCookie(t *testing.T) {
	repo := newMemRepo()
	h := newRouter(repo)
	rec, _ := call(t, h, "GET", "/api/promos/welcome", map[string]string{"Authorization": "Bearer nope"}, nil)
	assert.Equal(t, http.StatusOK, rec.Code)

	req := httptest.NewRequest("GET", "/api/promos/welcome", nil)
	req.AddCookie(&http.Cookie{Name: "auth_token", Value: signTestToken(t, nil)})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "private, no-store", rec.Header().Get("Cache-Control"))
}

func TestRequestIDIsKeptOrGenerated(t *testing.T) {
	h := newRouter(newMemRepo())
	rec, _ := call(t, h, "GET", "/healthz", map[string]string{"X-Request-ID": "abc"}, nil)
	assert.Equal(t, "abc", rec.Header().Get("X-Request-ID"))
	rec, _ = call(t, h, "GET", "/healthz", nil, nil)
	assert.NotEmpty(t, rec.Header().Get("X-Request-ID"))
}

func TestUpdateErrors(t *testing.T) {
	h := newRouter(newMemRepo())
	rec, _ := call(t, h, "PUT", "/api/promos/x", asAdmin(t), "{not json")
	assert.Equal(t, http.StatusBadRequest, rec.Code)

	rec, _ = call(t, h, "PUT", "/api/promos/missing", asAdmin(t), map[string]any{"percentOff": 10})
	assert.Equal(t, http.StatusNotFound, rec.Code)

	rec, _ = call(t, h, "PUT", "/api/promos/x", asCustomer(t, "c1"), map[string]any{"percentOff": 10})
	assert.Equal(t, http.StatusForbidden, rec.Code)
}

func TestCreateRejectsBadBody(t *testing.T) {
	h := newRouter(newMemRepo())
	rec, _ := call(t, h, "POST", "/api/promos", asAdmin(t), "{not json")
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestPreviewRejectsBadAmount(t *testing.T) {
	h := newRouter(newMemRepo())
	rec, _ := call(t, h, "GET", "/api/promos/preview?code=X&amountCents=abc", asCustomer(t, "c1"), nil)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestRedeemRejectsBadJSON(t *testing.T) {
	h := newRouter(newMemRepo())
	rec, _ := call(t, h, "POST", "/internal/promos/redeem", internalKey, "{not json")
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestUnexpectedErrorsBecomeInternalServerError(t *testing.T) {
	h := routerFor(brokenRepo{newMemRepo()})

	rec, body := call(t, h, "GET", "/api/promos/welcome", nil, nil)
	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	assert.Equal(t, "internal server error", body["error"])

	rec, _ = call(t, h, "DELETE", "/internal/promos/redemptions/o1", internalKey, nil)
	assert.Equal(t, http.StatusInternalServerError, rec.Code)
}

func TestWriteDomainErrorMapping(t *testing.T) {
	cases := map[error]int{
		domain.NewValidationError("v"):                http.StatusBadRequest,
		domain.NewNotFoundError("n"):                  http.StatusNotFound,
		domain.NewForbiddenError("f"):                 http.StatusForbidden,
		domain.NewConflictError("c"):                  http.StatusConflict,
		&domain.Error{Code: "WHATEVER", Message: "u"}: http.StatusInternalServerError,
		errors.New("plain"):                           http.StatusInternalServerError,
	}
	for err, want := range cases {
		rec := httptest.NewRecorder()
		writeDomainError(rec, httptest.NewRequest("GET", "/", nil), err)
		require.Equal(t, want, rec.Code, err.Error())
	}
}
