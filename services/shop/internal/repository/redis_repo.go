package repository

import (
	"context"
	"encoding/json"
	"time"

	"github.com/redis/go-redis/v9"
)

type RedisShopRepo struct {
	client *redis.Client
}

func NewRedisShopRepo(addr string, db int) *RedisShopRepo {
	client := redis.NewClient(&redis.Options{
		Addr: addr,
		DB:   db,
	})
	return &RedisShopRepo{client: client}
}

func (r *RedisShopRepo) GetItems(ctx context.Context, key string) ([]Item, error) {
	data, err := r.client.Get(ctx, key).Bytes()
	if err != nil {
		return nil, err
	}
	var items []Item
	if err := json.Unmarshal(data, &items); err != nil {
		return nil, err
	}
	return items, nil
}

func (r *RedisShopRepo) SetItems(ctx context.Context, key string, items []Item, ttl time.Duration) error {
	data, err := json.Marshal(items)
	if err != nil {
		return err
	}
	return r.client.Set(ctx, key, data, ttl).Err()
}

func (r *RedisShopRepo) Delete(ctx context.Context, key string) error {
	return r.client.Del(ctx, key).Err()
}

func ownedKey(userID string) string {
	return "shop:owned:" + userID
}

// GetOwnedIDs returns the cached owned set. ok=false means miss.
func (r *RedisShopRepo) GetOwnedIDs(ctx context.Context, userID string) ([]string, bool, error) {
	key := ownedKey(userID)
	n, err := r.client.Exists(ctx, key).Result()
	if err != nil {
		return nil, false, err
	}
	if n == 0 {
		return nil, false, nil
	}
	ids, err := r.client.SMembers(ctx, key).Result()
	if err != nil {
		return nil, false, err
	}
	// Sentinel so an empty inventory still counts as a warm cache.
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if id != "_" {
			out = append(out, id)
		}
	}
	return out, true, nil
}

func (r *RedisShopRepo) SetOwnedIDs(ctx context.Context, userID string, ids []string, ttl time.Duration) error {
	key := ownedKey(userID)
	pipe := r.client.TxPipeline()
	pipe.Del(ctx, key)
	members := make([]interface{}, 0, len(ids)+1)
	members = append(members, "_")
	for _, id := range ids {
		if id != "" {
			members = append(members, id)
		}
	}
	pipe.SAdd(ctx, key, members...)
	pipe.Expire(ctx, key, ttl)
	_, err := pipe.Exec(ctx)
	return err
}

func (r *RedisShopRepo) AddOwned(ctx context.Context, userID, itemID string) error {
	key := ownedKey(userID)
	n, err := r.client.Exists(ctx, key).Result()
	if err != nil || n == 0 {
		return err
	}
	return r.client.SAdd(ctx, key, itemID).Err()
}

func (r *RedisShopRepo) RemoveOwned(ctx context.Context, userID, itemID string) error {
	return r.client.SRem(ctx, ownedKey(userID), itemID).Err()
}
