"""
CeilingLM — Run Script

Run the ceiling-level ML model for code generation.

Usage:
    python run_ceiling_model.py --prompt "def fibonacci"
    python run_ceiling_model.py --prompt "def fibonacci" --max-tokens 50 --temperature 0.3
    python run_ceiling_model.py --interactive
    python run_ceiling_model.py --train --steps 100

Training:
    python run_ceiling_model.py --train --steps 10          # numpy (embedding only)
    python run_ceiling_model.py --train --steps 100 --lr 0.001  # with PyTorch
"""

import argparse
import logging
import os
import sys
import time

import numpy as np

# Add model directory to path
sys.path.insert(0, os.path.join(os.path.dirname(__file__), "model"))

from ceiling_model import CeilingLM, TransformerConfig, NeuroplasticMoEBudget, MetalaniaDriftSampler
from tokenizer import CodeTokenizer


def run_inference(
    prompt: str,
    max_new_tokens: int = 64,
    temperature: float = 0.5,
    top_k: int = 20,
    top_p: float = 0.9,
    budget_pressure: float = 0.0,
    drift_score: float = 0.0,
    weights_path: str = "",
    verbose: bool = False,
):
    """Run the model on a prompt."""

    # Load tokenizer
    tok_path = os.path.join(os.path.dirname(__file__), "checkpoints", "tokenizer.json")
    tokenizer = CodeTokenizer(vocab_size=8192)

    if os.path.exists(tok_path):
        tokenizer.load(tok_path)
    else:
        # Use character-level fallback
        print("Note: No trained tokenizer found. Using character-level tokenization.")
        print("  Train one with: python run_ceiling_model.py --train --steps 1")

    # Load model
    config = TransformerConfig()
    model = CeilingLM(config)

    if weights_path and os.path.exists(weights_path):
        model.load_weights(weights_path)
        print(f"Loaded weights from {weights_path}")
    else:
        print("Note: Random weights — output will be garbage.")
        print("  Train first: python run_ceiling_model.py --train --steps 100")

    # Apply Metalania drift to sampling params
    sampler = MetalaniaDriftSampler(base_temperature=temperature)
    sampling_params = sampler.get_sampling_params(drift_score)

    # Encode prompt
    input_ids = tokenizer.encode(prompt, add_bos=True)
    if len(input_ids) > 512:
        input_ids = input_ids[:512]

    input_np = np.array([input_ids], dtype=np.int64)
    print(f"\nPrompt: {prompt}")
    print(f"Input tokens: {len(input_ids)}")
    print(f"Sampling: temp={sampling_params['temperature']}, top_k={sampling_params['top_k']}, top_p={sampling_params['top_p']}")

    # Generate
    start = time.time()
    generated, meta = model.generate(
        input_ids=input_np,
        max_new_tokens=max_new_tokens,
        temperature=sampling_params["temperature"],
        top_k=sampling_params["top_k"],
        top_p=sampling_params["top_p"],
        budget_pressure=budget_pressure,
        valid_token_ids=tokenizer.get_valid_token_ids(),
    )
    elapsed = time.time() - start

    # Decode
    output_ids = generated[0].tolist()
    output_text = tokenizer.decode(output_ids)

    print(f"\nGenerated ({meta['tokens_generated']} tokens, {elapsed:.1f}s, {meta.get('avg_ms_per_token', 0):.0f}ms/tok):")
    print("-" * 40)
    print(output_text)
    print("-" * 40)

    if verbose:
        print(f"\nMetadata: {meta}")
        print(f"Budget pressure: {budget_pressure}")
        print(f"Drift score: {drift_score}")

    return output_text


def main():
    parser = argparse.ArgumentParser(
        description="CeilingLM — Run the ceiling-level ML model",
        formatter_class=argparse.RawDescriptionHelpFormatter,
    )

    # Mode
    parser.add_argument("--prompt", "-p", type=str,
                        help="Prompt text for generation")
    parser.add_argument("--interactive", "-i", action="store_true",
                        help="Interactive mode (type prompts)")
    parser.add_argument("--train", action="store_true",
                        help="Run training instead of inference")

    # Generation parameters
    parser.add_argument("--max-tokens", type=int, default=64,
                        help="Maximum tokens to generate")
    parser.add_argument("--temperature", type=float, default=0.5,
                        help="Sampling temperature (0.0-1.0)")
    parser.add_argument("--top-k", type=int, default=20,
                        help="Top-k sampling")
    parser.add_argument("--top-p", type=float, default=0.9,
                        help="Top-p nucleus sampling")
    parser.add_argument("--budget", type=float, default=0.0,
                        help="Budget pressure (0=max budget, 1=min)")
    parser.add_argument("--drift", type=float, default=0.0,
                        help="Drift score (0=none, 1=max drift)")
    parser.add_argument("--weights", type=str, default="",
                        help="Path to weights file")

    # Training parameters
    parser.add_argument("--steps", type=int, default=10,
                        help="Training steps")
    parser.add_argument("--lr", type=float, default=0.001,
                        help="Learning rate")

    # Misc
    parser.add_argument("--verbose", "-v", action="store_true",
                        help="Verbose output")

    args = parser.parse_args()

    logging.basicConfig(
        level=logging.DEBUG if args.verbose else logging.WARNING,
        format="%(asctime)s [%(levelname)s] %(message)s",
    )

    if args.train:
        # Run training
        from train_ceiling_model import main as train_main
        sys.argv = [
            "train_ceiling_model.py",
            "--steps", str(args.steps),
            "--lr", str(args.lr),
        ]
        if args.verbose:
            sys.argv.append("--verbose")
        train_main()

    elif args.interactive:
        # Interactive mode
        print("CeilingLM Interactive Mode")
        print("Type 'quit' to exit, 'reset' to clear caches.")
        print("-" * 40)

        config = TransformerConfig()
        model = CeilingLM(config)
        tokenizer = CodeTokenizer(vocab_size=8192)
        sampler = MetalaniaDriftSampler()

        weights_path = "checkpoints/ceiling_lm_final.json"
        if os.path.exists(weights_path):
            model.load_weights(weights_path)
            print("Weights loaded.")
        else:
            print("Random weights (untrained). Train with --train.")

        tok_path = "checkpoints/tokenizer.json"
        if os.path.exists(tok_path):
            tokenizer.load(tok_path)

        while True:
            try:
                prompt = input("\n>>> ")
            except (EOFError, KeyboardInterrupt):
                break

            if prompt.lower() in ("quit", "exit"):
                break
            if prompt.lower() == "reset":
                model.reset_caches()
                print("KV cache cleared.")
                continue
            if not prompt.strip():
                continue

            input_ids = tokenizer.encode(prompt, add_bos=True)
            if len(input_ids) > 512:
                input_ids = input_ids[:512]
            input_np = np.array([input_ids], dtype=np.int64)

            params = sampler.get_sampling_params(args.drift)
            start = time.time()
            generated, meta = model.generate(
                input_ids=input_np,
                max_new_tokens=args.max_tokens,
                temperature=params["temperature"],
                top_k=params["top_k"],
                top_p=params["top_p"],
                valid_token_ids=tokenizer.get_valid_token_ids(),
            )
            output = tokenizer.decode(generated[0].tolist())
            print(f"\n{output}")
            print(f"[{meta['tokens_generated']} tok, {meta.get('avg_ms_per_token', 0):.0f}ms/tok]")

    elif args.prompt:
        run_inference(
            prompt=args.prompt,
            max_new_tokens=args.max_tokens,
            temperature=args.temperature,
            top_k=args.top_k,
            top_p=args.top_p,
            budget_pressure=args.budget,
            drift_score=args.drift,
            weights_path=args.weights,
            verbose=args.verbose,
        )

    else:
        parser.print_help()


if __name__ == "__main__":
    main()
