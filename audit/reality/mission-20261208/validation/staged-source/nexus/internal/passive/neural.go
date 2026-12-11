// Package passive — Neural bandwidth predictor.
//
// TinyMLP: a 2-layer neural network trained online via SGD.
// Architecture:
//
//	input (N features) → hidden (H units, ReLU) → output (1 unit, linear)
//
// This is REAL neural network prediction, not heuristic or linear regression.
// Total parameters: H*(N+2)+1  (e.g., 5→8→1 = 57 params).
// Trained online after every bandwidth observation with gradient descent.
package passive

import (
	"encoding/json"
	"fmt"
	"math"
	"math/rand"
)

// FeatureConfig defines the neural network architecture.
const (
	// NNInputDim is the number of features for prediction:
	//   [0] = last throughput (normalized)
	//   [1] = EWMA throughput (normalized)
	//   [2] = throughput change vs prior sample
	//   [3] = hours since last observation
	//   [4] = success rate (0-1)
	NNInputDim  = 5
	NNHiddenDim = 12
	NNOutputDim = 1

	// Learning rate bounds for meta-optimization.
	NNMinLR = 0.0001
	NNMaxLR = 0.1

	// InitWeightStd controls random initialization scale.
	InitWeightStd = 0.1
)

// NeuralNet is a 2-layer feedforward network trained online via SGD.
// Thread-safe if each cell has its own instance (per-cell architecture).
type NeuralNet struct {
	InputDim  int     `json:"input_dim"`
	HiddenDim int     `json:"hidden_dim"`
	W1        []float64 `json:"w1"` // input→hidden weights, size: InputDim * HiddenDim
	B1        []float64 `json:"b1"` // hidden bias, size: HiddenDim
	W2        []float64 `json:"w2"` // hidden→output weights, size: HiddenDim
	B2        float64   `json:"b2"` // output bias

	// Training state
	LearningRate  float64 `json:"learning_rate"`  // per-net meta-learned LR
	TrainCount    int     `json:"train_count"`
	TotalLoss     float64 `json:"total_loss"`     // cumulative MSE for tracking
	BestLoss      float64 `json:"best_loss"`      // best MSE seen

	// Internal caches (not serialized, rebuilt on Predict)
	lastInput  []float64
	lastHidden []float64
	lastOutput float64
}

// NewNeuralNet creates a new 2-layer MLP with random initialization.
func NewNeuralNet(inputDim, hiddenDim int) *NeuralNet {
	n := &NeuralNet{
		InputDim:     inputDim,
		HiddenDim:    hiddenDim,
		W1:           make([]float64, inputDim*hiddenDim),
		B1:           make([]float64, hiddenDim),
		W2:           make([]float64, hiddenDim),
		LearningRate: 0.01,
	}
	// Xavier-like initialization
	std := math.Sqrt(2.0 / float64(inputDim+hiddenDim))
	for i := range n.W1 {
		n.W1[i] = rand.NormFloat64() * std
	}
	for i := range n.B1 {
		n.B1[i] = rand.NormFloat64() * 0.01
	}
	for i := range n.W2 {
		n.W2[i] = rand.NormFloat64() * math.Sqrt(2.0/float64(hiddenDim+1))
	}
	return n
}

// Predict runs a forward pass: input → hidden (ReLU) → output.
func (n *NeuralNet) Predict(input []float64) float64 {
	if len(input) < n.InputDim {
		return 0
	}
	// Ensure caches
	if n.lastHidden == nil || len(n.lastHidden) != n.HiddenDim {
		n.lastHidden = make([]float64, n.HiddenDim)
	}
	n.lastInput = input

	// Hidden: h_j = ReLU(Σ W1[i,j] * input[i] + b1[j])
	for j := 0; j < n.HiddenDim; j++ {
		sum := n.B1[j]
		for i := 0; i < n.InputDim; i++ {
			sum += n.W1[j*n.InputDim+i] * input[i]
		}
		if sum < 0 {
			sum = 0 // ReLU
		}
		n.lastHidden[j] = sum
	}

	// Output: y = Σ W2[j] * h_j + b2
	output := n.B2
	for j := 0; j < n.HiddenDim; j++ {
		output += n.W2[j] * n.lastHidden[j]
	}
	n.lastOutput = output
	return output
}

// Train performs one SGD step on a single (input, target) pair.
// Returns MSE loss before the update.
func (n *NeuralNet) Train(input []float64, target float64) float64 {
	if len(input) < n.InputDim {
		return 0
	}

	// Forward pass (cached in Predict)
	pred := n.Predict(input)

	// MSE loss: L = 0.5 * (pred - target)^2
	err := pred - target
	loss := 0.5 * err * err
	n.TotalLoss += loss
	n.TrainCount++

	// Track best loss
	if n.TrainCount == 1 || loss < n.BestLoss {
		n.BestLoss = loss
	}

	// Gradient: dL/doutput = pred - target
	dOut := err

	lr := math.Max(NNMinLR, math.Min(NNMaxLR, n.LearningRate))

	// Output layer gradients:
	// dL/dW2[j] = dL/doutput * h_j
	// dL/db2 = dL/doutput
	for j := 0; j < n.HiddenDim; j++ {
		gradW2 := dOut * n.lastHidden[j]
		n.W2[j] -= lr * gradW2
	}
	n.B2 -= lr * dOut

	// Hidden layer backprop (through ReLU):
	// dL/dh_j = dL/doutput * W2[j]
	// dL/dW1[j,i] = dL/dh_j * input[i]  (if h_j > 0, else 0)
	for j := 0; j < n.HiddenDim; j++ {
		// Backprop through ReLU: gradient = 0 if neuron was inactive
		dHidden := dOut * n.W2[j]
		if n.lastHidden[j] <= 0 {
			dHidden = 0
		}
		// Input→hidden weight gradients
		for i := 0; i < n.InputDim; i++ {
			gradW1 := dHidden * n.lastInput[i]
			n.W1[j*n.InputDim+i] -= lr * gradW1
		}
		// Hidden bias gradient
		n.B1[j] -= lr * dHidden
	}

	return loss
}

// MetaUpdate adjusts the learning rate based on loss trajectory.
// If loss is increasing, reduce LR (conservative).
// If loss is decreasing and stable, increase LR slightly (speed up).
func (n *NeuralNet) MetaUpdate() {
	if n.TrainCount < 10 {
		return
	}
	avgLoss := n.TotalLoss / float64(n.TrainCount)
	if avgLoss > 0.5 {
		// High average loss → reduce learning rate to stabilize
		n.LearningRate *= 0.95
	} else if avgLoss < 0.05 && n.TrainCount > 50 {
		// Consistently low loss → increase learning rate slightly
		n.LearningRate *= 1.02
	}
	// Clamp
	if n.LearningRate < NNMinLR {
		n.LearningRate = NNMinLR
	}
	if n.LearningRate > NNMaxLR {
		n.LearningRate = NNMaxLR
	}
}

// Serialize returns all weights as a flat slice for federated exchange.
func (n *NeuralNet) Serialize() []float64 {
	total := len(n.W1) + len(n.B1) + len(n.W2) + 1
	out := make([]float64, total+3) // +3 for metadata
	out[0] = float64(n.InputDim)
	out[1] = float64(n.HiddenDim)
	out[2] = n.LearningRate
	idx := 3
	copy(out[idx:], n.W1)
	idx += len(n.W1)
	copy(out[idx:], n.B1)
	idx += len(n.B1)
	copy(out[idx:], n.W2)
	idx += len(n.W2)
	out[idx] = n.B2
	return out
}

// Deserialize restores weights from a flat slice.
func (n *NeuralNet) Deserialize(data []float64) error {
	if len(data) < 3 {
		return fmt.Errorf("neural: data too short (%d)", len(data))
	}
	inputDim := int(data[0])
	hiddenDim := int(data[1])
	if inputDim != n.InputDim || hiddenDim != n.HiddenDim {
		return fmt.Errorf("neural: architecture mismatch (got %dx%d, have %dx%d)",
			inputDim, hiddenDim, n.InputDim, n.HiddenDim)
	}
	n.LearningRate = data[2]
	idx := 3
	if len(data) < idx+len(n.W1)+len(n.B1)+len(n.W2)+1 {
		return fmt.Errorf("neural: data too short for weights (%d need %d)",
			len(data), idx+len(n.W1)+len(n.B1)+len(n.W2)+1)
	}
	copy(n.W1, data[idx:])
	idx += len(n.W1)
	copy(n.B1, data[idx:])
	idx += len(n.B1)
	copy(n.W2, data[idx:])
	idx += len(n.W2)
	n.B2 = data[idx]
	return nil
}

// Clone returns a deep copy of the neural network.
func (n *NeuralNet) Clone() *NeuralNet {
	c := &NeuralNet{
		InputDim:     n.InputDim,
		HiddenDim:    n.HiddenDim,
		W1:           make([]float64, len(n.W1)),
		B1:           make([]float64, len(n.B1)),
		W2:           make([]float64, len(n.W2)),
		B2:           n.B2,
		LearningRate: n.LearningRate,
		TrainCount:   n.TrainCount,
		TotalLoss:    n.TotalLoss,
		BestLoss:     n.BestLoss,
	}
	copy(c.W1, n.W1)
	copy(c.B1, n.B1)
	copy(c.W2, n.W2)
	return c
}

// ---- Feature Engineering ----

// buildFeatures constructs the 5 features for neural prediction from raw stats.
func buildFeatures(lastThroughput, ewmaThroughput float64, samples int, lastSeenAge float64, successRate float64) []float64 {
	// Normalize all features to ~[-1, 1] range for stable gradient descent
	// [0] = last throughput (normalized to [0,1] — expected max ~1000 MB/s)
	normLast := math.Max(0, math.Min(1, lastThroughput/1000.0))

	// [1] = EWMA throughput (same normalization)
	normEWMA := math.Max(0, math.Min(1, ewmaThroughput/1000.0))

	// [2] = throughput change (derivative signal, [-1,1])
	delta := normLast - normEWMA

	// [3] = hours since last observation (capped at 24h, normalized to [0,1])
	hoursSince := math.Max(0, math.Min(24, lastSeenAge/3600.0)) / 24.0

	// [4] = success rate (already [0,1])
	if math.IsNaN(successRate) || successRate < 0 {
		successRate = 0
	}
	if successRate > 1 {
		successRate = 1
	}

	return []float64{normLast, normEWMA, delta, hoursSince, successRate}
}

// ---- Serialization for Federated Exchange ----

// NeuralSnapshot contains the full state of a cell's neural predictor
// for exchange with peers.
type NeuralSnapshot struct {
	NodeID        string    `json:"node_id"`
	Weights       []float64 `json:"weights"`        // flat weight vector
	TrainCount    int       `json:"train_count"`
	AverageLoss   float64   `json:"average_loss"`
	LearningRate  float64   `json:"learning_rate"`
}

// MarshalJSON serializes the neural net for federated exchange.
func (n *NeuralNet) MarshalJSON() ([]byte, error) {
	snap := map[string]interface{}{
		"input_dim":     n.InputDim,
		"hidden_dim":    n.HiddenDim,
		"weights":       n.Serialize(),
		"train_count":   n.TrainCount,
		"total_loss":    n.TotalLoss,
		"best_loss":     n.BestLoss,
		"learning_rate": n.LearningRate,
	}
	return json.Marshal(snap)
}

// UnmarshalJSON deserializes the neural net from federated exchange data.
func (n *NeuralNet) UnmarshalJSON(data []byte) error {
	var raw map[string]interface{}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	inputDim, _ := raw["input_dim"].(float64)
	hiddenDim, _ := raw["hidden_dim"].(float64)
	n.InputDim = int(inputDim)
	n.HiddenDim = int(hiddenDim)

	// Re-allocate weights if needed
	if len(n.W1) != n.InputDim*n.HiddenDim {
		n.W1 = make([]float64, n.InputDim*n.HiddenDim)
	}
	if len(n.B1) != n.HiddenDim {
		n.B1 = make([]float64, n.HiddenDim)
	}
	if len(n.W2) != n.HiddenDim {
		n.W2 = make([]float64, n.HiddenDim)
	}

	weights, _ := raw["weights"].([]interface{})
	w := make([]float64, len(weights))
	for i, v := range weights {
		w[i], _ = v.(float64)
	}
	if err := n.Deserialize(w); err != nil {
		return err
	}
	n.TrainCount, _ = raw["train_count"].(int)
	n.TotalLoss, _ = raw["total_loss"].(float64)
	n.BestLoss, _ = raw["best_loss"].(float64)
	lr, _ := raw["learning_rate"].(float64)
	if lr > 0 {
		n.LearningRate = lr
	}
	return nil
}
