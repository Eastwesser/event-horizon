package repository

// TransactionalRepository is PostgreSQL inventory storage with transactional outbox support.
// MongoDB implements InventoryRepository only (no outbox).
type TransactionalRepository interface {
	InventoryRepository
	ItemOutboxWriter
}