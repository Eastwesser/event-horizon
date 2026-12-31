package repository

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"
)

type RedisBillingRepo struct {
	client *redis.Client
}

func NewRedisBillingRepo(addr string, db int) *RedisBillingRepo {
	client := redis.NewClient(&redis.Options{
		Addr: addr,
		DB:   db,
	})
	return &RedisBillingRepo{client: client}
}

// GetBalance returns the cached amount and whether the key was present.
// A miss is (0, false, nil), not a sentinel negative balance.
func (r *RedisBillingRepo) GetBalance(ctx context.Context, userID string, currency CurrencyType) (int, bool, error) {
	key := fmt.Sprintf("billing:%s:%s", userID, currency)
	val, err := r.client.Get(ctx, key).Result()
	if err == redis.Nil {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	n, convErr := strconv.Atoi(val)
	if convErr != nil {
		return 0, false, convErr
	}
	return n, true, nil
}

func (r *RedisBillingRepo) SetBalance(ctx context.Context, userID string, currency CurrencyType, balance int, ttl time.Duration) error {
	key := fmt.Sprintf("billing:%s:%s", userID, currency)
	return r.client.Set(ctx, key, balance, ttl).Err()
}

func (r *RedisBillingRepo) DeleteBalance(ctx context.Context, userID string, currency CurrencyType) error {
	key := fmt.Sprintf("billing:%s:%s", userID, currency)
	return r.client.Del(ctx, key).Err()
}

func (r *RedisBillingRepo) SetNX(ctx context.Context, key string, value interface{}, expiration time.Duration) (bool, error) {
	return r.client.SetNX(ctx, key, value, expiration).Result()
}

// IncrByExpire increments a counter and sets TTL on first write.
func (r *RedisBillingRepo) IncrByExpire(ctx context.Context, key string, n int64, ttl time.Duration) (int64, error) {
	val, err := r.client.IncrBy(ctx, key, n).Result()
	if err != nil {
		return 0, err
	}
	if val == n {
		_ = r.client.Expire(ctx, key, ttl).Err()
	}
	return val, nil
}
