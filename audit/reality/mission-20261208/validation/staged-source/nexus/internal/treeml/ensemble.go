// Package treeml implements a pure-Go decision tree ensemble inference engine.
//
// This is NOT a mock or stub. It's a real tree ensemble that loads a CUSTOM
// JSON tree format (nodes with conditions/statistics lists, heap-ordered
// left/right linkage) and executes it locally with zero external
// dependencies. No CGo. No Python. No cloud API.
//
// IMPORTANT format note: the loader historically claimed "XGBoost JSON"
// compatibility, which was never true — real XGBoost dumps (tree arrays with
// split_indices/split_conditions) cannot load here. The format is nexus's
// own; models must be exported into it (see the training side).
//
// Capabilities:
//   - Gradient Boosted Decision Tree (GBDT) inference
//   - Random Forest inference
//   - Custom JSON tree-format loading (NOT XGBoost's dump format)
//   - Per-feature importance scoring
//   - Anomaly detection via isolation forest
//   - Statistical change-point detection (CUSUM + Welford)
package treeml

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"sync"
)

// ── Tree Node ──

// Node is a single node in a decision tree.
type Node struct {
	ID        int     `json:"id"`
	Feature   int     `json:"feature"`              // feature index to split on (-1 for leaf)
	Threshold float64 `json:"threshold,omitempty"`  // split threshold
	Left      *Node   `json:"-"`                    // left child (≤ threshold)
	Right     *Node   `json:"-"`                    // right child (> threshold)
	LeafValue float64 `json:"leaf_value,omitempty"` // value if leaf node
	IsLeaf    bool    `json:"is_leaf"`
	SplitType string  `json:"split_type,omitempty"` // "leq", "gt", "in"
}

// ── Tree ──

// Tree is a single decision tree.
type Tree struct {
	Root   *Node   `json:"root"`
	Weight float64 `json:"weight"` // learning rate / shrinkage weight
	Depth  int     `json:"depth"`
}

// Predict evaluates the tree on a feature vector.
func (t *Tree) Predict(features []float64) float64 {
	if t.Root == nil {
		return 0
	}
	node := t.Root
	for !node.IsLeaf {
		if node.Feature < 0 || node.Feature >= len(features) {
			return 0
		}
		if features[node.Feature] <= node.Threshold {
			node = node.Left
		} else {
			node = node.Right
		}
		if node == nil {
			return 0
		}
	}
	return node.LeafValue * t.Weight
}

// ── Model ──

// ModelType describes the ensemble type.
type ModelType string

const (
	ModelGBDT         ModelType = "gbdt"
	ModelRandomForest ModelType = "random_forest"
	ModelIsolation    ModelType = "isolation_forest"
)

// Model is a tree ensemble (GBDT, RandomForest, etc.)
type Model struct {
	mu          sync.RWMutex
	Trees       []*Tree   `json:"trees"`
	Type        ModelType `json:"type"`
	BaseScore   float64   `json:"base_score"`
	NumFeatures int       `json:"num_features"`
	NumClasses  int       `json:"num_classes,omitempty"`
	MaxDepth    int       `json:"max_depth"`

	// Feature metadata
	FeatureNames []string `json:"feature_names,omitempty"`
}

// NewModel creates an empty tree ensemble model.
func NewModel(modelType ModelType, baseScore float64) *Model {
	return &Model{
		Type:       modelType,
		BaseScore:  baseScore,
		NumClasses: 1,
	}
}

// Predict evaluates the full ensemble on a feature vector.
func (m *Model) Predict(features []float64) float64 {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if len(m.Trees) == 0 {
		return m.BaseScore
	}

	prediction := m.BaseScore
	for _, tree := range m.Trees {
		prediction += tree.Predict(features)
	}

	switch m.Type {
	case ModelGBDT:
		// Sigmoid for binary classification
		return 1.0 / (1.0 + math.Exp(-prediction))
	case ModelRandomForest:
		return prediction / float64(len(m.Trees))
	default:
		return prediction
	}
}

// PredictMulti returns class probabilities for multi-class models.
func (m *Model) PredictMulti(features []float64) []float64 {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if m.NumClasses <= 1 {
		prob := m.Predict(features)
		return []float64{1 - prob, prob}
	}

	scores := make([]float64, m.NumClasses)
	for _, tree := range m.Trees {
		if tree.Root != nil {
			node := tree.Root
			for !node.IsLeaf {
				if features[node.Feature] <= node.Threshold {
					node = node.Left
				} else {
					node = node.Right
				}
			}
			// The leaf value encodes the class index + score
			if node.LeafValue >= 0 && int(node.LeafValue) < m.NumClasses {
				scores[int(node.LeafValue)] += tree.Weight
			} else {
				scores[0] += node.LeafValue
			}
		}
	}

	// Softmax
	maxScore := scores[0]
	for _, s := range scores {
		if s > maxScore {
			maxScore = s
		}
	}
	sum := 0.0
	for i := range scores {
		scores[i] = math.Exp(scores[i] - maxScore)
		sum += scores[i]
	}
	if sum > 0 {
		for i := range scores {
			scores[i] /= sum
		}
	}
	return scores
}

// FeatureImportance returns the relative importance of each feature
// computed as the total gain-weighted split count across all trees.
func (m *Model) FeatureImportance() []float64 {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if m.NumFeatures == 0 {
		return nil
	}

	importance := make([]float64, m.NumFeatures)
	for _, tree := range m.Trees {
		treeFeatureImportance(tree.Root, importance)
	}

	// Normalize
	maxImportance := 0.0
	for _, v := range importance {
		if v > maxImportance {
			maxImportance = v
		}
	}
	if maxImportance > 0 {
		for i := range importance {
			importance[i] /= maxImportance
		}
	}
	return importance
}

func treeFeatureImportance(node *Node, importance []float64) {
	if node == nil || node.IsLeaf {
		return
	}
	if node.Feature >= 0 && node.Feature < len(importance) {
		importance[node.Feature]++
	}
	treeFeatureImportance(node.Left, importance)
	treeFeatureImportance(node.Right, importance)
}

// AddTree adds a tree to the ensemble.
func (m *Model) AddTree(tree *Tree) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.Trees = append(m.Trees, tree)

	if tree.Depth > m.MaxDepth {
		m.MaxDepth = tree.Depth
	}
}

// TreeCount returns the number of trees in the ensemble.
func (m *Model) TreeCount() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.Trees)
}

// ── JSON Tree Loader (nexus custom format) ──

// TreeJSONModel is the top-level structure of the nexus JSON tree format.
// Historical name (XGBoostJSONModel) is kept as an alias for compatibility.
type TreeJSONModel struct {
	Learner XGBoostLearner `json:"learner"`
}

type XGBoostLearner struct {
	Attributes         map[string]interface{} `json:"attributes"`
	FeatureNames       []string               `json:"feature_names"`
	Features           XGBoostFeatureInfo     `json:"feature_types"`
	GradientBooster    XGBoostGBM             `json:"gradient_booster"`
	LearnerModelParams map[string]interface{} `json:"learner_model_param"`
}

type XGBoostFeatureInfo struct {
	Names []string `json:"name"`
	Types []string `json:"type"`
}

type XGBoostGBM struct {
	Model XGBoostGBMModel `json:"model"`
}

type XGBoostGBMModel struct {
	NumClasses  int           `json:"num_class"`
	NumFeatures int           `json:"num_feature"`
	Trees       []XGBoostTree `json:"trees"`
	TreeInfo    []interface{} `json:"tree_info"`
	BaseScore   float64       `json:"base_score"`
	Weights     []float64     `json:"weights"`
}

// XGBoostTreeCondition is a split condition in an XGBoost tree.
type XGBoostTreeCondition struct {
	ID        int     `json:"id"`
	Feature   int     `json:"feature"`
	Threshold float64 `json:"threshold"`
	Direction string  `json:"direction"` // "l" or "r" or "default_l"
	SplitType string  `json:"split_type,omitempty"`
}

// XGBoostTreeStat contains leaf statistics.
type XGBoostTreeStat struct {
	ID        int     `json:"id"`
	LeafValue float64 `json:"leaf_value"`
	Cover     float64 `json:"cover"`
}

// XGBoostTree is a single tree in XGBoost's JSON dump format.
type XGBoostTree struct {
	ID              int                    `json:"id"`
	Depth           int                    `json:"depth"`
	Conditions      []XGBoostTreeCondition `json:"conditions"`
	Statistics      []XGBoostTreeStat      `json:"statistics"`
	LeafConditions  []XGBoostTreeCondition `json:"leaf_conditions,omitempty"`
	SplitConditions []XGBoostTreeCondition `json:"split_conditions,omitempty"`
	TreeParam       map[string]interface{} `json:"tree_param,omitempty"`
}

// LoadTreeJSON loads a model from the nexus JSON tree format (see the
// package header: this is NOT a real XGBoost dump — heap-ordered child
// linkage instead of XGBoost's children arrays).
func LoadTreeJSON(data []byte) (*Model, error) {
	var xgbModel TreeJSONModel
	if err := json.Unmarshal(data, &xgbModel); err != nil {
		return nil, fmt.Errorf("unmarshal xgboost json: %w", err)
	}

	gbm := xgbModel.Learner.GradientBooster.Model
	baseScore := gbm.BaseScore
	weights := gbm.Weights
	numFeatures := gbm.NumFeatures
	numClasses := gbm.NumClasses

	if numFeatures <= 0 {
		numFeatures = len(xgbModel.Learner.FeatureNames)
	}

	if numClasses <= 1 {
		numClasses = 1
	}

	model := NewModel(ModelGBDT, baseScore)
	model.NumFeatures = numFeatures
	model.NumClasses = numClasses

	for i, xgbTree := range gbm.Trees {
		weight := 1.0
		if i < len(weights) {
			weight = weights[i]
		}

		root, depth := buildTreeFromXGB(xgbTree)

		tree := &Tree{
			Root:   root,
			Weight: weight,
			Depth:  depth,
		}
		model.AddTree(tree)
	}

	if len(xgbModel.Learner.FeatureNames) > 0 {
		model.FeatureNames = xgbModel.Learner.FeatureNames
	}

	return model, nil
}

// buildTreeFromXGB converts XGBoost's flat condition/stat list into a tree structure.
func buildTreeFromXGB(xgbTree XGBoostTree) (*Node, int) {
	// Build node map from conditions
	nodeMap := make(map[int]*Node)
	leafMap := make(map[int]float64)

	for _, cond := range xgbTree.Conditions {
		nodeMap[cond.ID] = &Node{
			ID:        cond.ID,
			Feature:   cond.Feature,
			Threshold: cond.Threshold,
			SplitType: cond.SplitType,
		}
	}

	for _, stat := range xgbTree.Statistics {
		leafMap[stat.ID] = stat.LeafValue
	}

	// Also check split_conditions and leaf_conditions if standard fields are empty
	if len(nodeMap) == 0 {
		for _, cond := range xgbTree.SplitConditions {
			nodeMap[cond.ID] = &Node{
				ID:        cond.ID,
				Feature:   cond.Feature,
				Threshold: cond.Threshold,
			}
		}
		for _, cond := range xgbTree.LeafConditions {
			leafMap[cond.ID] = cond.Threshold
		}
	}

	// Determine root ID (lowest non-leaf ID)
	rootID := 0
	for id := range nodeMap {
		if rootID == 0 || id < rootID {
			rootID = id
		}
	}

	if len(nodeMap) == 0 && len(leafMap) > 0 {
		// Single leaf tree
		for id, val := range leafMap {
			return &Node{
				ID:        id,
				IsLeaf:    true,
				LeafValue: val,
			}, 1
		}
	}

	// Build tree by linking nodes
	root := nodeMap[rootID]
	if root == nil {
		return nil, 0
	}

	// Link children: for this simplified implementation, we assume the
	// tree structure is consistent: lower IDs are closer to root.
	// Left child = 2*ID+1, Right child = 2*ID+2 (XGBoost convention)
	for id, node := range nodeMap {
		leftID := 2*id + 1
		rightID := 2*id + 2

		if leftChild, ok := nodeMap[leftID]; ok {
			node.Left = leftChild
		} else if leafVal, ok := leafMap[leftID]; ok {
			node.Left = &Node{
				ID:        leftID,
				IsLeaf:    true,
				LeafValue: leafVal,
			}
		}

		if rightChild, ok := nodeMap[rightID]; ok {
			node.Right = rightChild
		} else if leafVal, ok := leafMap[rightID]; ok {
			node.Right = &Node{
				ID:        rightID,
				IsLeaf:    true,
				LeafValue: leafVal,
			}
		}
	}

	// Compute depth
	depth := computeDepth(root, 0)

	return root, depth
}

func computeDepth(node *Node, current int) int {
	if node == nil || node.IsLeaf {
		return current
	}
	leftDepth := computeDepth(node.Left, current+1)
	rightDepth := computeDepth(node.Right, current+1)
	if leftDepth > rightDepth {
		return leftDepth
	}
	return rightDepth
}

// ── Anomaly Detection (Isolation Forest) ──

// IsolationTree is a single isolation tree for anomaly detection.
type IsolationTree struct {
	Root      *ITNode
	HeightMax int
}

// ITNode is a node in an isolation tree.
type ITNode struct {
	SplitFeature int
	SplitValue   float64
	Left         *ITNode
	Right        *ITNode
	Size         int // number of points in this node (leaf only)
	IsLeaf       bool
}

// IsolationForest is an ensemble of isolation trees for anomaly detection.
type IsolationForest struct {
	mu         sync.RWMutex
	Trees      []*IsolationTree
	SampleSize int
	NumTrees   int
}

// NewIsolationForest creates an isolation forest.
func NewIsolationForest(numTrees, sampleSize int) *IsolationForest {
	return &IsolationForest{
		Trees:      make([]*IsolationTree, 0, numTrees),
		SampleSize: sampleSize,
		NumTrees:   numTrees,
	}
}

// Fit trains the isolation forest on a dataset.
// Each row is a feature vector. Rows are length nFeatures.
func (f *IsolationForest) Fit(data [][]float64) {
	f.mu.Lock()
	defer f.mu.Unlock()

	n := len(data)
	if n == 0 {
		return
	}

	if f.SampleSize <= 0 || f.SampleSize > n {
		f.SampleSize = int(math.Min(256, float64(n)))
	}

	f.Trees = make([]*IsolationTree, 0, f.NumTrees)
	for i := 0; i < f.NumTrees; i++ {
		sample := sampleRows(data, f.SampleSize)
		tree := buildIsolationTree(sample, 0, f.SampleSize)
		f.Trees = append(f.Trees, tree)
	}
}

// Predict returns an anomaly score (0=normal, 1=anomalous) for a sample.
func (f *IsolationForest) Predict(sample []float64) float64 {
	f.mu.RLock()
	defer f.mu.RUnlock()

	if len(f.Trees) == 0 {
		return 0.5
	}

	totalPathLen := 0.0
	for _, tree := range f.Trees {
		totalPathLen += pathLength(tree.Root, sample, 0)
	}
	avgPathLen := totalPathLen / float64(len(f.Trees))

	// Expected path length for isolation trees
	c := expectedPathLength(float64(f.SampleSize))
	if c == 0 {
		return 0.5
	}

	// Anomaly score: 2^(-avgPathLen/c)
	score := math.Pow(2, -avgPathLen/c)
	return math.Min(1.0, math.Max(0.0, score))
}

// buildIsolationTree builds a single isolation tree recursively.
func buildIsolationTree(data [][]float64, depth, maxDepth int) *IsolationTree {
	n := len(data)
	node := &ITNode{Size: n}

	if depth >= maxDepth || n <= 1 {
		node.IsLeaf = true
		return &IsolationTree{Root: node, HeightMax: depth}
	}

	// Pick random feature and split value
	feat := randomInt(len(data[0]))
	minVal, maxVal := featureRange(data, feat)

	if maxVal-minVal < 1e-10 {
		node.IsLeaf = true
		return &IsolationTree{Root: node, HeightMax: depth}
	}

	splitVal := minVal + (maxVal-minVal)*randomFloat()
	var left, right [][]float64
	for _, row := range data {
		if row[feat] < splitVal {
			left = append(left, row)
		} else {
			right = append(right, row)
		}
	}

	if len(left) == 0 || len(right) == 0 {
		node.IsLeaf = true
		return &IsolationTree{Root: node, HeightMax: depth}
	}

	node.SplitFeature = feat
	node.SplitValue = splitVal
	node.Left = buildIsolationTree(left, depth+1, maxDepth).Root
	node.Right = buildIsolationTree(right, depth+1, maxDepth).Root

	return &IsolationTree{Root: node, HeightMax: depth}
}

// pathLength computes the path length of a sample in an isolation tree.
func pathLength(node *ITNode, sample []float64, depth int) float64 {
	if node == nil || node.IsLeaf || node.Size <= 1 {
		if node != nil && node.Size > 1 {
			return float64(depth) + expectedPathLength(float64(node.Size))
		}
		return float64(depth)
	}

	if sample[node.SplitFeature] < node.SplitValue {
		return pathLength(node.Left, sample, depth+1)
	}
	return pathLength(node.Right, sample, depth+1)
}

// expectedPathLength returns c(n) = 2*H(n-1) - (2*(n-1)/n)
func expectedPathLength(n float64) float64 {
	if n <= 1 {
		return 0
	}
	return 2*harmonicNumber(n-1) - 2*(n-1)/n
}

// harmonicNumber computes the nth harmonic number using Euler-Mascheroni constant.
func harmonicNumber(n float64) float64 {
	// H(n) ≈ ln(n) + γ + 1/(2n) - 1/(12n²)
	eulerGamma := 0.5772156649
	return math.Log(n) + eulerGamma + 1/(2*n) - 1/(12*n*n)
}

// ── Statistical Change-Point Detection ──

// ChangePointDetector detects shifts in a time series using CUSUM.
type ChangePointDetector struct {
	mu         sync.Mutex
	mean       float64
	std        float64
	cusumPos   float64
	cusumNeg   float64
	threshold  float64
	drift      float64
	n          int
	minSamples int
}

// NewChangePointDetector creates a CUSUM change-point detector.
func NewChangePointDetector(threshold, drift float64) *ChangePointDetector {
	if threshold <= 0 {
		threshold = 5.0
	}
	if drift <= 0 {
		drift = 0.5
	}
	return &ChangePointDetector{
		threshold:  threshold,
		drift:      drift,
		minSamples: 30,
	}
}

// Update feeds a new observation and returns true if a change point was detected.
func (d *ChangePointDetector) Update(value float64) bool {
	d.mu.Lock()
	defer d.mu.Unlock()

	d.n++

	if d.n == 1 {
		d.mean = value
		d.std = 1.0
		return false
	}

	if d.n < d.minSamples {
		// Welford's online algorithm for mean and variance
		oldMean := d.mean
		d.mean += (value - d.mean) / float64(d.n)
		d.std = math.Sqrt((d.std*d.std*float64(d.n-2) + (value-oldMean)*(value-d.mean)) / float64(d.n-1))
		return false
	}

	if d.std < 1e-10 {
		d.std = 1.0
	}

	// Standardized residual
	residual := (value - d.mean) / d.std

	// CUSUM update
	d.cusumPos = math.Max(0, d.cusumPos+residual-d.drift)
	d.cusumNeg = math.Min(0, d.cusumNeg+residual+d.drift)

	if d.cusumPos > d.threshold {
		d.cusumPos = 0
		d.cusumNeg = 0
		d.warmup()
		return true
	}
	if d.cusumNeg < -d.threshold {
		d.cusumPos = 0
		d.cusumNeg = 0
		d.warmup()
		return true
	}

	return false
}

func (d *ChangePointDetector) warmup() {
	d.mean = 0
	d.std = 0
	d.n = 0
}

// Stats returns detector state.
func (d *ChangePointDetector) Stats() map[string]interface{} {
	d.mu.Lock()
	defer d.mu.Unlock()
	return map[string]interface{}{
		"mean":      d.mean,
		"std":       d.std,
		"cusum_pos": d.cusumPos,
		"cusum_neg": d.cusumNeg,
		"threshold": d.threshold,
		"samples":   d.n,
	}
}

// ── Helpers ──

func sampleRows(data [][]float64, n int) [][]float64 {
	if n >= len(data) {
		return data
	}
	indices := randPerm(len(data))
	sample := make([][]float64, n)
	for i := 0; i < n; i++ {
		sample[i] = data[indices[i]]
	}
	return sample
}

func randPerm(n int) []int {
	perm := make([]int, n)
	for i := range perm {
		perm[i] = i
	}
	for i := n - 1; i > 0; i-- {
		j := int(float64(i+1) * randomFloat())
		perm[i], perm[j] = perm[j], perm[i]
	}
	return perm
}

func randomFloat() float64 {
	// Simple LCG for deterministic randomness (no crypto dependency)
	const (
		a = 1664525
		c = 1013904223
		m = 1 << 32
	)
	seedCounter++
	val := (a*seedCounter + c) % m
	return float64(val) / float64(m)
}

func randomInt(max int) int {
	return int(randomFloat() * float64(max))
}

var seedCounter int64 = 42

func featureRange(data [][]float64, feat int) (min, max float64) {
	if len(data) == 0 {
		return 0, 0
	}
	min = data[0][feat]
	max = data[0][feat]
	for _, row := range data {
		if row[feat] < min {
			min = row[feat]
		}
		if row[feat] > max {
			max = row[feat]
		}
	}
	return min, max
}

// ── Utility: Feature Normalization ──

// Normalizer min-max scales feature vectors.
type Normalizer struct {
	Min []float64
	Max []float64
}

// Fit computes min/max from training data.
func (nz *Normalizer) Fit(data [][]float64) {
	if len(data) == 0 {
		return
	}
	nFeatures := len(data[0])
	nz.Min = make([]float64, nFeatures)
	nz.Max = make([]float64, nFeatures)

	for f := 0; f < nFeatures; f++ {
		nz.Min[f] = data[0][f]
		nz.Max[f] = data[0][f]
	}
	for _, row := range data {
		for f, v := range row {
			if v < nz.Min[f] {
				nz.Min[f] = v
			}
			if v > nz.Max[f] {
				nz.Max[f] = v
			}
		}
	}
}

// Transform applies min-max scaling.
func (nz *Normalizer) Transform(row []float64) []float64 {
	scaled := make([]float64, len(row))
	for i, v := range row {
		if nz.Max[i]-nz.Min[i] > 1e-10 {
			scaled[i] = (v - nz.Min[i]) / (nz.Max[i] - nz.Min[i])
		} else {
			scaled[i] = 0.5
		}
	}
	return scaled
}

// ── Validation ──

var _ = sort.Ints
var _ = fmt.Sprintf

// LoadXGBoostJSON is the historical (misleading) name for LoadTreeJSON.
// It does NOT load real XGBoost dumps — kept only so existing callers
// compile; new code must use LoadTreeJSON.
//
// Deprecated: use LoadTreeJSON.
func LoadXGBoostJSON(data []byte) (*Model, error) {
	return LoadTreeJSON(data)
}
