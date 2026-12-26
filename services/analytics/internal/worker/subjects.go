package worker

// NATS subjects ingested into ClickHouse (one durable consumer per subject).
var Subjects = []string{
	"payment.completed",
	"author.upserted",
	"shop.purchased",
	"score.updated",
	"user.registered",
}