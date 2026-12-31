package service

// MaxTicketsForGame is the strict per-submit ticket cap (RM-3).
func MaxTicketsForGame(gameID string) int {
	switch gameID {
	case "hexagon", "flappy":
		return 100
	case "twenty48":
		return 80
	case "gears":
		return 60
	case "towers":
		return 50
	case "companion":
		return 30
	case "memory", "hanoi":
		return 20
	default:
		return 0
	}
}

// DailyTicketsPerGame caps tickets granted per user+game per UTC day.
const DailyTicketsPerGame = 200

// ClampGameTickets applies the per-game submit cap.
func ClampGameTickets(gameID string, tickets int) int {
	if tickets <= 0 {
		return 0
	}
	max := MaxTicketsForGame(gameID)
	if max <= 0 {
		return 0
	}
	if tickets > max {
		return max
	}
	return tickets
}
