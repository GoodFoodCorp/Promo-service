package application

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"goodfood/promo-service/internal/domain"
)

var errBoom = errors.New("boom")

// failingRepo wraps the fake repository and fails the operations flagged.
type failingRepo struct {
	*fakeRepo
	failCreate, failHasRedeemed, failGetByCode, failRelease, failUpdate, failDelete bool
}

func (f *failingRepo) Create(ctx context.Context, p *domain.PromoCode) error {
	if f.failCreate {
		return errBoom
	}
	return f.fakeRepo.Create(ctx, p)
}

func (f *failingRepo) GetByCode(ctx context.Context, code string) (*domain.PromoCode, error) {
	if f.failGetByCode {
		return nil, errBoom
	}
	return f.fakeRepo.GetByCode(ctx, code)
}

func (f *failingRepo) HasRedeemed(ctx context.Context, promoID, customerID string) (bool, error) {
	if f.failHasRedeemed {
		return false, errBoom
	}
	return f.fakeRepo.HasRedeemed(ctx, promoID, customerID)
}

func (f *failingRepo) Release(ctx context.Context, orderID string, now time.Time) error {
	if f.failRelease {
		return errBoom
	}
	return f.fakeRepo.Release(ctx, orderID, now)
}

func (f *failingRepo) Update(ctx context.Context, p *domain.PromoCode) error {
	if f.failUpdate {
		return errBoom
	}
	return f.fakeRepo.Update(ctx, p)
}

func (f *failingRepo) Delete(ctx context.Context, id string) error {
	if f.failDelete {
		return errBoom
	}
	return f.fakeRepo.Delete(ctx, id)
}

func validInput(code string) domain.PromoCodeInput {
	return domain.PromoCodeInput{Code: code, PercentOff: 10, IsActive: true}
}

func assertDomainCode(t *testing.T, err error, code domain.ErrorCode) {
	t.Helper()
	var derr *domain.Error
	require.ErrorAs(t, err, &derr)
	assert.Equal(t, code, derr.Code)
}

func TestHasRole(t *testing.T) {
	assert.True(t, admin.HasRole(RoleAdmin))
	assert.False(t, customer.HasRole(RoleAdmin))
	assert.False(t, Actor{}.HasRole(RoleAdmin))
}

func TestListPromoCodes(t *testing.T) {
	uc, _ := setup()
	ctx := context.Background()

	_, err := uc.ListPromoCodes(ctx, customer)
	assertDomainCode(t, err, domain.ErrCodeForbidden)

	_, err = uc.CreatePromoCode(ctx, admin, validInput("LISTME"))
	require.NoError(t, err)
	list, err := uc.ListPromoCodes(ctx, admin)
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, "LISTME", list[0].Code)
}

func TestCreatePromoCodeFailures(t *testing.T) {
	ctx := context.Background()
	uc, _ := setup()
	bad := validInput("BAD")
	bad.PercentOff = 0
	_, err := uc.CreatePromoCode(ctx, admin, bad)
	assertDomainCode(t, err, domain.ErrCodeValidation)

	repo := &failingRepo{fakeRepo: newFakeRepo(), failCreate: true}
	_, err = NewUseCases(repo).CreatePromoCode(ctx, admin, validInput("OK"))
	assert.ErrorIs(t, err, errBoom)
}

func TestUpdatePromoCode(t *testing.T) {
	ctx := context.Background()
	uc, _ := setup()
	created, err := uc.CreatePromoCode(ctx, admin, validInput("UPD"))
	require.NoError(t, err)

	_, err = uc.UpdatePromoCode(ctx, customer, created.ID, validInput("UPD"))
	assertDomainCode(t, err, domain.ErrCodeForbidden)

	_, err = uc.UpdatePromoCode(ctx, admin, "missing", validInput("UPD"))
	assertDomainCode(t, err, domain.ErrCodeNotFound)

	invalid := validInput("UPD")
	invalid.PercentOff = 101
	_, err = uc.UpdatePromoCode(ctx, admin, created.ID, invalid)
	assertDomainCode(t, err, domain.ErrCodeValidation)

	in := validInput("UPD")
	in.PercentOff = 25
	updated, err := uc.UpdatePromoCode(ctx, admin, created.ID, in)
	require.NoError(t, err)
	assert.Equal(t, 25, updated.PercentOff)
	assert.Equal(t, "UPD", updated.Code)

	repo := &failingRepo{fakeRepo: newFakeRepo()}
	failing := NewUseCases(repo)
	c2, err := failing.CreatePromoCode(ctx, admin, validInput("UPD2"))
	require.NoError(t, err)
	repo.failUpdate = true
	_, err = failing.UpdatePromoCode(ctx, admin, c2.ID, validInput("UPD2"))
	assert.ErrorIs(t, err, errBoom)
}

func TestDeletePromoCode(t *testing.T) {
	ctx := context.Background()
	repo := &failingRepo{fakeRepo: newFakeRepo()}
	uc := NewUseCases(repo)
	created, err := uc.CreatePromoCode(ctx, admin, validInput("DEL"))
	require.NoError(t, err)

	assertDomainCode(t, uc.DeletePromoCode(ctx, customer, created.ID), domain.ErrCodeForbidden)
	assertDomainCode(t, uc.DeletePromoCode(ctx, admin, "missing"), domain.ErrCodeNotFound)

	repo.failDelete = true
	assert.ErrorIs(t, uc.DeletePromoCode(ctx, admin, created.ID), errBoom)
	repo.failDelete = false

	require.NoError(t, uc.DeletePromoCode(ctx, admin, created.ID))
	_, err = repo.GetByID(ctx, created.ID)
	assertDomainCode(t, err, domain.ErrCodeNotFound)
}

func TestPreviewPromoCodeFailures(t *testing.T) {
	ctx := context.Background()
	repo := &failingRepo{fakeRepo: newFakeRepo()}
	uc := NewUseCases(repo)

	_, _, err := uc.PreviewPromoCode(ctx, Actor{}, "X", 1000)
	assertDomainCode(t, err, domain.ErrCodeForbidden)

	_, _, err = uc.PreviewPromoCode(ctx, customer, "UNKNOWN", 1000)
	assertDomainCode(t, err, domain.ErrCodeNotFound)

	in := validInput("ONCE")
	in.OncePerCustomer = true
	_, err = uc.CreatePromoCode(ctx, admin, in)
	require.NoError(t, err)

	repo.failHasRedeemed = true
	_, _, err = uc.PreviewPromoCode(ctx, customer, "once", 1000)
	assert.ErrorIs(t, err, errBoom)
	repo.failHasRedeemed = false

	_, err = uc.RedeemPromoCode(ctx, "ONCE", "order-1", customer.UserID, 1000)
	require.NoError(t, err)
	_, _, err = uc.PreviewPromoCode(ctx, customer, "ONCE", 1000)
	assertDomainCode(t, err, domain.ErrCodeConflict)
}

func TestWelcomeOfferRepositoryErrors(t *testing.T) {
	ctx := context.Background()
	repo := &failingRepo{fakeRepo: newFakeRepo(), failGetByCode: true}
	uc := NewUseCases(repo)

	_, err := uc.GetWelcomeOffer(ctx, customer)
	assert.ErrorIs(t, err, errBoom)

	repo.failGetByCode = false
	in := validInput(WelcomeCode)
	in.OncePerCustomer = true
	_, err = uc.CreatePromoCode(ctx, admin, in)
	require.NoError(t, err)
	repo.failHasRedeemed = true
	_, err = uc.GetWelcomeOffer(ctx, customer)
	assert.ErrorIs(t, err, errBoom)

	// An admin is not a customer: the offer is available but not eligible.
	repo.failHasRedeemed = false
	offer, err := uc.GetWelcomeOffer(ctx, admin)
	require.NoError(t, err)
	assert.True(t, offer.Available)
	assert.False(t, offer.Eligible)
}

func TestReleaseRedemptionValidatesAndPropagates(t *testing.T) {
	ctx := context.Background()
	repo := &failingRepo{fakeRepo: newFakeRepo(), failRelease: true}
	uc := NewUseCases(repo)

	assertDomainCode(t, uc.ReleaseRedemption(ctx, ""), domain.ErrCodeValidation)
	assert.ErrorIs(t, uc.ReleaseRedemption(ctx, "order-1"), errBoom)
	repo.failRelease = false
	assert.NoError(t, uc.ReleaseRedemption(ctx, "order-1"))
}
