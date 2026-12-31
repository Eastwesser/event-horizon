package service

import (
	"context"
	"fmt"
	"log"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	antiCheatRateWindow = time.Minute
	antiCheatRateMax    = 20
	antiCheatDupTTL     = 15 * time.Second
)

// AntiCheat rate-limits submits. Redis errors fail open so a cache outage
// does not block play.
type AntiCheat interface {
	Allow(ctx context.Context, userID, gameID string, score int) (ok bool, reason string)
}

type redisAntiCheat struct {
	rdb *redis.Client
}

// NewRedisAntiCheat connects to redis-game. A failed ping still returns a
// client; Allow fails open on command errors.
func NewRedisAntiCheat(addr string) AntiCheat {
	if addr == "" {
		return nil
	}
	rdb := redis.NewClient(&redis.Options{Addr: addr})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := rdb.Ping(ctx).Err(); err != nil {
		log.Printf("game anti-cheat redis ping failed (fail-open): %v", err)
	}
	return &redisAntiCheat{rdb: rdb}
}

func (a *redisAntiCheat) Allow(ctx context.Context, userID, gameID string, score int) (bool, string) {
	if a == nil || a.rdb == nil || userID == "" || gameID == "" {
		return true, ""
	}
	rateKey := fmt.Sprintf("ac:rate:%s:%s", userID, gameID)
	n, err := a.rdb.Incr(ctx, rateKey).Result()
	if err != nil {
		log.Printf("anti-cheat INCR fail-open: %v", err)
		return true, ""
	}
	if n == 1 {
		_ = a.rdb.Expire(ctx, rateKey, antiCheatRateWindow).Err()
	}
	if n > antiCheatRateMax {
		return false, "too many submits"
	}

	dupKey := fmt.Sprintf("ac:dup:%s:%s:%d", userID, gameID, score)
	first, err := a.rdb.SetNX(ctx, dupKey, "1", antiCheatDupTTL).Result()
	if err != nil {
		log.Printf("anti-cheat SETNX fail-open: %v", err)
		return true, ""
	}
	if !first {
		return false, "duplicate submit"
	}

	lastKey := fmt.Sprintf("ac:last:%s:%s", userID, gameID)
	_ = a.rdb.Set(ctx, lastKey, score, 10*time.Minute).Err()
	_, _ = a.rdb.Get(ctx, lastKey).Result()
	return true, ""
}
