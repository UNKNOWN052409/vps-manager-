package planner

import (
	"log"
	"time"
)

// logPlanned logs a planning result for observability.
func logPlanned(intentID string, cellsConsidered, steps int, totalCost float64, elapsed time.Duration) {
	log.Printf("[Planner] Intent %s: %d Cells → %d steps, ~$%.4f, %v",
		intentID, cellsConsidered, steps, totalCost, elapsed)
}
