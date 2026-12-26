package worker

// NATS subjects mirrored into history (gateway may publish event.user.registered).
var Subjects = []string{
	"payment.completed",
	"author.upserted",
	"shop.purchased",
	"score.updated",
	"user.registered",
	"event.user.registered",
}