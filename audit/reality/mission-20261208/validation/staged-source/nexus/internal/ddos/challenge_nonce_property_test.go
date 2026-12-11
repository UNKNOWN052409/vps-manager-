package ddos

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math/big"
	"math/rand"
	"testing"
	"time"
)

// TestChallengeGateOutstandingNonceProperty checks the nonce against an
// independent integer threshold. Every attempt has a newly issued, unexpired
// challenge, so rejection cannot be evidence from a consumed challenge.
func TestChallengeGateOutstandingNonceProperty(t *testing.T) {
	const samplesPerSeed = 64
	for _, seed := range []int64{1, 9, 10, 0x5a17} {
		t.Run(fmt.Sprintf("seed_%d", seed), func(t *testing.T) {
			rng := rand.New(rand.NewSource(seed))
			valid, invalid := 0, 0
			for sample := 0; sample < samplesPerSeed; sample++ {
				var prefixBytes [8]byte
				for i := range prefixBytes {
					prefixBytes[i] = byte(rng.Intn(256))
				}
				prefix := hex.EncodeToString(prefixBytes[:])
				nonceBytes := make([]byte, sample%33)
				for i := range nonceBytes {
					nonceBytes[i] = byte(rng.Intn(256))
				}
				nonce := hex.EncodeToString(nonceBytes)
				// VerifyChallenge hashes raw text; nonceHex is not a syntax
				// validator. These strings use the same work predicate.
				switch sample {
				case 0:
					nonce = ""
				case 1:
					nonce = "0"
				case 2:
					nonce = "not-hex"
				case 3:
					nonce = "\x00"
				case 4:
					nonce = "π"
				}

				digest := sha256.Sum256([]byte(prefix + nonce))
				value := new(big.Int).SetBytes(digest[:])
				leadingZeros := sha256.Size*8 - value.BitLen()
				difficulties := []int{1, 2, 3, 4, 7, 8, 9, 15, 16, 17, 31, 32, 63, 64, 127, 128, 255, 256, 257}
				if leadingZeros > 0 {
					// Exercise the exact success/failure boundary without
					// searching for a nonce at any chosen difficulty.
					difficulties = append(difficulties, leadingZeros, leadingZeros+1)
				}
				for _, difficulty := range difficulties {
					// SHA256 has 256 bits. For a positive difficulty d <= 256,
					// valid work means the unsigned digest is < 2^(256-d).
					want := false
					if difficulty <= sha256.Size*8 {
						threshold := new(big.Int).Lsh(big.NewInt(1), uint(sha256.Size*8-difficulty))
						want = value.Cmp(threshold) < 0
					}

					gate := NewChallengeGate(difficulty, time.Hour)
					const ip = "192.0.2.1"
					challenge := gate.IssueChallenge(ip)
					if challenge == nil {
						t.Fatal("IssueChallenge returned nil")
					}
					// Keep issuance and live challenge bookkeeping real, but
					// replace its random prefix with this reproducible input.
					gate.mu.Lock()
					challenge.Prefix = prefix
					outstanding := gate.challenges[ip] == challenge
					gate.mu.Unlock()
					if !outstanding || challenge.Difficulty != difficulty || !time.Now().Before(challenge.ExpiresAt) {
						t.Fatalf("seed=%d sample=%d difficulty=%d: challenge is not outstanding and live", seed, sample, difficulty)
					}

					if got := gate.VerifyChallenge(ip, nonce); got != want {
						t.Fatalf("seed=%d sample=%d prefix=%q nonce=%q difficulty=%d SHA256=%x: got %v, want %v",
							seed, sample, prefix, nonce, difficulty, digest, got, want)
					}
					if want {
						valid++
					} else {
						invalid++
					}
				}
			}
			if valid == 0 || invalid == 0 {
				t.Fatalf("seed=%d: corpus must contain both outcomes, got %d valid and %d invalid", seed, valid, invalid)
			}
		})
	}
}
