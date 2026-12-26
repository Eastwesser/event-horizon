package repository

import (
	"context"
	"testing"
	"time"

	"github.com/Eastwesser/event-horizon/services/inventory/internal/model"
)

type includingDeletedStub struct {
	item *model.Item
}

func (s *includingDeletedStub) CreateItem(context.Context, *model.Item) error { return nil }
func (s *includingDeletedStub) GetItem(context.Context, string) (*model.Item, error) {
	return nil, model.ErrItemNotFound
}
func (s *includingDeletedStub) UpdateItem(context.Context, *model.Item) error { return nil }
func (s *includingDeletedStub) DeleteItem(context.Context, string) error      { return nil }
func (s *includingDeletedStub) SearchItems(context.Context, map[string]interface{}, int, int) ([]*model.Item, int64, error) {
	return nil, 0, nil
}
func (s *includingDeletedStub) GetByAuthor(context.Context, string) ([]*model.Item, int64, error) {
	return nil, 0, nil
}
func (s *includingDeletedStub) GetByType(context.Context, string) ([]*model.Item, int64, error) {
	return nil, 0, nil
}
func (s *includingDeletedStub) BulkCreateItems(context.Context, []*model.Item) error { return nil }
func (s *includingDeletedStub) ReserveItem(context.Context, string, int) (int, error) {
	return 0, nil
}
func (s *includingDeletedStub) ReleaseItem(context.Context, string, int) (int, error) {
	return 0, nil
}
func (s *includingDeletedStub) SoftDeleteItem(context.Context, string) error { return nil }
func (s *includingDeletedStub) RestoreItem(context.Context, string) error    { return nil }
func (s *includingDeletedStub) GetStats(context.Context) (*model.Stats, error) {
	return &model.Stats{}, nil
}
func (s *includingDeletedStub) GetItemIncludingDeleted(_ context.Context, id string) (*model.Item, error) {
	if s.item != nil && s.item.ID == id {
		return s.item, nil
	}
	return nil, model.ErrItemNotFound
}

func TestCachedRepository_GetItemIncludingDeleted_Passthrough(t *testing.T) {
	deletedAt := time.Now().UTC()
	base := &includingDeletedStub{item: &model.Item{ID: "gone", Name: "retired", DeletedAt: &deletedAt}}
	repo := &CachedRepository{next: base}

	got, err := repo.GetItemIncludingDeleted(context.Background(), "gone")
	if err != nil || got == nil || got.ID != "gone" || got.DeletedAt == nil {
		t.Fatalf("got %+v err=%v", got, err)
	}

	if _, err := repo.GetItemIncludingDeleted(context.Background(), "missing"); err == nil {
		t.Fatal("expected not found")
	}
}
