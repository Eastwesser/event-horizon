package service

import (
	"context"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/Eastwesser/event-horizon/services/billing/internal/repository"
)

type BillingService interface {
	GetBalance(ctx context.Context, userID string, currency repository.CurrencyType) (int, error)
	AddCurrency(ctx context.Context, userID string, currency repository.CurrencyType, amount int, reason, referenceID string) (int, error)
	SpendCurrency(ctx context.Context, userID string, currency repository.CurrencyType, amount int, reason, referenceID string, checkOnly bool) (int, error)
	GetTransactionHistory(ctx context.Context, userID string, currency repository.CurrencyType, limit, offset int) ([]repository.Transaction, int, error)
}

// BillingStore is the PostgreSQL port.
type BillingStore interface {
	GetBalance(ctx context.Context, userID string, currency repository.CurrencyType) (int, error)
	AddBalance(ctx context.Context, userID string, currency repository.CurrencyType, amount int, reason, referenceID string) (int, error)
	SpendBalance(ctx context.Context, userID string, currency repository.CurrencyType, amount int, reason, referenceID string) (int, error)
	GetTransactionHistory(ctx context.Context, userID string, currency repository.CurrencyType, limit, offset int) ([]repository.Transaction, int, error)
	BatchInsertTransactions(ctx context.Context, transactions []repository.Transaction) error
}

// BillingCache is the Redis port. GetBalance reports a miss with ok=false.
type BillingCache interface {
	GetBalance(ctx context.Context, userID string, currency repository.CurrencyType) (int, bool, error)
	SetBalance(ctx context.Context, userID string, currency repository.CurrencyType, balance int, ttl time.Duration) error
	DeleteBalance(ctx context.Context, userID string, currency repository.CurrencyType) error
}

type balCall struct {
	wg  sync.WaitGroup
	bal int
	err error
}

type billingService struct {
	pgRepo    BillingStore
	redisRepo BillingCache
	flight    sync.Mutex
	calls     map[string]*balCall
}

func NewBillingService(pgRepo BillingStore, redisRepo BillingCache) BillingService {
	return &billingService{
		pgRepo:    pgRepo,
		redisRepo: redisRepo,
		calls:     make(map[string]*balCall),
	}
}

func (s *billingService) GetBalance(ctx context.Context, userID string, currency repository.CurrencyType) (int, error) {
	cached, ok, err := s.redisRepo.GetBalance(ctx, userID, currency)
	if err != nil && err != redis.Nil {
		log.Printf("Redis get error: %v", err)
	}
	if ok {
		return cached, nil
	}

	key := userID + ":" + string(currency)
	s.flight.Lock()
	if call, exists := s.calls[key]; exists {
		s.flight.Unlock()
		call.wg.Wait()
		return call.bal, call.err
	}
	call := &balCall{}
	call.wg.Add(1)
	s.calls[key] = call
	s.flight.Unlock()

	balance, err := s.pgRepo.GetBalance(ctx, userID, currency)
	if err == nil {
		_ = s.redisRepo.SetBalance(ctx, userID, currency, balance, 5*time.Minute)
	}
	call.bal, call.err = balance, err
	call.wg.Done()
	s.flight.Lock()
	delete(s.calls, key)
	s.flight.Unlock()
	return balance, err
}

func (s *billingService) AddCurrency(ctx context.Context, userID string, currency repository.CurrencyType, amount int, reason, referenceID string) (int, error) {
	if amount <= 0 {
		return 0, fmt.Errorf("amount must be positive")
	}

	newBalance, err := s.pgRepo.AddBalance(ctx, userID, currency, amount, reason, referenceID)
	if err != nil {
		return 0, err
	}

	_ = s.redisRepo.DeleteBalance(ctx, userID, currency)

	return newBalance, nil
}

func (s *billingService) SpendCurrency(ctx context.Context, userID string, currency repository.CurrencyType, amount int, reason, referenceID string, checkOnly bool) (int, error) {
	if amount <= 0 {
		return 0, fmt.Errorf("amount must be positive")
	}

	if checkOnly {
		balance, err := s.pgRepo.GetBalance(ctx, userID, currency)
		if err != nil {
			return 0, err
		}
		if balance < amount {
			return 0, fmt.Errorf("insufficient balance: have %d, need %d", balance, amount)
		}
		return balance, nil
	}

	newBalance, err := s.pgRepo.SpendBalance(ctx, userID, currency, amount, reason, referenceID)
	if err != nil {
		return 0, err
	}

	_ = s.redisRepo.DeleteBalance(ctx, userID, currency)

	return newBalance, nil
}

func (s *billingService) GetTransactionHistory(ctx context.Context, userID string, currency repository.CurrencyType, limit, offset int) ([]repository.Transaction, int, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	return s.pgRepo.GetTransactionHistory(ctx, userID, currency, limit, offset)
}

// TransactionBatch для групповой записи
type TransactionBatch struct {
	transactions []repository.Transaction
	mu           sync.Mutex
}

func NewTransactionBatch() *TransactionBatch {
	return &TransactionBatch{
		transactions: make([]repository.Transaction, 0, 100),
	}
}

func (b *TransactionBatch) Add(tx repository.Transaction) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.transactions = append(b.transactions, tx)
}

func (b *TransactionBatch) Flush(ctx context.Context, pgRepo BillingStore) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if len(b.transactions) == 0 {
		return
	}

	if err := pgRepo.BatchInsertTransactions(ctx, b.transactions); err != nil {
		log.Printf("Failed to batch insert transactions: %v", err)
	}

	b.transactions = b.transactions[:0]
}

func (b *TransactionBatch) Len() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.transactions)
}
