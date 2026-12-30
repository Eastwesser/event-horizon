package service

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Eastwesser/event-horizon/services/payment/internal/model"
	"github.com/Eastwesser/event-horizon/services/payment/internal/repository"
)

type mockPayStore struct {
	payment     *model.Payment
	sub         *model.Subscription
	createErr   error
	completeErr error
	getSubErr   error
	created     *model.Payment
	setComplete bool
	createSubErr error 
}

func (m *mockPayStore) CreatePayment(_ context.Context, p *model.Payment) error {
	m.created = p
	return m.createErr
}

func (m *mockPayStore) GetPayment(context.Context, string) (*model.Payment, error) {
	if m.payment == nil {
		return nil, errors.New("not found")
	}
	cp := *m.payment
	return &cp, nil
}

func (m *mockPayStore) CompletePaymentAndActivateSubscription(context.Context, string, string, *model.Subscription, string, map[string]any) error {
	m.setComplete = true
	return m.completeErr
}

func (m *mockPayStore) GetActiveSubscription(context.Context, string) (*model.Subscription, error) {
	if m.getSubErr != nil {
		return nil, m.getSubErr
	}
	if m.sub == nil {
		return nil, errors.New("no sub")
	}
	cp := *m.sub
	return &cp, nil
}

type mockSubCache struct {
	sub    *model.Subscription
	gets   int
	sets   int
	getErr error
}

func (m *mockSubCache) GetSubscription(context.Context, string) (*model.Subscription, error) {
	m.gets++
	if m.getErr != nil {
		return nil, m.getErr
	}
	if m.sub == nil {
		return nil, errors.New("miss")
	}
	cp := *m.sub
	return &cp, nil
}

func (m *mockSubCache) SetSubscription(_ context.Context, sub *model.Subscription) error {
	m.sets++
	m.sub = sub
	return nil
}

func TestCreateCheckout(t *testing.T) {
	store := &mockPayStore{}
	svc := New(store, nil, "https://boosty.to/eh", "secret", 30)
	if _, err := svc.CreateCheckout(context.Background(), "u1", "free"); !errors.Is(err, model.ErrInvalidInput) {
		t.Fatalf("%v", err)
	}
	p, err := svc.CreateCheckout(context.Background(), "u1", model.PlanPresent)
	if err != nil || p.CheckoutURL == "" || !strings.Contains(p.CheckoutURL, "payment_id=") {
		t.Fatalf("%+v err=%v", p, err)
	}
	if store.created == nil || store.created.UserID != "u1" {
		t.Fatal("not persisted")
	}
}

func TestCanPurchaseMerch(t *testing.T) {
	now := time.Now().UTC()
	active := &model.Subscription{UserID: "u1", Status: model.StatusActive, ExpiresAt: now.Add(time.Hour)}
	store := &mockPayStore{sub: active}
	ok, reason := New(store, nil, "", "", 30).CanPurchaseMerch(context.Background(), "u1")
	if !ok || reason != "" {
		t.Fatalf("ok=%v reason=%q", ok, reason)
	}
	store.getSubErr = errors.New("missing")
	store.sub = nil
	ok, reason = New(store, nil, "", "", 30).CanPurchaseMerch(context.Background(), "u1")
	if ok || !strings.Contains(reason, "subscription") {
		t.Fatalf("ok=%v reason=%q", ok, reason)
	}
}

func TestGetSubscription_CacheHit(t *testing.T) {
	now := time.Now().UTC()
	cached := &model.Subscription{UserID: "u1", Status: model.StatusActive, ExpiresAt: now.Add(time.Hour)}
	cache := &mockSubCache{sub: cached}
	store := &mockPayStore{getSubErr: errors.New("should not hit")}
	got, err := New(store, cache, "", "", 30).GetSubscription(context.Background(), "u1")
	if err != nil || got.UserID != "u1" || cache.gets != 1 {
		t.Fatalf("%+v err=%v", got, err)
	}
}

func TestConfirmPayment_UnauthorizedAndHappy(t *testing.T) {
	store := &mockPayStore{payment: &model.Payment{ID: "p1", UserID: "u1", Plan: model.PlanPresent, AmountRub: 200}}
	svc := New(store, &mockSubCache{}, "https://x", "sekrit", 30)
	_, err := svc.ConfirmPayment(context.Background(), "p1", "ref", "wrong", 0)
	if !errors.Is(err, model.ErrUnauthorized) {
		t.Fatalf("%v", err)
	}
	sub, err := svc.ConfirmPayment(context.Background(), "p1", "ref", "sekrit", 200)
	if err != nil || sub.UserID != "u1" || !store.setComplete {
		t.Fatalf("%+v err=%v", sub, err)
	}
}

func TestConfirmPayment_AmountMismatch(t *testing.T) {
	store := &mockPayStore{payment: &model.Payment{ID: "p1", UserID: "u1", Plan: model.PlanPresent, AmountRub: 200}}
	svc := New(store, nil, "", "sekrit", 30)
	_, err := svc.ConfirmPayment(context.Background(), "p1", "ref", "sekrit", 199)
	if !errors.Is(err, model.ErrAmountMismatch) {
		t.Fatalf("%v", err)
	}
}

func TestConfirmPayment_AlreadyPaidIdempotent(t *testing.T) {
	now := time.Now().UTC()
	existing := &model.Subscription{ID: "s1", UserID: "u1", Status: model.StatusActive, ExpiresAt: now.Add(time.Hour)}
	store := &mockPayStore{
		payment:     &model.Payment{ID: "p1", UserID: "u1", Plan: model.PlanPresent, AmountRub: 200},
		completeErr: model.ErrAlreadyPaid,
		sub:         existing,
	}
	cache := &mockSubCache{}
	got, err := New(store, cache, "", "sekrit", 30).ConfirmPayment(context.Background(), "p1", "ref", "sekrit", 0)
	if err != nil || got.ID != "s1" || cache.sets != 1 {
		t.Fatalf("%+v err=%v sets=%d", got, err, cache.sets)
	}
}

func TestNew_DefaultSubscriptionDays(t *testing.T) {
	s := New(&mockPayStore{}, nil, "", "", 0)
	if s.subscriptionDays != 30 {
		t.Fatalf("%d", s.subscriptionDays)
	}
}

// GRANT SUBSCRIPTION 
func (m *mockPayStore) CreateSubscription(_ context.Context, sub *model.Subscription) error {
	return m.createSubErr
}

func (m *mockPayStore) CommerceTotals(context.Context) (repository.CommerceTotals, error) {
	return repository.CommerceTotals{}, nil
}

func (m *mockPayStore) RevokeSubscription(_ context.Context, userID string) error {
	return nil
}

func (m *mockSubCache) DeleteSubscription(_ context.Context, userID string) error {
	return nil
}

func TestGrantSubscription(t *testing.T) {
	store := &mockPayStore{}
	svc := New(store, &mockSubCache{}, "", "", 30)

	sub, err := svc.GrantSubscription(context.Background(), "user-1", model.PlanPresent, 30)
	if err != nil {
		t.Fatal(err)
	}
	if sub.UserID != "user-1" || sub.Plan != model.PlanPresent {
		t.Fatalf("%+v", sub)
	}
	if sub.Status != model.StatusActive {
		t.Fatalf("expected active, got %s", sub.Status)
	}
}

func TestRevokeSubscription(t *testing.T) {
	store := &mockPayStore{}
	svc := New(store, &mockSubCache{}, "", "", 30)

	err := svc.RevokeSubscription(context.Background(), "user-1")
	if err != nil {
		t.Fatal(err)
	}
}
