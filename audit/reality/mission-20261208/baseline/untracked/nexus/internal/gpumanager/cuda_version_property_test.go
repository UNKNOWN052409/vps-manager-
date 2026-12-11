package gpumanager

import (
	"fmt"
	"math/rand"
	"testing"
)

// TestCUDAVersionNumericOrderingProperty covers this API's numeric major.minor
// comparison contract. It makes no driver/toolkit compatibility claim, and does
// not apply numeric ordering to ROCm identifiers or the string fallback.
func TestCUDAVersionNumericOrderingProperty(t *testing.T) {
	const radix = 256
	boundaries := []int{0, 1, 8, 9, 10, 11, 99, 100, 255}
	for _, seed := range []int64{1, 9, 10, 0xcada} {
		t.Run(fmt.Sprintf("seed_%d", seed), func(t *testing.T) {
			type version struct {
				text string
				rank int
			}
			versions := make([]version, 0, len(boundaries)*len(boundaries)+32)
			add := func(major, minor int) {
				// Both components are in [0, radix). Rank is a numeric
				// oracle derived before formatting, without calling the
				// production parser or duplicating its comparison branches.
				versions = append(versions, version{
					text: fmt.Sprintf("%d.%d", major, minor),
					rank: major*radix + minor,
				})
			}
			for _, major := range boundaries {
				for _, minor := range boundaries {
					add(major, minor)
				}
			}
			rng := rand.New(rand.NewSource(seed))
			for i := 0; i < 32; i++ {
				add(rng.Intn(radix), rng.Intn(radix))
			}

			// Ordered pairs include equality and both directions across
			// 9/10 and 99/100, for both majors and minors. Crossing a
			// major boundary must dominate any opposite minor ordering.
			for _, available := range versions {
				for _, required := range versions {
					want := available.rank >= required.rank
					if got := cudaVersionCompatible(available.text, required.text); got != want {
						t.Fatalf("seed=%d available=%q (rank %d) required=%q (rank %d): got %v, want %v",
							seed, available.text, available.rank, required.text, required.rank, got, want)
					}
				}
			}
		})
	}
}
