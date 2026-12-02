package planner

import (
	"log/slog"
	"time"
)

// logPlanned logs a planning result for observability.
func logPlanned(intentID string, cellsConsidered, steps int, totalCost float64, elapsed time.Duration) {
	slog.Info("Planner result",
		"intent", intentID,
		"cells", cellsConsidered,
		"steps", steps,
		"cost", totalCost,
		"elapsed", elapsed)
}
