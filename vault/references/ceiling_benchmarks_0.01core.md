# Ceiling Benchmarks for 0.01 Core ML Architecture

## What Is Ceiling Level at Our Scale?

We cannot compare against DeepSeek-Coder (34B params) or Triton (GPU clusters).
**Our constraint class** is: 0.01 CPU core, <512MB RAM, no GPU, pure numpy inference.

### Comparable Ceiling Systems

| System | Params | Constraint | Achieves |
|--------|--------|------------|----------|
| **NanoGPT (Andrej Karpathy)** | 10M | Single CPU | Character-level text generation, trains in minutes |
| **Tiny Stories (Eldan & Li, 2023)** | 1M | Single GPU | 65% valid English stories, coherent 3-paragraph narratives |
| **micro-Mamba (state-space)** | 1.2M | Raspberry Pi | Real-time audio classification, 5ms inference |
| **TinyML (TensorFlow Lite Micro)** | 50K-300K | Arduino/MCU | Keyword spotting, gesture recognition <20KB RAM |
| **BabyLM (AI2)** | 125M | Single GPU | 75% BLiMP score, trained on 10M words |
| **Pythia-1M (EleutherAI)** | 1.4M | Single GPU | 35% accuracy on standard NLP benchmarks |
| **DistilBERT (HuggingFace)** | 67M | Single CPU | 97% of BERT on GLUE, 60% faster |
| **MobileNetV3** | 5.4M | Phone CPU | 75.2% ImageNet top-1 at 57ms inference |

### Our Target Band

At **0.01 core CPU with 92K params**, the realistic ceiling is:
- **Training data**: 10,000+ examples (not 161)
- **Inference**: <2.5ms full core forward pass, <5s for 20 tokens @0.01 core
- **Code quality**: >60% of generated snippets compile as valid Python
- **Training convergence**: Loss <1.0 (cross-entropy) on 3K+ byte sequences

### Measured vs Ceiling

| Metric | Our Current | Ceiling Goal | By When |
|--------|------------|--------------|---------|
| Params | 92,608 | 92K-170K | Done |
| Training examples | 161 | 3,000+ | This session |
| Inference @0.01 core | 1.3s (20 tok) | <5s | Done |
| Compile rate | 0% (0/10) | >60% (6/10) | This session |
| Loss | 1.41 | <0.8 | This session |
| Neuroplastic | Expert count change | Adaptive batching with metrics | This session |
| Metalania | Drift→temp mapping | Track and suggest hparams | This session |
| Amaranth | Single expert | Ensemble voting with metrics | This session |
| Test suite | None | 5 assertion-based tests | This session |

### Gap Closure Strategy

1. **Data gap**: 161→3,000+ examples → more patterns for model to learn
2. **Loss gap**: 1.41→<0.8 → 200→1000 epochs with AdamW on GPU
3. **Compile gap**: 0%→>60% → better training format (no EOS, full body pairs)
4. **Architecture gap**: Demo hooks → real measurable components
5. **Test gap**: Manual test → automated assertion suite
