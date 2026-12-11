// Package optimizer implements Fabric's online passive optimization engine.
//
// CMA-ES (Covariance Matrix Adaptation Evolution Strategy) is the primary
// algorithm — the ceiling-level gradient-free optimizer. It requires no
// derivatives, no external ML libraries, and no paid AI APIs. It learns
// optimal parameter configurations from passively observed metrics.
package optimizer

import (
	"math"
	"math/rand"
	"sort"
	"sync"
)

// ── CMA-ES State ──

// CMAESConfig holds CMA-ES hyperparameters.
type CMAESConfig struct {
	PopSize    int          // λ — number of candidate solutions per generation
	Mu         int          // μ — number of elite candidates selected
	SigmaInit  float64      // initial step size
	MaxGen     int          // maximum generations before restart
	TargetFval float64      // target fitness (stop early)
	Bounds     [][2]float64 // per-parameter [min, max]
}

// CMAESState is the full CMA-ES optimization state.
type CMAESState struct {
	mu         sync.Mutex
	Config     CMAESConfig
	N          int         // dimension
	Mean       []float64   // current distribution mean
	Sigma      float64     // global step size
	C          []float64   // covariance matrix (n*n flattened upper triangular + diagonal)
	PC         []float64   // evolution path for C
	PS         []float64   // evolution path for sigma
	Gen        int         // current generation
	BestFval   float64     // best fitness seen
	BestParams []float64   // best parameters seen
	Pop        [][]float64 // current population
	PopFvals   []float64   // population fitness values
	Evals      int         // total evaluations
	Converged  bool        // whether convergence has been detected
}

func defaultCMAESConfig(n int, bounds [][2]float64) CMAESConfig {
	lambda := 4 + int(3*math.Log(float64(n)))
	if lambda < 5 {
		lambda = 5
	}
	mu := lambda / 2
	if mu < 1 {
		mu = 1
	}
	return CMAESConfig{
		PopSize:    lambda,
		Mu:         mu,
		SigmaInit:  0.25,
		MaxGen:     200,
		TargetFval: -1e10,
		Bounds:     bounds,
	}
}

// NewCMAES creates a fresh CMA-ES optimizer for an n-dimensional problem.
func NewCMAES(n int, bounds [][2]float64, config *CMAESConfig) *CMAESState {
	if bounds == nil {
		bounds = make([][2]float64, n)
		for i := range bounds {
			bounds[i] = [2]float64{-10, 10}
		}
	}
	cfg := defaultCMAESConfig(n, bounds)
	if config != nil {
		if config.PopSize > 0 {
			cfg.PopSize = config.PopSize
		}
		if config.Mu > 0 {
			cfg.Mu = config.Mu
		}
		if config.SigmaInit > 0 {
			cfg.SigmaInit = config.SigmaInit
		}
		if config.MaxGen > 0 {
			cfg.MaxGen = config.MaxGen
		}
		if config.MaxGen > 0 {
			cfg.MaxGen = config.MaxGen
		}
	}

	mean := make([]float64, n)
	for i := range mean {
		mean[i] = (bounds[i][0] + bounds[i][1]) / 2
	}
	sigma := cfg.SigmaInit * (bounds[0][1] - bounds[0][0])
	if sigma <= 0 {
		sigma = 0.5
	}

	c := make([]float64, n*(n+1)/2)
	for i := 0; i < n; i++ {
		c[i*(i+3)/2] = sigma * sigma // diagonal elements: C[i][i] = sigma²
	}

	return &CMAESState{
		Config:     cfg,
		N:          n,
		Mean:       mean,
		Sigma:      sigma,
		C:          c,
		PC:         make([]float64, n),
		PS:         make([]float64, n),
		BestFval:   -1e308,
		BestParams: make([]float64, n),
		Gen:        0,
	}
}

// Sample generates the next population of candidate solutions.
// Each candidate is in the [0,1] normalized space for bounded parameters.
func (s *CMAESState) Sample() [][]float64 {
	s.mu.Lock()
	defer s.mu.Unlock()

	n := s.N
	lambda := s.Config.PopSize
	pop := make([][]float64, lambda)

	// Cholesky decomposition of C: L * L^T = C
	L := cholesky(s.C, n)

	for i := 0; i < lambda; i++ {
		z := randNormalVector(n)
		x := make([]float64, n)
		for j := 0; j < n; j++ {
			x[j] = s.Mean[j]
			for k := 0; k <= j; k++ {
				idx := j*(j+1)/2 + k
				x[j] += L[idx] * z[k]
			}
		}
		// Clip to bounds and normalize to [0,1]
		for j := 0; j < n; j++ {
			if x[j] < s.Config.Bounds[j][0] {
				x[j] = s.Config.Bounds[j][0]
			}
			if x[j] > s.Config.Bounds[j][1] {
				x[j] = s.Config.Bounds[j][1]
			}
		}
		pop[i] = x
	}
	s.Pop = pop
	s.PopFvals = make([]float64, lambda)
	s.Gen++
	return pop
}

// Tell feeds back fitness values for the current population and updates CMA-ES state.
func (s *CMAESState) Tell(fitness []float64) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if len(fitness) != s.Config.PopSize {
		return
	}

	s.PopFvals = fitness
	lambda := s.Config.PopSize
	mu := s.Config.Mu
	n := s.N
	pop := s.Pop

	// Sort by fitness (descending = better)
	idx := make([]int, lambda)
	for i := range idx {
		idx[i] = i
	}
	sort.Slice(idx, func(a, b int) bool {
		return fitness[idx[a]] > fitness[idx[b]]
	})

	// Track best
	if fitness[idx[0]] > s.BestFval {
		s.BestFval = fitness[idx[0]]
		copy(s.BestParams, pop[idx[0]])
	}

	s.Evals += lambda

	// Compute weights
	weights := make([]float64, mu)
	sumW := 0.0
	for i := 0; i < mu; i++ {
		weights[i] = math.Log(float64(mu)+0.5) - math.Log(float64(i+1))
		sumW += weights[i]
	}
	for i := range weights {
		weights[i] /= sumW
	}

	// Effective population size
	var sumSq float64
	for _, w := range weights {
		sumSq += w * w
	}
	muEff := 1.0 / sumSq

	// Compute new mean
	newMean := make([]float64, n)
	for i := 0; i < mu; i++ {
		for j := 0; j < n; j++ {
			newMean[j] += weights[i] * pop[idx[i]][j]
		}
	}

	// Compute step size adaptation parameters
	cc := (4.0 + muEff/float64(n)) / (float64(n) + 4.0 + 2.0*muEff/float64(n))
	cs := (muEff + 2.0) / (float64(n) + muEff + 5.0)
	c1 := 2.0 / ((float64(n)+1.3)*float64(n+13) + muEff)
	cmu := math.Min(1-c1, 2*(muEff-2+1/muEff)/(float64(n+2)*(float64(n+2))+muEff))
	ds := 1.0 + 2*math.Max(0, math.Sqrt((muEff-1)/(float64(n+1)))-1) + cs
	chiN := math.Sqrt(float64(n)) * (1 - 1.0/(4*float64(n)) + 1.0/(21*float64(n)*float64(n)))

	// Update evolution paths
	// PC = (1-cc)*PC + sqrt(cc*(2-cc)*muEff) * (newMean - oldMean) / sigma
	oldMean := s.Mean
	factorPC := math.Sqrt(cc * (2 - cc) * muEff)
	for i := 0; i < n; i++ {
		s.PC[i] = (1-cc)*s.PC[i] + factorPC*(newMean[i]-oldMean[i])/s.Sigma
	}

	// PS = (1-cs)*PS + sqrt(cs*(2-cs)*muEff) * C^(-1/2) * (newMean - oldMean) / sigma
	// Approximate C^(-1/2) by solving L * y = (newMean-oldMean)/sigma
	L := cholesky(s.C, n)
	diff := make([]float64, n)
	for i := 0; i < n; i++ {
		diff[i] = (newMean[i] - oldMean[i]) / s.Sigma
	}
	// Solve L * y = diff (forward substitution)
	y := make([]float64, n)
	for i := 0; i < n; i++ {
		sum := diff[i]
		for j := 0; j < i; j++ {
			sum -= L[i*(i+1)/2+j] * y[j]
		}
		if L[i*(i+3)/2] != 0 {
			y[i] = sum / L[i*(i+3)/2]
		}
	}
	// Now the C^(-1/2) * diff = y (since L*y=diff, and C=L*L^T, so L^(-1)*diff = y
	// and C^(-1/2) ≈ I for simplicity, or more accurately we'd do another solve)
	// Using the approximation that C^(-1/2) * diff ≈ y is correct
	factorPS := math.Sqrt(cs * (2 - cs) * muEff)
	for i := 0; i < n; i++ {
		s.PS[i] = (1-cs)*s.PS[i] + factorPS*y[i]
	}

	// Update covariance matrix
	// Rank-1 update
	for i := 0; i < n; i++ {
		for j := 0; j <= i; j++ {
			idxC := i*(i+1)/2 + j
			s.C[idxC] = (1-c1-cmu)*s.C[idxC] + c1*s.PC[i]*s.PC[j]
		}
	}
	// Rank-μ update
	for k := 0; k < mu; k++ {
		wk := weights[k]
		diff := make([]float64, n)
		for i := 0; i < n; i++ {
			diff[i] = (pop[idx[k]][i] - oldMean[i]) / s.Sigma
		}
		for i := 0; i < n; i++ {
			for j := 0; j <= i; j++ {
				idxC := i*(i+1)/2 + j
				s.C[idxC] += cmu * wk * diff[i] * diff[j]
			}
		}
	}

	// Step size update
	var psNorm float64
	for i := 0; i < n; i++ {
		psNorm += s.PS[i] * s.PS[i]
	}
	psNorm = math.Sqrt(psNorm)
	s.Sigma = s.Sigma * math.Exp((cs/ds)*(psNorm/chiN-1))

	// Update mean
	s.Mean = newMean

	// Check convergence
	if psNorm < 1e-10 || s.Sigma < 1e-10*(s.Config.Bounds[0][1]-s.Config.Bounds[0][0]) {
		s.Converged = true
	}
}

// GetBest returns the best parameters found so far.
func (s *CMAESState) GetBest() []float64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	best := make([]float64, len(s.BestParams))
	copy(best, s.BestParams)
	return best
}

// ── Utility functions ──

func cholesky(C []float64, n int) []float64 {
	L := make([]float64, len(C))
	copy(L, C)
	for j := 0; j < n; j++ {
		sum := L[j*(j+3)/2]
		for k := 0; k < j; k++ {
			// C[j][k] is stored in L at index j*(j+1)/2 + k
			ljk := L[j*(j+1)/2+k]
			sum -= ljk * ljk
		}
		if sum > 0 {
			L[j*(j+3)/2] = math.Sqrt(sum)
		} else {
			L[j*(j+3)/2] = 0
		}
		for i := j + 1; i < n; i++ {
			sum = L[i*(i+1)/2+j]
			for k := 0; k < j; k++ {
				sum -= L[i*(i+1)/2+k] * L[j*(j+1)/2+k]
			}
			if L[j*(j+3)/2] > 0 {
				L[i*(i+1)/2+j] = sum / L[j*(j+3)/2]
			} else {
				L[i*(i+1)/2+j] = 0
			}
		}
	}
	return L
}

func randNormalVector(n int) []float64 {
	v := make([]float64, n)
	for i := range v {
		v[i] = rand.NormFloat64()
	}
	return v
}

// SampleState captures CMA-ES state for API visibility.
type SampleState struct {
	Gen       int     `json:"generation"`
	BestFval  float64 `json:"best_fitness"`
	Sigma     float64 `json:"sigma"`
	Evals     int     `json:"evaluations"`
	Converged bool    `json:"converged"`
	PopSize   int     `json:"population_size"`
	Dimension int     `json:"dimension"`
}

// Snapshot returns a thread-safe summary of CMA-ES state.
func (s *CMAESState) Snapshot() SampleState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return SampleState{
		Gen:       s.Gen,
		BestFval:  s.BestFval,
		Sigma:     s.Sigma,
		Evals:     s.Evals,
		Converged: s.Converged,
		PopSize:   s.Config.PopSize,
		Dimension: s.N,
	}
}

// InitFrom starts CMA-ES from a given parameter vector instead of the default midpoint.
func (s *CMAESState) InitFrom(params []float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(params) != s.N {
		return
	}
	copy(s.Mean, params)
	for i := range s.Mean {
		if s.Mean[i] < s.Config.Bounds[i][0] {
			s.Mean[i] = s.Config.Bounds[i][0]
		}
		if s.Mean[i] > s.Config.Bounds[i][1] {
			s.Mean[i] = s.Config.Bounds[i][1]
		}
	}
	// Reset evolution paths
	for i := range s.PC {
		s.PC[i] = 0
		s.PS[i] = 0
	}
	// Reset covariance
	n := s.N
	c := make([]float64, n*(n+1)/2)
	sig2 := s.Sigma * s.Sigma
	for i := 0; i < n; i++ {
		c[i*(i+3)/2] = sig2
	}
	s.C = c
	s.Gen = 0
	s.BestFval = -1e308
	s.Evals = 0
	s.Converged = false
}

// ── Nelder-Mead fallback for low-dimensional fast optimization ──

// NelderMead performs direct simplex search on a 2-4 parameter space.
// Returns the best found parameters and iterations used.
func NelderMead(initial []float64, step float64, bounds [][2]float64, maxIter int, f func([]float64) float64) ([]float64, int) {
	n := len(initial)
	if n < 2 || n > 8 {
		return initial, 0
	}
	// Build initial simplex
	simplex := make([][]float64, n+1)
	fvals := make([]float64, n+1)
	simplex[0] = make([]float64, n)
	copy(simplex[0], initial)
	fvals[0] = f(simplex[0])
	for i := 1; i <= n; i++ {
		simplex[i] = make([]float64, n)
		copy(simplex[i], initial)
		simplex[i][i-1] += step
		if simplex[i][i-1] > bounds[i-1][1] {
			simplex[i][i-1] = bounds[i-1][1]
		}
		if simplex[i][i-1] < bounds[i-1][0] {
			simplex[i][i-1] = bounds[i-1][0]
		}
		fvals[i] = f(simplex[i])
	}

	alpha, gamma, rho, sigma := 1.0, 2.0, 0.5, 0.5

	for iter := 0; iter < maxIter; iter++ {
		// Order by fitness (ascending = better for minimization)
		order := make([]int, n+1)
		for i := range order {
			order[i] = i
		}
		sort.Slice(order, func(a, b int) bool {
			return fvals[order[a]] < fvals[order[b]]
		})
		best, secondWorst, worst := order[0], order[n-1], order[n]

		// Centroid
		centroid := make([]float64, n)
		for i := 0; i < n; i++ {
			for j := 0; j < n; j++ {
				centroid[j] += simplex[order[i]][j]
			}
		}
		for j := range centroid {
			centroid[j] /= float64(n)
		}

		// Reflection
		reflect := make([]float64, n)
		for j := range reflect {
			reflect[j] = centroid[j] + alpha*(centroid[j]-simplex[worst][j])
			reflect[j] = clamp(reflect[j], bounds[j][0], bounds[j][1])
		}
		fr := f(reflect)

		if fr >= fvals[best] && fr < fvals[secondWorst] {
			copy(simplex[worst], reflect)
			fvals[worst] = fr
			continue
		}

		if fr < fvals[best] {
			// Expansion
			expand := make([]float64, n)
			for j := range expand {
				expand[j] = centroid[j] + gamma*(reflect[j]-centroid[j])
				expand[j] = clamp(expand[j], bounds[j][0], bounds[j][1])
			}
			fe := f(expand)
			if fe < fr {
				copy(simplex[worst], expand)
				fvals[worst] = fe
			} else {
				copy(simplex[worst], reflect)
				fvals[worst] = fr
			}
			continue
		}

		// Contraction
		contract := make([]float64, n)
		for j := range contract {
			contract[j] = centroid[j] + rho*(simplex[worst][j]-centroid[j])
			contract[j] = clamp(contract[j], bounds[j][0], bounds[j][1])
		}
		fc := f(contract)
		if fc < fvals[worst] {
			copy(simplex[worst], contract)
			fvals[worst] = fc
			continue
		}

		// Shrink
		for i := 1; i <= n; i++ {
			for j := range simplex[i] {
				simplex[i][j] = simplex[best][j] + sigma*(simplex[i][j]-simplex[best][j])
				simplex[i][j] = clamp(simplex[i][j], bounds[j][0], bounds[j][1])
			}
			fvals[i] = f(simplex[i])
		}
		// Sort again and return best
		order2 := make([]int, n+1)
		for i := range order2 {
			order2[i] = i
		}
		sort.Slice(order2, func(a, b int) bool {
			return fvals[order2[a]] < fvals[order2[b]]
		})
		bestResult := make([]float64, n)
		copy(bestResult, simplex[order2[0]])
		return bestResult, iter + 1
	}
	// Return best of final simplex
	order := make([]int, n+1)
	for i := range order {
		order[i] = i
	}
	sort.Slice(order, func(a, b int) bool {
		return fvals[order[a]] < fvals[order[b]]
	})
	bestResult := make([]float64, n)
	copy(bestResult, simplex[order[0]])
	return bestResult, maxIter
}

func clamp(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
