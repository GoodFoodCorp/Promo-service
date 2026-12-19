package http

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/rs/zerolog"

	"goodfood/promo-service/internal/application"
	"goodfood/promo-service/internal/domain"
)

// memRepo is an in-memory domain.PromoRepository: real use cases and rules, no database.
type memRepo struct {
	mu          sync.Mutex
	codes       map[string]*domain.PromoCode // by id
	redemptions map[string]*domain.Redemption
}

func newMemRepo() *memRepo {
	return &memRepo{codes: map[string]*domain.PromoCode{}, redemptions: map[string]*domain.Redemption{}}
}

func (m *memRepo) byCode(code string) *domain.PromoCode {
	for _, p := range m.codes {
		if p.Code == code {
			return p
		}
	}
	return nil
}

func (m *memRepo) Create(_ context.Context, p *domain.PromoCode) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := *p
	m.codes[p.ID] = &cp
	return nil
}
func (m *memRepo) GetByCode(_ context.Context, code string) (*domain.PromoCode, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if p := m.byCode(code); p != nil {
		cp := *p
		return &cp, nil
	}
	return nil, domain.NewNotFoundError("promo code not found")
}
func (m *memRepo) GetByID(_ context.Context, id string) (*domain.PromoCode, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if p, ok := m.codes[id]; ok {
		cp := *p
		return &cp, nil
	}
	return nil, domain.NewNotFoundError("promo code not found")
}
func (m *memRepo) List(context.Context) ([]domain.PromoCode, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []domain.PromoCode{}
	for _, p := range m.codes {
		out = append(out, *p)
	}
	return out, nil
}
func (m *memRepo) Update(_ context.Context, p *domain.PromoCode) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := *p
	m.codes[p.ID] = &cp
	return nil
}
func (m *memRepo) Delete(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.codes, id)
	return nil
}
func (m *memRepo) HasRedeemed(_ context.Context, promoID, customerID string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range m.redemptions {
		if r.PromoCodeID == promoID && r.CustomerID == customerID {
			return true, nil
		}
	}
	return false, nil
}
func (m *memRepo) Redeem(_ context.Context, code, orderID, customerID string, amount int64, now time.Time) (*domain.Redemption, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.byCode(code)
	if p == nil {
		return nil, domain.NewNotFoundError("promo code not found")
	}
	key := p.ID + "|" + orderID
	if r, ok := m.redemptions[key]; ok {
		return r, nil
	}
	if err := p.CheckEligible(now, amount); err != nil {
		return nil, err
	}
	if p.OncePerCustomer {
		for _, r := range m.redemptions {
			if r.PromoCodeID == p.ID && r.CustomerID == customerID {
				return nil, domain.ErrAlreadyUsedByCustomer()
			}
		}
	}
	r := &domain.Redemption{ID: uuid.NewString(), PromoCodeID: p.ID, OrderID: orderID, CustomerID: customerID, DiscountCents: p.DiscountFor(amount), RedeemedAt: now}
	m.redemptions[key] = r
	p.RedemptionsUsed++
	return r, nil
}
func (m *memRepo) Release(_ context.Context, orderID string, _ time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for k, r := range m.redemptions {
		if r.OrderID == orderID {
			delete(m.redemptions, k)
			for _, p := range m.codes {
				if p.ID == r.PromoCodeID {
					p.RedemptionsUsed--
				}
			}
		}
	}
	return nil
}

const serviceKey = "svc-key"

func newRouter(repo *memRepo) http.Handler {
	return NewRouter(NewPromoHandler(application.NewUseCases(repo)), testJWT, serviceKey, zerolog.Nop(),
		func(context.Context) error { return nil })
}

func call(t *testing.T, h http.Handler, method, path string, headers map[string]string, body any) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	var buf bytes.Buffer
	switch b := body.(type) {
	case nil:
	case string:
		buf.WriteString(b)
	default:
		_ = json.NewEncoder(&buf).Encode(b)
	}
	req := httptest.NewRequest(method, path, &buf)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec, out
}

func asAdmin(t *testing.T) map[string]string {
	return map[string]string{"Authorization": "Bearer " + signTestToken(t, map[string]any{"sub": "adm", "role_slugs": []string{"ADMIN"}})}
}
func asCustomer(t *testing.T, id string) map[string]string {
	return map[string]string{"Authorization": "Bearer " + signTestToken(t, map[string]any{"sub": id, "role_slugs": []string{"USER"}})}
}

var internalKey = map[string]string{"X-Service-Key": serviceKey}

func TestHealth(t *testing.T) {
	h := newRouter(newMemRepo())
	if rec, _ := call(t, h, "GET", "/healthz", nil, nil); rec.Code != 200 {
		t.Errorf("healthz = %d", rec.Code)
	}
	if rec, _ := call(t, h, "GET", "/readyz", nil, nil); rec.Code != 200 {
		t.Errorf("readyz = %d", rec.Code)
	}
	down := NewRouter(NewPromoHandler(nil), testJWT, serviceKey, zerolog.Nop(), func(context.Context) error { return context.DeadlineExceeded })
	if rec, _ := call(t, down, "GET", "/readyz", nil, nil); rec.Code != 503 {
		t.Errorf("readyz with the database down = %d", rec.Code)
	}
}

func TestManagementIsForHeadOfficeOnly(t *testing.T) {
	h := newRouter(newMemRepo())
	body := map[string]any{"code": "ETE10", "percent_off": 10, "is_active": true}

	for _, route := range [][2]string{{"POST", "/api/promos"}, {"GET", "/api/promos"}, {"PUT", "/api/promos/x"}, {"DELETE", "/api/promos/x"}} {
		if rec, _ := call(t, h, route[0], route[1], nil, body); rec.Code != 401 {
			t.Errorf("%v without token = %d, want 401", route, rec.Code)
		}
		if rec, _ := call(t, h, route[0], route[1], asCustomer(t, "c1"), body); rec.Code != 403 {
			t.Errorf("%v as a customer = %d, want 403", route, rec.Code)
		}
	}
}

func TestHeadOfficeManagesCodes(t *testing.T) {
	repo := newMemRepo()
	h := newRouter(repo)
	adm := asAdmin(t)

	rec, created := call(t, h, "POST", "/api/promos", adm, map[string]any{"code": " ete10 ", "percent_off": 10, "is_active": true, "max_redemptions": 5})
	if rec.Code != 201 || created["code"] != "ETE10" || created["percent_off"].(float64) != 10 {
		t.Fatalf("create = %d %v", rec.Code, created)
	}
	id := created["id"].(string)

	if rec, _ := call(t, h, "POST", "/api/promos", adm, map[string]any{"code": "ETE10", "percent_off": 20}); rec.Code != 409 {
		t.Errorf("duplicate code = %d, want 409", rec.Code)
	}
	if rec, _ := call(t, h, "POST", "/api/promos", adm, map[string]any{"code": "BAD", "percent_off": 150}); rec.Code != 400 {
		t.Errorf("invalid percentage = %d, want 400", rec.Code)
	}
	if rec, _ := call(t, h, "POST", "/api/promos", adm, "{not json"); rec.Code != 400 {
		t.Errorf("bad JSON = %d, want 400", rec.Code)
	}

	rec, list := call(t, h, "GET", "/api/promos", adm, nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"ETE10"`) || list != nil {
		t.Errorf("list = %d %s", rec.Code, rec.Body)
	}

	rec, updated := call(t, h, "PUT", "/api/promos/"+id, adm, map[string]any{"percent_off": 25, "is_active": false})
	if rec.Code != 200 || updated["percent_off"].(float64) != 25 || updated["is_active"] != false || updated["code"] != "ETE10" {
		t.Errorf("update = %d %v", rec.Code, updated)
	}
	if rec, _ := call(t, h, "PUT", "/api/promos/unknown", adm, map[string]any{"percent_off": 25}); rec.Code != 404 {
		t.Errorf("update of an unknown code = %d, want 404", rec.Code)
	}

	if rec, _ := call(t, h, "DELETE", "/api/promos/"+id, adm, nil); rec.Code != 204 {
		t.Errorf("delete = %d, want 204", rec.Code)
	}
}

func TestACodeWithHistoryCannotBeDeleted(t *testing.T) {
	repo := newMemRepo()
	h := newRouter(repo)
	adm := asAdmin(t)
	_, created := call(t, h, "POST", "/api/promos", adm, map[string]any{"code": "ETE10", "percent_off": 10, "is_active": true})
	call(t, h, "POST", "/internal/promos/redeem", internalKey, map[string]any{"code": "ete10", "order_id": "o1", "customer_id": "c1", "order_amount_cents": 2000})

	if rec, _ := call(t, h, "DELETE", "/api/promos/"+created["id"].(string), adm, nil); rec.Code != 409 {
		t.Errorf("delete of a used code = %d, want 409", rec.Code)
	}
}

func TestPreview(t *testing.T) {
	h := newRouter(newMemRepo())
	adm := asAdmin(t)
	call(t, h, "POST", "/api/promos", adm, map[string]any{"code": "ETE10", "percent_off": 10, "min_order_amount_cents": 1000, "is_active": true})
	cust := asCustomer(t, "c1")

	if rec, _ := call(t, h, "GET", "/api/promos/preview?code=ete10&amountCents=2598", nil, nil); rec.Code != 401 {
		t.Errorf("preview without a token = %d, want 401", rec.Code)
	}
	rec, out := call(t, h, "GET", "/api/promos/preview?code=ete10&amountCents=2598", cust, nil)
	if rec.Code != 200 || out["valid"] != true || out["code"] != "ETE10" || out["discount_cents"].(float64) != 259 {
		t.Errorf("preview = %d %v", rec.Code, out)
	}
	for path, want := range map[string]int{
		"/api/promos/preview?code=ete10&amountCents=abc": 400,
		"/api/promos/preview?code=ete10":                 400,
		"/api/promos/preview?code=ete10&amountCents=500": 409, // below the minimum
		"/api/promos/preview?code=nope&amountCents=2000": 404,
	} {
		if rec, _ := call(t, h, "GET", path, cust, nil); rec.Code != want {
			t.Errorf("GET %s = %d, want %d", path, rec.Code, want)
		}
	}
}

func TestPreviewDoesNotConsumeTheCode(t *testing.T) {
	repo := newMemRepo()
	h := newRouter(repo)
	call(t, h, "POST", "/api/promos", asAdmin(t), map[string]any{"code": "ONCE", "percent_off": 10, "max_redemptions": 1, "is_active": true})
	for i := 0; i < 3; i++ {
		if rec, _ := call(t, h, "GET", "/api/promos/preview?code=once&amountCents=1000", asCustomer(t, "c1"), nil); rec.Code != 200 {
			t.Fatalf("preview #%d = %d", i, rec.Code)
		}
	}
	if repo.byCode("ONCE").RedemptionsUsed != 0 {
		t.Error("a preview consumed a redemption")
	}
}

func TestInternalRoutesNeedTheServiceKey(t *testing.T) {
	h := newRouter(newMemRepo())
	body := map[string]any{"code": "X", "order_id": "o", "customer_id": "c", "order_amount_cents": 1}
	for _, headers := range []map[string]string{nil, {"X-Service-Key": "wrong"}, asAdmin(t)} {
		if rec, _ := call(t, h, "POST", "/internal/promos/redeem", headers, body); rec.Code != 401 {
			t.Errorf("redeem with %v = %d, want 401", headers, rec.Code)
		}
		if rec, _ := call(t, h, "DELETE", "/internal/promos/redemptions/o", headers, nil); rec.Code != 401 {
			t.Errorf("release with %v = %d, want 401", headers, rec.Code)
		}
	}
}

func TestRedeemIsIdempotentPerOrderAndReleasable(t *testing.T) {
	repo := newMemRepo()
	h := newRouter(repo)
	call(t, h, "POST", "/api/promos", asAdmin(t), map[string]any{"code": "ETE10", "percent_off": 10, "max_redemptions": 1, "is_active": true})
	redeem := func(order, customer string) (*httptest.ResponseRecorder, map[string]any) {
		return call(t, h, "POST", "/internal/promos/redeem", internalKey,
			map[string]any{"code": "ete10", "order_id": order, "customer_id": customer, "order_amount_cents": 2598})
	}

	rec, first := redeem("o1", "c1")
	if rec.Code != 200 || first["discount_cents"].(float64) != 259 {
		t.Fatalf("first redeem = %d %v", rec.Code, first)
	}
	if rec, _ := redeem("o1", "c1"); rec.Code != 200 {
		t.Errorf("a retry of the same order = %d, want 200", rec.Code)
	}
	if repo.byCode("ETE10").RedemptionsUsed != 1 {
		t.Errorf("the retry consumed the code again: %d", repo.byCode("ETE10").RedemptionsUsed)
	}
	if rec, _ := redeem("o2", "c2"); rec.Code != 409 {
		t.Errorf("another order after the cap = %d, want 409", rec.Code)
	}

	if rec, _ := call(t, h, "DELETE", "/internal/promos/redemptions/o1", internalKey, nil); rec.Code != 204 {
		t.Errorf("release = %d, want 204", rec.Code)
	}
	if rec, _ := redeem("o2", "c2"); rec.Code != 200 {
		t.Errorf("redeem after the release = %d, want 200", rec.Code)
	}
}

func TestRedeemValidatesItsInput(t *testing.T) {
	h := newRouter(newMemRepo())
	if rec, _ := call(t, h, "POST", "/internal/promos/redeem", internalKey, "{nope"); rec.Code != 400 {
		t.Errorf("bad JSON = %d, want 400", rec.Code)
	}
	if rec, _ := call(t, h, "POST", "/internal/promos/redeem", internalKey, map[string]any{"code": "X", "order_amount_cents": 100}); rec.Code != 400 {
		t.Errorf("missing order and customer = %d, want 400", rec.Code)
	}
	if rec, _ := call(t, h, "POST", "/internal/promos/redeem", internalKey, map[string]any{"code": "NOPE", "order_id": "o", "customer_id": "c", "order_amount_cents": 100}); rec.Code != 404 {
		t.Errorf("unknown code = %d, want 404", rec.Code)
	}
}

func TestOncePerCustomerCode(t *testing.T) {
	h := newRouter(newMemRepo())
	call(t, h, "POST", "/api/promos", asAdmin(t), map[string]any{"code": "BIENVENUE20", "percent_off": 20, "once_per_customer": true, "is_active": true})
	redeem := func(order string) int {
		rec, _ := call(t, h, "POST", "/internal/promos/redeem", internalKey,
			map[string]any{"code": "BIENVENUE20", "order_id": order, "customer_id": "c1", "order_amount_cents": 3000})
		return rec.Code
	}
	if redeem("o1") != 200 || redeem("o2") != 409 {
		t.Error("a customer must be able to use a once-per-customer code only once")
	}
	if rec, _ := call(t, h, "GET", "/api/promos/preview?code=bienvenue20&amountCents=3000", asCustomer(t, "c1"), nil); rec.Code != 409 {
		t.Errorf("preview after use = %d, want 409", rec.Code)
	}
	if rec, _ := call(t, h, "GET", "/api/promos/preview?code=bienvenue20&amountCents=3000", asCustomer(t, "c2"), nil); rec.Code != 200 {
		t.Errorf("preview for another customer = %d, want 200", rec.Code)
	}
}

func TestWelcomeOfferIsPublicButPersonal(t *testing.T) {
	h := newRouter(newMemRepo())

	rec, out := call(t, h, "GET", "/api/promos/welcome", nil, nil)
	if rec.Code != 200 || out["code"] != "BIENVENUE20" || out["available"] != false || out["eligible"] != false {
		t.Errorf("no welcome code yet = %d %v", rec.Code, out)
	}

	call(t, h, "POST", "/api/promos", asAdmin(t), map[string]any{"code": "BIENVENUE20", "percent_off": 20, "once_per_customer": true, "is_active": true})

	rec, visitor := call(t, h, "GET", "/api/promos/welcome", nil, nil)
	if visitor["available"] != true || visitor["eligible"] != false || visitor["percent_off"].(float64) != 20 {
		t.Errorf("visitor = %v", visitor)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "private, no-store" {
		t.Errorf("Cache-Control = %q: the answer depends on who asks", cc)
	}
	if _, mine := call(t, h, "GET", "/api/promos/welcome", asCustomer(t, "c1"), nil); mine["eligible"] != true {
		t.Errorf("customer = %v", mine)
	}
	call(t, h, "POST", "/internal/promos/redeem", internalKey, map[string]any{"code": "BIENVENUE20", "order_id": "o1", "customer_id": "c1", "order_amount_cents": 3000})
	if _, used := call(t, h, "GET", "/api/promos/welcome", asCustomer(t, "c1"), nil); used["eligible"] != false || used["available"] != true {
		t.Errorf("after using it = %v", used)
	}
	// an invalid token never breaks the public page: the caller is just a visitor
	if rec, _ := call(t, h, "GET", "/api/promos/welcome", map[string]string{"Authorization": "Bearer garbage"}, nil); rec.Code != 200 {
		t.Errorf("welcome with a bad token = %d, want 200", rec.Code)
	}
}
