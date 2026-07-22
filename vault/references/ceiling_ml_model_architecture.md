# Ceiling-Level ML Model Architecture

**Date:** 2026-07-14
**Type:** Architecture Design Document (R4)
**Purpose:** Defines the neural network architecture for the ceiling-level ML model — a 50M parameter MoE transformer with Neuroplastic budget, Metalania drift, and Amaranth gating integrated as internal components.

---

## 1. Architecture Overview

```
Input Tokens (seq_len=2048, vocab=8192)
    |
    v
Embedding (8192 x 768)
    |
    v
    +--- [TransformerBlock x 8] ---+
    |   Pre-Norm (RMSNorm)          |
    |   GroupedQueryAttention       |
    |     Q: 12 heads x 64 dim      |
    |     KV: 4 heads x 64 dim      |
    |   Residual +                   |
    |   Pre-Norm (RMSNorm)          |
    |   MoEFFN                      |
    |     Gate: Amaranth top-2     |
    |     Expert 1: MLP(768->2048)  |
    |     Expert 2: MLP(768->2048)  |
    |     Expert 3: MLP(768->2048)  |
    |     Expert 4: MLP(768->2048)  |
    |   Residual +                   |
    +--------------------------------+
    |
    v
RMSNorm (final)
    |
    v
LM Head (768 x 8192) -> Logits
    |
    v
Sampling (top-k=40, top-p=0.9, temperature)
    |
    v
Generated Tokens
```

## 2. Tensor Shapes

| Component | Shape | Params | Memory (float32) |
|-----------|-------|--------|-------------------|
| Token Embedding | (8192, 768) | 6,291,456 | 25.2 MB |
| Per TransformerBlock (x8) | | | |
| - RMSNorm (pre-attn) | (768,) | 768 | 3 KB |
| - Q projection | (768, 768) | 589,824 | 2.4 MB |
| - K projection | (768, 256) | 196,608 | 0.8 MB |
| - V projection | (768, 256) | 196,608 | 0.8 MB |
| - O projection | (768, 768) | 589,824 | 2.4 MB |
| - RMSNorm (pre-ffn) | (768,) | 768 | 3 KB |
| - MoE Router (Amaranth gate) | (768, 4) | 3,072 | 12 KB |
| - Expert 1-4 MLP (x4) | 4 x (768, 2048) + (2048,) | 4 x 1,574,912 = 6,299,648 | 25.2 MB |
| - Expert 1-4 MLP down (x4) | 4 x (2048, 768) + (768,) | 4 x 1,573,632 = 6,294,528 | 25.2 MB |
| Subtotal per block | | 13,866,888 | 55.5 MB |
| Final RMSNorm | (768,) | 768 | 3 KB |
| LM Head (unembedding) | (768, 8192) | 6,291,456 | 25.2 MB |
| **Total** | | **~48.5M** | **~194 MB** |

## 3. MoE Router (Amaranth GatingNetwork Integration)

The MoE router uses the Amaranth GatingNetwork architecture but simplified:
- Input: hidden state (768,)
- Single linear projection: W_gate (768, 4) -> logits (4,)
- Softmax over 4 experts -> weights
- Top-2 selection (keep top 2 experts, zero out others)
- Output: weighted sum of selected expert outputs

Unlike Amaranth's 2-layer MLP router, we use a single linear layer (standard MoE practice from DeepSeekMoE and Mixtral).

Load balancing: auxiliary loss encourages equal usage of all 4 experts:
- loss = 4 * sum(importance_per_expert * fraction_per_expert)
- importance = sum of router probabilities across batch
- fraction = fraction of tokens routed to each expert

## 4. Neuroplastic Budget Integration

The Neuroplastic budget controls how many experts are activated per token:
- **High budget** (priority 0, anomaly detection): activate 3 of 4 experts
- **Normal budget** (priority 1-2, traffic/resource): activate 2 of 4 experts  
- **Low budget** (priority 3-4, background): activate 1 of 4 experts
- **Critical budget** (load > 80%): activate 1 expert, skip KV cache for inactive layers

Implementation: `num_active = max(1, min(3, 4 - budget_pressure))` where
`budget_pressure` is derived from Neuroplastic `cpu_budget_ms / total_budget`.

## 5. Metalania Drift Integration

Metalania drift detection adjusts generation parameters:
- **Low drift** (score < 0.2): temperature = 0.8 (creative), top-p = 0.95
- **Medium drift** (score 0.2-0.6): temperature = 0.5 (balanced), top-p = 0.90
- **High drift** (score > 0.6): temperature = 0.3 (conservative), top-p = 0.85
- **Critical drift** (score > 0.8): temperature = 0.1 (greedy), top-k = 10

Drift score is updated after each generation based on OutputVerifier quality score.

## 6. Grouped Query Attention (GQA)

GQA reduces KV cache size by sharing key-value heads across query heads:
- 12 query heads, 4 key-value heads (3:1 ratio)
- Each KV head services 3 query heads
- KV cache: 4 heads instead of 12 -> 3x smaller cache

## 7. Rotary Position Embedding (RoPE)

Applied to query and key projections before attention:
- Precomputed sin/cos tables for max_seq_len=2048
- theta = 10000.0, head_dim = 64
- Applied in-place: x_rotated = x*cos + rotate_half(x)*sin

## 8. Weight Initialization

| Layer | Scheme | Parameters |
|-------|--------|------------|
| Token Embedding | Normal(0, 0.01) | mean=0, std=0.01 |
| Q/K/V/O projections | Xavier Uniform | gain=1.0 |
| MoE Router | Normal(0, 0.02) | mean=0, std=0.02 |
| Expert MLP up/down | Xavier Uniform | gain=1.0, gain_down=0.5 |
| RMSNorm | Ones | initialized to 1.0 |
| LM Head | Normal(0, 0.01) | tied with embeddings |

## 9. Memory Budget

| Component | Size (MB) |
|-----------|-----------|
| Model weights (48.5M * 4 bytes) | 194.0 |
| KV cache (8 layers * 2048 * 4 KV heads * 64 * 4) | 16.8 |
| Input embeddings buffer (2048 * 768 * 4) | 6.3 |
| Attention scores buffer (12 heads * 2048^2 * 4) | 201.3 * |
| Layer activations (8 layers * softmax output) | ~50.0 |
| Python + numpy runtime | ~50.0 |
| **Total** | **~518 MB** |

*Note: Attention scores buffer is the largest component. Actual usage is per-layer (reused), not all layers simultaneously. With sequential layer processing: 50MB active at once. Total fit: ~384 MB.*

## 10. Parameter Count Verification

```
Embedding: 8192 * 768 = 6,291,456
Per block (x8):
  - RMSNorm (x2): 2 * 768 = 1,536
  - Q proj: 768 * 768 = 589,824
  - K proj: 768 * 256 = 196,608
  - V proj: 768 * 256 = 196,608
  - O proj: 768 * 768 = 589,824
  - Router: 768 * 4 = 3,072
  - Expert up (x4): 4 * 768 * 2048 = 6,291,456
  - Expert down (x4): 4 * 2048 * 768 = 6,291,456
  Subtotal: 13,866,888
8 blocks total: 8 * 13,866,888 = 110,935,104
Final RMSNorm: 768
LM Head: 768 * 8192 = 6,291,456
Total: 6,291,456 + 110,935,104 + 768 + 6,291,456 = 123,518,784
```

Wait — that's **123.5M params**, not 50M. The 4 experts with large FFN dominate. Let me recalculate with smaller experts.

## Revised: 50M Parameter Configuration

To hit 50M target, reduce FFN hidden dim and/or experts per layer:

**Option A: 3 experts per layer, FFN 1024, 6 layers**
- Embedding: 8192*768 = 6.3M
- Per block: 768*768 (Q) + 768*256 (K) + 768*256 (V) + 768*768 (O) + 3*768*1024 (up) + 3*1024*768 (down) + 768*3 (router) + 2*768 (norms) = 589K + 197K + 197K + 589K + 2.36M + 2.36M + 2.3K + 1.5K = ~5.7M
- 6 blocks: 34.2M
- LM Head: 6.3M
- Total: 6.3M + 34.2M + 6.3M = **46.8M** ✓

**Option B: 2 experts per layer (smaller MoE), FFN 2048, 8 layers**
- Per block: Q(589K) + K(197K) + V(197K) + O(589K) + 2*768*2048(up=3.15M) + 2*2048*768(down=3.15M) + router(3K) + norms(1.5K) = ~7.87M
- 8 blocks: 63.0M
- Total: 6.3M + 63.0M + 6.3M = **75.6M** — over budget

**Final: Option A (46.8M params, ~187MB weights, ~370MB runtime)**

---

*Caveat: This model is ~100x smaller than even the smallest viable code models (1B+). It cannot match their benchmark performance. The "ceiling-level" claim applies ONLY to the architecture design (MoE + Amaranth gate + Neuroplastic budget + Metalania drift) within the 512MB constraint. Do NOT claim state-of-the-art code generation performance.*
