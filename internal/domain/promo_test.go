package domain

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func intp(n int) *int { return &n }

func at(h int) time.Time { return time.Date(2026, 10, 10, h, 0, 0, 0, time.UTC) }

func assertCode(t *testing.T, err error, code ErrorCode) {
	t.Helper()
	var derr *Error
	require.True(t, errors.As(err, &derr), "want a domain error, got %v", err)
	assert.Equal(t, code, derr.Code)
}

func TestNormalizeCode(t *testing.T) {
	assert.Equal(t, "BIENVENUE20", NormalizeCode("  bienvenue20 \n"))
	assert.Equal(t, "", NormalizeCode("   "))
}

func TestNewPromoCode(t *testing.T) {
	t.Run("a code created inactive stays inactive", func(t *testing.T) {
		p, err := NewPromoCode(PromoCodeInput{Code: "OFF", PercentOff: 10, IsActive: false})
		require.NoError(t, err)
		assert.False(t, p.IsActive)
		assert.Error(t, p.CheckEligible(time.Now().Add(time.Minute), 1000))
	})

	t.Run("stores the code normalised, active from now", func(t *testing.T) {
		p, err := NewPromoCode(PromoCodeInput{Code: " ete10 ", PercentOff: 10, IsActive: true})
		require.NoError(t, err)
		assert.Equal(t, "ETE10", p.Code)
		assert.True(t, p.IsActive)
		assert.NotEmpty(t, p.ID)
		assert.WithinDuration(t, time.Now(), p.StartsAt, time.Second)
	})

	t.Run("keeps a future start and the once-per-customer flag", func(t *testing.T) {
		start := time.Now().Add(48 * time.Hour)
		p, err := NewPromoCode(PromoCodeInput{Code: "X", PercentOff: 5, StartsAt: &start, OncePerCustomer: true})
		require.NoError(t, err)
		assert.True(t, p.StartsAt.Equal(start))
		assert.True(t, p.OncePerCustomer)
	})

	invalid := map[string]PromoCodeInput{
		"no code":                  {Code: "  ", PercentOff: 10},
		"0 percent":                {Code: "A", PercentOff: 0},
		"101 percent":              {Code: "A", PercentOff: 101},
		"negative minimum":         {Code: "A", PercentOff: 10, MinOrderAmountCents: -1},
		"zero redemptions allowed": {Code: "A", PercentOff: 10, MaxRedemptions: intp(0)},
		"expires before start":     {Code: "A", PercentOff: 10, ExpiresAt: ptrTime(time.Now().Add(-time.Hour))},
	}
	for name, in := range invalid {
		t.Run("rejects "+name, func(t *testing.T) {
			_, err := NewPromoCode(in)
			assertCode(t, err, ErrCodeValidation)
		})
	}

	t.Run("accepts the bounds", func(t *testing.T) {
		for _, pct := range []int{1, 100} {
			_, err := NewPromoCode(PromoCodeInput{Code: "A", PercentOff: pct})
			require.NoError(t, err)
		}
	})
}

func ptrTime(t time.Time) *time.Time { return &t }

func TestApplyUpdate(t *testing.T) {
	newPromo := func() *PromoCode {
		p, err := NewPromoCode(PromoCodeInput{Code: "ETE10", PercentOff: 10, MaxRedemptions: intp(100)})
		require.NoError(t, err)
		p.RedemptionsUsed = 40
		return p
	}

	t.Run("changes the terms but never the code", func(t *testing.T) {
		p := newPromo()
		require.NoError(t, p.ApplyUpdate(PromoCodeInput{Code: "OTHER", PercentOff: 25, MinOrderAmountCents: 1500, MaxRedemptions: intp(50), IsActive: false}))
		assert.Equal(t, "ETE10", p.Code)
		assert.Equal(t, 25, p.PercentOff)
		assert.EqualValues(t, 1500, p.MinOrderAmountCents)
		assert.False(t, p.IsActive)
	})

	t.Run("cannot cap usage below what was already used", func(t *testing.T) {
		p := newPromo()
		assertCode(t, p.ApplyUpdate(PromoCodeInput{PercentOff: 10, MaxRedemptions: intp(39), IsActive: true}), ErrCodeValidation)
		require.NoError(t, p.ApplyUpdate(PromoCodeInput{PercentOff: 10, MaxRedemptions: intp(40), IsActive: true}))
	})

	t.Run("an invalid update leaves the code untouched", func(t *testing.T) {
		p := newPromo()
		assertCode(t, p.ApplyUpdate(PromoCodeInput{PercentOff: 500, IsActive: true}), ErrCodeValidation)
		assert.Equal(t, 10, p.PercentOff)
	})
}

func TestCheckEligible(t *testing.T) {
	base := func() *PromoCode {
		return &PromoCode{IsActive: true, StartsAt: at(8), ExpiresAt: ptrTime(at(20)), MaxRedemptions: intp(2), MinOrderAmountCents: 1000}
	}
	cases := []struct {
		name   string
		mutate func(*PromoCode)
		now    time.Time
		amount int64
		ok     bool
	}{
		{"eligible", func(*PromoCode) {}, at(12), 1000, true},
		{"deactivated", func(p *PromoCode) { p.IsActive = false }, at(12), 1000, false},
		{"not started yet", func(*PromoCode) {}, at(7), 1000, false},
		{"exactly at the start", func(*PromoCode) {}, at(8), 1000, true},
		{"expired", func(*PromoCode) {}, at(21), 1000, false},
		{"exactly at the expiry", func(*PromoCode) {}, at(20), 1000, true},
		{"never expires", func(p *PromoCode) { p.ExpiresAt = nil }, at(23).AddDate(5, 0, 0), 1000, true},
		{"cap reached", func(p *PromoCode) { p.RedemptionsUsed = 2 }, at(12), 1000, false},
		{"one use left", func(p *PromoCode) { p.RedemptionsUsed = 1 }, at(12), 1000, true},
		{"unlimited", func(p *PromoCode) { p.MaxRedemptions = nil; p.RedemptionsUsed = 1_000_000 }, at(12), 1000, true},
		{"below the minimum", func(*PromoCode) {}, at(12), 999, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := base()
			c.mutate(p)
			err := p.CheckEligible(c.now, c.amount)
			if c.ok {
				require.NoError(t, err)
				return
			}
			assertCode(t, err, ErrCodeConflict)
		})
	}
}

func TestDiscountForRoundsDown(t *testing.T) {
	cases := []struct {
		pct    int
		amount int64
		want   int64
	}{
		{10, 2598, 259}, // 259,8 -> 259: never more than the percentage
		{20, 1000, 200},
		{100, 1299, 1299},
		{1, 99, 0},
		{15, 0, 0},
	}
	for _, c := range cases {
		assert.Equal(t, c.want, (&PromoCode{PercentOff: c.pct}).DiscountFor(c.amount), "%d%% of %d", c.pct, c.amount)
	}
}

func TestCanBeDeletedOnlyWithoutHistory(t *testing.T) {
	assert.True(t, (&PromoCode{}).CanBeDeleted())
	assert.False(t, (&PromoCode{RedemptionsUsed: 1}).CanBeDeleted())
}

func TestErrors(t *testing.T) {
	assert.Equal(t, "NOT_FOUND: x", NewNotFoundError("x").Error())
	assertCode(t, ErrAlreadyUsedByCustomer(), ErrCodeConflict)
	assertCode(t, NewForbiddenError("x"), ErrCodeForbidden)
}
