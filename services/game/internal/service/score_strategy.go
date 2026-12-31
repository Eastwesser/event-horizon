package service

import (
	"fmt"
	"log"

	hexagonValidator "github.com/Eastwesser/event-horizon/services/game/games/hexagons"
	"github.com/Eastwesser/event-horizon/services/game/games/memory"
)

// scoreEval is the per-game validation + reward result.
type scoreEval struct {
	Score   int
	Lamps   int
	Tickets int
	Message string
	OK      bool
}

type scoreStrategy interface {
	Evaluate(req *SubmitScoreRequest) scoreEval
}

type hexagonStrategy struct {
	validator *hexagonValidator.Validator
}

func (s hexagonStrategy) Evaluate(req *SubmitScoreRequest) scoreEval {
	valid, valScore, err := s.validator.ValidateMoves(req.Seed, req.Moves, req.Score)
	if err != nil {
		log.Printf("❌ Hexagon validation error: %v", err)
		return scoreEval{Message: "validation error"}
	}
	if !valid {
		log.Printf("⚠️ Invalid hexagon game state for user %s", req.UserID)
		return scoreEval{Message: "invalid game state or moves"}
	}
	tickets := 0
	if valScore > 0 {
		tickets = valScore / 100
		if tickets > 100 {
			tickets = 100
		}
	}
	return scoreEval{Score: valScore, Lamps: 10, Tickets: tickets, OK: true}
}

type memoryStrategy struct{}

func (memoryStrategy) Evaluate(req *SubmitScoreRequest) scoreEval {
	game := memory.NewMemoryGame(req.Seed)
	var memoryMoves []memory.Move
	for _, m := range req.Moves {
		memoryMoves = append(memoryMoves, memory.Move{
			CardIndex1: int(m.FromX),
			CardIndex2: int(m.ToX),
		})
	}
	valid, valScore, err := game.ValidateMoves(req.Seed, memoryMoves, req.Score)
	if err != nil {
		log.Printf("❌ Memory validation error: %v", err)
		return scoreEval{Message: "validation error"}
	}
	if !valid {
		log.Printf("⚠️ Invalid memory game state for user %s", req.UserID)
		return scoreEval{Message: "invalid game state or moves"}
	}
	if valScore < 100 || valScore > 1000 {
		return scoreEval{Message: "score out of allowed range"}
	}
	lamps, tickets := game.CalculateRewards(valScore)
	return scoreEval{Score: valScore, Lamps: lamps, Tickets: tickets, OK: true}
}

type rangeStrategy struct {
	min, max int
	eval     func(req *SubmitScoreRequest) scoreEval
}

func (s rangeStrategy) Evaluate(req *SubmitScoreRequest) scoreEval {
	if req.Score < s.min || req.Score > s.max {
		return scoreEval{Message: "score out of allowed range"}
	}
	return s.eval(req)
}

func strategies(hex *hexagonValidator.Validator) map[string]scoreStrategy {
	return map[string]scoreStrategy{
		"hexagon": hexagonStrategy{validator: hex},
		"memory":  memoryStrategy{},
		"flappy": rangeStrategy{min: 0, max: 10000, eval: func(req *SubmitScoreRequest) scoreEval {
			if req.Level < 1 || req.Level > 10 {
				return scoreEval{Message: "flappy level must be 1-10"}
			}
			tickets := req.Score/10 + (req.Level-1)*5
			if tickets > 100 {
				tickets = 100
			}
			return scoreEval{Score: req.Score, Lamps: 5 + (req.Level - 1), Tickets: tickets, OK: true}
		}},
		"towers": rangeStrategy{min: 0, max: 10000, eval: func(req *SubmitScoreRequest) scoreEval {
			tickets := req.Score / 20
			if tickets > 50 {
				tickets = 50
			}
			return scoreEval{Score: req.Score, Lamps: 5, Tickets: tickets, OK: true}
		}},
		"hanoi": rangeStrategy{min: 100, max: 1000, eval: func(req *SubmitScoreRequest) scoreEval {
			tickets := 5
			if req.Score > 500 {
				tickets += (req.Score - 500) / 100
			}
			if tickets > 20 {
				tickets = 20
			}
			lamps := 5
			if req.Score >= 900 {
				lamps += 5
			}
			return scoreEval{Score: req.Score, Lamps: lamps, Tickets: tickets, OK: true}
		}},
		"twenty48": rangeStrategy{min: 0, max: 100000, eval: func(req *SubmitScoreRequest) scoreEval {
			tickets := req.Score / 200
			if tickets > 80 {
				tickets = 80
			}
			return scoreEval{Score: req.Score, Lamps: 5, Tickets: tickets, OK: true}
		}},
		"gears": rangeStrategy{min: 0, max: 50000, eval: func(req *SubmitScoreRequest) scoreEval {
			tickets := req.Score / 50
			if tickets > 60 {
				tickets = 60
			}
			return scoreEval{Score: req.Score, Lamps: 5, Tickets: tickets, OK: true}
		}},
		"companion": rangeStrategy{min: 0, max: 10000, eval: func(req *SubmitScoreRequest) scoreEval {
			tickets := req.Score / 100
			if tickets > 30 {
				tickets = 30
			}
			return scoreEval{Score: req.Score, Lamps: 3, Tickets: tickets, OK: true}
		}},
	}
}

func evaluateScore(req *SubmitScoreRequest, hex *hexagonValidator.Validator) scoreEval {
	st, ok := strategies(hex)[req.GameID]
	if !ok {
		return scoreEval{Message: fmt.Sprintf("unknown game_id: %s", req.GameID)}
	}
	return st.Evaluate(req)
}

// MaxTicketsForGame is the per-submit ticket cap (RM-3). Billing clamps to the same table.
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
