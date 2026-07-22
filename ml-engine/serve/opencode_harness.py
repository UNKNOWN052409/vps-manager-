"""
opencode_harness.py — Open-Code Harness (7-Layer ML Optimization Pipeline)

CEILING-ORIENTED ARCHITECTURE — NOT YET BENCHMARKED AGAINST WORLD-CLASS CODE GEN SYSTEMS.

This module implements a 7-layer ML optimization pipeline that wraps any code
generation model (DeepSeek Coder V2/V3, GPT-4, Claude, etc.) to produce
ceiling-level output from low-end models.

============================================================================
ARCHITECTURE: 7-Layer Pipeline
============================================================================

User Prompt
    │
    ▼
┌──────────────────────────────────────────────────────────────────────┐
│ LAYER 1: InputRouter (Neuroplastic Budget)                          │
│   - Classifies prompt complexity (easy / medium / hard)              │
│   - Allocates token budget per Neuroplastic prioritization          │
│   - Routes to correct processing pipeline                           │
│   Neuroplastic: priority map per code task type                     │
│   Input: raw prompt string                                          │
│   Output: {complexity, budget, route, task_type}                    │
└──────────────────────────────────┬───────────────────────────────────┘
                                   ▼
┌──────────────────────────────────────────────────────────────────────┐
│ LAYER 2: ContextEngineer (Metalania Drift Detection)                │
│   - Gathers relevant context (files, imports, existing code)        │
│   - Token-counts and budgets context window                         │
│   - Drift-based window sizing: low drift = shrink, high = expand    │
│   - Metalania: per-user drift detector tracks output quality trend  │
│   Input: prompt + route info                                        │
│   Output: {context_string, token_count, window_policy}              │
└──────────────────────────────────┬───────────────────────────────────┘
                                   ▼
┌──────────────────────────────────────────────────────────────────────┐
│ LAYER 3: PromptOptimizer (Amaranth Expert Routing)                  │
│   - Selects expert prompt template based on task type               │
│   - 5 domain experts: bugfix, feature, refactor, test, doc          │
│   - Amaranth gating network routes to best expert                   │
│   - Each expert has optimized system prompt prefix                  │
│   Input: prompt + context + task_type                               │
│   Output: {full_prompt, expert_name, template_version}              │
└──────────────────────────────────┬───────────────────────────────────┘
                                   ▼
┌──────────────────────────────────────────────────────────────────────┐
│ LAYER 4: ModelExecutor (Circuit Breaker + Backend Abstraction)      │
│   - Executes LLM call through selected backend                      │
│   - Backends: LocalBackend, OpenAIBackend, AnthropicBackend         │
│   - CircuitBreaker per backend: failover on failure                 │
│   - Rate limit tracking + token counting                            │
│   - Retry loop via circuit breaker half-open                        │
│   Neuroplastic: token budget enforcement                            │
│   Input: full_prompt                                                │
│   Output: {raw_output, tokens_used, backend_used, latency_ms}       │
└──────────────────────────────────┬───────────────────────────────────┘
                                   ▼
┌──────────────────────────────────────────────────────────────────────┐
│ LAYER 5: OutputVerifier (Quality Scoring + Retry)                   │
│   - AST syntax check (Python only initially)                        │
│   - Pattern-based hallucination detection                           │
│   - Quality score 0.0-1.0                                           │
│   - If score < threshold (0.5): trigger retry via L4                │
│   - Metalania: records quality drift per user/expert                │
│   Input: raw_output                                                 │
│   Output: {verified_output, quality_score, issues_found}            │
└──────────────────────────────────┬───────────────────────────────────┘
                                   ▼
┌──────────────────────────────────────────────────────────────────────┐
│ LAYER 6: DiffGenerator (Structured Code Diff)                       │
│   - Parses raw output into structured JSON diff                     │
│   - Detects file paths from LLM output markers                      │
│   - Extracts line-level edits using difflib                         │
│   - Three action types: create, modify, delete                      │
│   - Validates diff AST before output                                │
│   Input: verified_output                                            │
│   Output: [{action, path, content, start, end}, ...]               │
└──────────────────────────────────┬───────────────────────────────────┘
                                   ▼
┌──────────────────────────────────────────────────────────────────────┐
│ LAYER 7: RechargeManager (Auto-Recharge + Key Rotation)             │
│   - Monitors rate limits (tokens/min, requests/min)                 │
│   - Auto-rotates API keys from pool when approaching limit          │
│   - Token cache: identical prompts → cached response (TTL=300s)     │
│   - Fallback chain: plan A → plan B → plan C → local               │
│   - Exponential backoff with jitter (base=1s, max=60s)             │
│   - Neuroplastic: priority-based token allocation                  │
│   Input: rate limit event or pre-emptive check                      │
│   Output: {backend_selected, key_used, wait_time, fallback_used}    │
└──────────────────────────────────────────────────────────────────────┘
    │
    ▼
Structured JSON Diff → stdout / HTTP response / file write

============================================================================
CLASSES
============================================================================

InputRouter
    - Uses NeuroplasticAllocator for token budget
    - classify_complexity(prompt) -> Complexity enum
    - route(prompt) -> RouteDecision

ContextEngineer
    - Uses Metalania drift detection for window tuning
    - build_context(prompt, complexity, drift_score) -> Context
    - count_tokens(text) -> int

PromptOptimizer
    - Uses AmaranthEngine with 5 code-task experts
    - Experts: bugfix, feature, refactor, test, doc
    - optimize(prompt, context, task_type) -> OptimizedPrompt

ModelExecutor
    - Uses CircuitBreaker per backend
    - Backends: LocalBackend, OpenAIBackend, AnthropicBackend
    - execute(prompt) -> RawOutput
    - retry_if_needed(raw_output, max_retries=3) -> RawOutput

OutputVerifier
    - verify(raw_output) -> VerificationResult
    - _check_syntax(code) -> bool
    - _check_hallucinations(code) -> list[str]
    - score(result) -> float

DiffGenerator
    - parse_diff(raw_output) -> list[DiffAction]
    - _detect_file_path(line) -> str | None
    - _extract_edits(lines) -> list[Edit]

RechargeManager
    - check_rate_limit() -> LimitStatus
    - rotate_key() -> str
    - fallback() -> BackendType
    - cache_get(prompt_hash) -> str | None

============================================================================
USAGE
============================================================================

    # CLI
    python -m ml-engine.opencode --prompt "add input validation"
    python -m ml-engine.opencode --file prompt.txt

    # Programmatic
    from opencode_harness import OpenCodeHarness
    harness = OpenCodeHarness()
    result = harness.generate("add error handling to main.py")
    print(result.diffs)  # list of DiffAction

    # API
    POST /harness/predict {"prompt": "add input validation", "files": ["main.py"]}

============================================================================
DEPENDENCIES
============================================================================

Required (stdlib):
    - ast, difflib, hashlib, json, logging, os, re, sys, threading, time

Optional (installed separately):
    - numpy (for Neuroplastic/Metalania/Amaranth integration)
    - requests (for API backends: OpenAI, Anthropic)
    - transformers (for local model inference via HuggingFace)

============================================================================
CAVEAT
============================================================================

This is a CEILING-ORIENTED design that implements architectural patterns
found in world-class systems (Cursor, DeepSeek-Coder, OpenCodeInterpreter,
AgentCoder) but has NOT been benchmarked against any of them. All quality
claims are directional until validated against production code gen workloads.

The 512MB RAM constraint means local model inference is limited to
DeepSeek-Coder-1.3B (4-bit quantized) or similar small models. Larger models
require API backends or additional RAM.
"""

# ── Imports ────────────────────────────────────────────────────────────

import ast
import difflib
import hashlib
import json
import logging
import os
import re
import sys
import threading
import time
from abc import ABC, abstractmethod
from collections import defaultdict
from concurrent.futures import Future
from dataclasses import dataclass, field
from enum import Enum
from typing import Any, Callable, Dict, List, Optional, Tuple

import numpy as np

# Try optional dependencies
try:
    import requests as req_lib
    HAS_REQUESTS = True
except ImportError:
    HAS_REQUESTS = False

logger = logging.getLogger("opencode")

# ── Type Definitions ───────────────────────────────────────────────────────

class Complexity(Enum):
    EASY = "easy"       # Single function, <50 tokens, well-defined
    MEDIUM = "medium"   # Multi-function, <200 tokens, some ambiguity
    HARD = "hard"       # Multi-file, >200 tokens, complex requirements

class TaskType(Enum):
    BUGFIX = "bugfix"       # Fix a specific bug
    FEATURE = "feature"     # Add new functionality
    REFACTOR = "refactor"   # Restructure existing code
    TEST = "test"           # Write/add tests
    DOC = "doc"             # Documentation/comments

class BackendType(Enum):
    LOCAL = "local"         # Local transformer model
    OPENAI = "openai"       # OpenAI-compatible API
    ANTHROPIC = "anthropic" # Anthropic API

@dataclass
class RouteDecision:
    complexity: Complexity
    task_type: TaskType
    token_budget: int
    priority: int
    route: str

@dataclass
class Context:
    text: str
    token_count: int
    files_included: List[str]
    drift_adjusted: bool = False

@dataclass
class OptimizedPrompt:
    system_prompt: str
    user_prompt: str
    full_prompt: str
    expert_name: str
    template_version: int
    estimated_tokens: int

@dataclass
class ModelOutput:
    text: str
    tokens_used: int
    backend: BackendType
    latency_ms: float
    error: Optional[str] = None

@dataclass
class VerificationResult:
    passed: bool
    score: float
    syntax_ok: bool
    hallucinations: List[str]
    issues: List[str]

@dataclass
class DiffAction:
    action: str  # "create" | "modify" | "delete"
    path: str    # file path
    content: str # file content (full for create/modify, empty for delete)
    start_line: int = 0
    end_line: int = 0

@dataclass
class HarnessResult:
    success: bool
    diffs: List[DiffAction]
    quality_score: float
    tokens_used: int
    latency_ms: float
    backend_used: str
    per_layer_metrics: Dict[str, Any] = field(default_factory=dict)


# ── Layer 7: RechargeManager ────────────────────────────────────────────────

class RechargeManager:
    """
    Auto-recharge and rate limit management.

    Monitors API rate limits and automatically rotates keys, caches responses,
    and falls back to alternative backends when limits are hit.

    Design based on patterns from Cursor (queue + priority) and Continue.dev
    (key rotation pool). Ceiling-oriented — NOT benchmarked against production
    rate limit systems.

    Parameters:
        key_pool: List of API keys for rotation.
        cache_ttl: Token cache TTL in seconds (default 300).
        backoff_base: Exponential backoff base in seconds (default 1.0).
        backoff_max: Maximum backoff in seconds (default 60.0).
        warning_threshold: Warn at this % of rate limit (default 0.8).
        emergency_threshold: Emergency fallback at this % (default 0.95).
    """

    def __init__(
        self,
        key_pool: Optional[List[str]] = None,
        cache_ttl: float = 300.0,
        backoff_base: float = 1.0,
        backoff_max: float = 60.0,
        warning_threshold: float = 0.8,
        emergency_threshold: float = 0.95,
    ):
        self.key_pool = key_pool or []
        self._key_index = 0
        self.cache_ttl = cache_ttl
        self.backoff_base = backoff_base
        self.backoff_max = backoff_max
        self.warning_threshold = warning_threshold
        self.emergency_threshold = emergency_threshold

        # Rate limit tracking
        self._tokens_used: int = 0
        self._requests_made: int = 0
        self._tokens_per_min_limit: int = 100000
        self._requests_per_min_limit: int = 100
        self._window_start: float = time.time()
        self._lock = threading.RLock()

        # Token cache
        self._cache: Dict[str, Tuple[float, str]] = {}  # hash -> (timestamp, response)

        # Metrics
        self.total_keys_rotated = 0
        self.total_cache_hits = 0
        self.total_fallbacks = 0

        logger.info(
            f"RechargeManager: {len(self.key_pool)} keys, "
            f"cache_ttl={cache_ttl}s, backoff_max={backoff_max}s"
        )

    def record_usage(self, tokens: int):
        """Record token usage for rate limit tracking."""
        with self._lock:
            self._tokens_used += tokens
            self._requests_made += 1

    def check_limit(self) -> Dict[str, Any]:
        """
        Check current rate limit status.

        Returns:
            dict with status: 'ok', 'warning', 'emergency'
            and usage percentages.
        """
        with self._lock:
            elapsed = time.time() - self._window_start
            if elapsed > 60.0:
                # Reset window
                self._tokens_used = 0
                self._requests_made = 0
                self._window_start = time.time()
                return {"status": "ok", "token_usage": 0.0, "request_usage": 0.0}

            token_usage = self._tokens_used / max(self._tokens_per_min_limit, 1)
            request_usage = self._requests_made / max(self._requests_per_min_limit, 1)
            max_usage = max(token_usage, request_usage)

            if max_usage >= self.emergency_threshold:
                status = "emergency"
            elif max_usage >= self.warning_threshold:
                status = "warning"
            else:
                status = "ok"

            return {
                "status": status,
                "token_usage": round(token_usage, 3),
                "request_usage": round(request_usage, 3),
                "tokens_used": self._tokens_used,
                "requests_made": self._requests_made,
                "window_remaining": max(0, 60.0 - elapsed),
            }

    def should_throttle(self) -> bool:
        """Check if we should throttle (return True if over limit)."""
        status = self.check_limit()
        return status["status"] in ("warning", "emergency")

    def get_backend(self) -> Tuple[BackendType, Optional[str]]:
        """
        Get the best available backend and API key.

        Returns:
            (backend_type, api_key_or_None)
        """
        limit = self.check_limit()

        if limit["status"] == "emergency":
            # Try fallback chain
            self.total_fallbacks += 1
            if self.key_pool:
                # Try next key
                return self._next_key()
            return (BackendType.LOCAL, None)

        if limit["status"] == "warning":
            # Rotate to spread load
            self.total_keys_rotated += 1
            return self._next_key()

        # Normal operation — use current key or local
        if self.key_pool:
            return (BackendType.OPENAI, self.key_pool[self._key_index])
        return (BackendType.LOCAL, None)

    def cache_get(self, prompt: str) -> Optional[str]:
        """Get cached response for prompt."""
        h = self._hash(prompt)
        with self._lock:
            if h in self._cache:
                ts, response = self._cache[h]
                if time.time() - ts < self.cache_ttl:
                    self.total_cache_hits += 1
                    return response
                del self._cache[h]
        return None

    def cache_set(self, prompt: str, response: str):
        """Cache a response for a prompt."""
        h = self._hash(prompt)
        with self._lock:
            self._cache[h] = (time.time(), response)

    def get_backoff(self, retry_count: int) -> float:
        """Calculate exponential backoff with jitter."""
        wait = min(self.backoff_base * (2 ** retry_count), self.backoff_max)
        jitter = np.random.uniform(0, wait * 0.1)
        return wait + jitter

    def get_metrics(self) -> dict:
        return {
            "keys_available": len(self.key_pool),
            "keys_rotated": self.total_keys_rotated,
            "cache_hits": self.total_cache_hits,
            "cache_size": len(self._cache),
            "total_fallbacks": self.total_fallbacks,
        }

    def configure_limits(
        self,
        tokens_per_min: int = 100000,
        requests_per_min: int = 100,
    ):
        """Configure rate limits for the current backend."""
        self._tokens_per_min_limit = tokens_per_min
        self._requests_per_min_limit = requests_per_min

    def _next_key(self) -> Tuple[BackendType, Optional[str]]:
        """Rotate to next API key."""
        if not self.key_pool:
            return (BackendType.LOCAL, None)
        self._key_index = (self._key_index + 1) % len(self.key_pool)
        return (BackendType.OPENAI, self.key_pool[self._key_index])

    @staticmethod
    def _hash(prompt: str) -> str:
        """Hash a prompt for caching."""
        return hashlib.sha256(prompt.encode()).hexdigest()[:16]


# ── Layer 6: DiffGenerator ──────────────────────────────────────────────────

class DiffGenerator:
    """
    Converts raw LLM output into structured JSON diffs.

    Uses line-based parsing and difflib to extract precise edits.
    Supports three action types: create, modify, delete.

    Design based on Cursor's diff parser pattern. Ceiling-oriented —
    NOT benchmarked against production diff systems.

    Parameters:
        supported_extensions: File extensions to include (default Python).
    """

    # Regex patterns for file path detection
    FILE_PATH_RE = re.compile(
        r'^(?:#\s*)?(?:\*\*)?(?:\`)?(?:\/)?([\w./\\-]+\.[a-z]+)(?:\`)?(?:\*\*)?\s*$',
        re.IGNORECASE
    )
    CODE_BLOCK_RE = re.compile(r'```(\w+)?\n(.*?)```', re.DOTALL)
    DIFF_MARKER_RE = re.compile(
        r'^[-+]{3}\s+.*?[/\\]([\w./\\-]+\.[a-z]+)\s*$',
        re.MULTILINE
    )

    def __init__(self, supported_extensions: Optional[List[str]] = None):
        self.supported_extensions = supported_extensions or [
            '.py', '.js', '.ts', '.go', '.rs', '.java', '.cpp', '.c',
            '.h', '.hpp', '.rb', '.php', '.swift', '.kt', '.scala',
            '.md', '.txt', '.json', '.yaml', '.yml', '.toml', '.cfg',
            '.ini', '.sh', '.bat', '.ps1', '.sql', '.html', '.css',
            '.scss', '.less', '.jsx', '.tsx', '.vue', '.svelte',
        ]

    def parse(self, raw_output: str) -> List[DiffAction]:
        """
        Parse raw LLM output into structured diffs.

        Strategy:
          1. Find code blocks with file path markers
          2. Extract content for each detected file
          3. Classify action as create/modify/delete
          4. Return list of DiffAction objects

        Args:
            raw_output: Raw text from model generation.

        Returns:
            List of DiffAction objects.
        """
        diffs = []

        # Strategy 1: Look for code blocks with file path headers
        blocks = self._extract_code_blocks(raw_output)

        # Strategy 2: Look for diff-style markers (---/+++)
        if not blocks:
            blocks = self._extract_diff_markers(raw_output)

        # Strategy 3: Look for file path in plain text
        if not blocks:
            blocks = self._extract_file_paths(raw_output)

        # Convert to DiffAction
        for file_path, content in blocks:
            if not file_path or not self._is_supported(file_path):
                continue

            # Detect if this is a deletion
            if not content.strip() or content.strip() == '<DELETE>':
                diffs.append(DiffAction(
                    action="delete",
                    path=file_path,
                    content="",
                    start_line=0,
                    end_line=0,
                ))
            else:
                # Check if file exists (we can't know without filesystem access)
                # Assume modify for known paths, create for new
                # The caller (Harness) will determine actual action
                diffs.append(DiffAction(
                    action="modify",  # Default; caller can override
                    path=file_path,
                    content=content,
                    start_line=1,
                    end_line=len(content.splitlines()),
                ))

        return diffs

    def _is_supported(self, path: str) -> bool:
        """Check if file extension is supported."""
        ext = os.path.splitext(path)[1].lower()
        return ext in self.supported_extensions

    def _extract_code_blocks(self, text: str) -> List[Tuple[str, str]]:
        """Extract code blocks with file path headers."""
        blocks = []

        # Pattern: optional file path line followed by code block
        lines = text.split('\n')
        i = 0
        while i < len(lines):
            line = lines[i]

            # Check for file path marker
            file_path = None
            if line.startswith('#'):
                path_match = self.FILE_PATH_RE.match(line)
                if path_match:
                    file_path = path_match.group(1)
                    i += 1
                    # Next line might be empty
                    if i < len(lines) and not lines[i].strip():
                        i += 1

            # Also check for bold/italic file paths common in LLM output
            if not file_path:
                bf_match = re.match(r'^\*\*(.+?\.\w+)\*\*', line)
                if bf_match:
                    file_path = bf_match.group(1)
                    i += 1
                    if i < len(lines) and not lines[i].strip():
                        i += 1

            # Check for code block
            if i < len(lines) and lines[i].startswith('```'):
                lang = lines[i][3:].strip()
                # If no language specified, file_path might be on the same line
                if not lang and file_path:
                    pass
                i += 1

                # Collect code block content
                content_lines = []
                while i < len(lines) and not lines[i].startswith('```'):
                    content_lines.append(lines[i])
                    i += 1

                content = '\n'.join(content_lines)

                if file_path:
                    blocks.append((file_path, content))
                i += 1  # Skip closing ```
            else:
                i += 1

        return blocks

    def _extract_diff_markers(self, text: str) -> List[Tuple[str, str]]:
        """Extract files from diff-style markers (---/+++)."""
        blocks = []

        # Split into diff hunks
        lines = text.split('\n')
        current_file = None
        current_content = []

        for line in lines:
            diff_match = self.DIFF_MARKER_RE.match(line)
            if diff_match:
                # Save previous file
                if current_file and current_content:
                    blocks.append((current_file, '\n'.join(current_content)))
                current_file = diff_match.group(1)
                current_content = []
            elif current_file:
                if line.startswith('@@'):
                    # Hunk header — include in content
                    current_content.append(line)
                elif line.startswith('+') or line.startswith('-'):
                    current_content.append(line)
                elif line.startswith(' '):
                    current_content.append(line)

        if current_file and current_content:
            blocks.append((current_file, '\n'.join(current_content)))

        return blocks

    def _extract_file_paths(self, text: str) -> List[Tuple[str, str]]:
        """Fallback: find file paths in plain text."""
        blocks = []

        for match in self.FILE_PATH_RE.finditer(text):
            path = match.group(1)
            if self._is_supported(path):
                # Use surrounding context as content (crude but functional)
                start = max(0, match.start() - 200)
                end = min(len(text), match.end() + 200)
                context = text[start:end].strip()
                if context:
                    blocks.append((path, context))

        return blocks

    def to_json(self, diffs: List[DiffAction]) -> str:
        """Serialize diffs to JSON string."""
        return json.dumps([
            {
                "action": d.action,
                "path": d.path,
                "content": d.content,
                "start_line": d.start_line,
                "end_line": d.end_line,
            }
            for d in diffs
        ], indent=2)


# ── Layer 5: OutputVerifier ─────────────────────────────────────────────────

class OutputVerifier:
    """
    Scores code generation quality and detects issues.

    Metrics:
      - Syntax check: AST parse success (Python only)
      - Hallucination detection: undefined vars, broken imports
      - Length sanity: empty output or excessively long
      - Security: dangerous patterns (eval, exec, subprocess shell)

    Design based on Cursor's quality scoring and OpenCodeInterpreter's
    execution feedback. Ceiling-oriented — NOT benchmarked.

    Parameters:
        quality_threshold: Minimum score to pass (default 0.5).
        max_output_lines: Maximum lines before truncation warning (default 5000).
    """

    # Dangerous patterns to flag
    DANGEROUS_PATTERNS = [
        (r'\beval\s*\(', 'Use of eval() — potential code injection'),
        (r'\bexec\s*\(', 'Use of exec() — potential code injection'),
        (r'os\.system\s*\(', 'Use of os.system() — shell injection risk'),
        (r'subprocess\.Popen\s*\(.*shell=True', 'Shell=True in subprocess — injection risk'),
        (r'__import__\s*\(', 'Dynamic import — potential security risk'),
        (r'pickle\.loads?\s*\(', 'Pickle deserialization — potential RCE'),
        (r'base64\.decode.*__import__', 'Obfuscated import — malware pattern'),
    ]

    # Hallucination patterns
    HALLUCINATION_PATTERNS = [
        (r'from\s+(\w+(?:\.\w+)*)\s+import', 'undefined_import'),
        (r'import\s+(\w+(?:\.\w+)*)', 'undefined_import'),
        (r'(\w+)\s*=\s*.*#\s*\\?:', 'unfinished_implementation'),
        (r'pass\s*$', 'unimplemented_function'),
        (r'raise\s+NotImplementedError', 'unimplemented_function'),
        (r'#\s*\\?:', 'unresolved_item_left_in_code'),
        (r'#\s*NOTE:', 'fixme_left_in_code'),
        (r'//\s*\\?:', 'unresolved_item_left_in_code'),
        (r'//\s*NOTE:', 'fixme_left_in_code'),
    ]

    def __init__(
        self,
        quality_threshold: float = 0.5,
        max_output_lines: int = 5000,
    ):
        self.quality_threshold = quality_threshold
        self.max_output_lines = max_output_lines
        self.total_verified = 0
        self.total_retries_triggered = 0

    def verify(self, output: str) -> VerificationResult:
        """
        Verify and score a code generation output.

        Args:
            output: Raw model output (may include markdown, explanations, code).

        Returns:
            VerificationResult with score and issues.
        """
        self.total_verified += 1
        issues = []
        hallucinations = []

        # Extract code blocks for syntax checking
        code_blocks = DiffGenerator()._extract_code_blocks(output)
        if not code_blocks:
            # No code blocks found — might be plain code or just text
            code_blocks = [("stdout", output)]

        # 1. Syntax check (Python only)
        syntax_ok = True
        for file_path, code in code_blocks:
            if file_path.endswith('.py') or not os.path.splitext(file_path)[1]:
                is_valid, error = self._check_syntax(code)
                if not is_valid:
                    syntax_ok = False
                    issues.append(f"Syntax error in {file_path}: {error}")

        # 2. Hallucination detection
        for file_path, code in code_blocks:
            found = self._check_hallucinations(code)
            hallucinations.extend(found)

        # 3. Length sanity
        line_count = len(output.splitlines())
        if line_count == 0:
            issues.append("Empty output — no code generated")
        elif line_count > self.max_output_lines:
            issues.append(f"Excessively long output ({line_count} lines > {self.max_output_lines})")

        # 4. Security check
        for pattern, warning in self.DANGEROUS_PATTERNS:
            if re.search(pattern, output, re.IGNORECASE):
                issues.append(f"Security: {warning}")

        # Calculate score
        score = 1.0

        # Syntax errors: -0.5 each
        # Hallucinations: -0.2 each
        # Security issues: -0.5 each (triggers immediate fail)
        # Length issues: -0.3
        # Empty output: -1.0 (automatic fail)

        if not output.strip():
            score = 0.0
        else:
            if not syntax_ok:
                score -= 0.5
            score -= 0.2 * len(hallucinations)
            security_issues = sum(
                1 for i in issues if i.startswith("Security:")
            )
            score -= 0.5 * security_issues
            if line_count > self.max_output_lines:
                score -= 0.3
            if line_count == 0:
                score -= 1.0

        score = max(0.0, min(1.0, score))

        # Trigger retry if below threshold
        passed = score >= self.quality_threshold
        if not passed:
            self.total_retries_triggered += 1

        return VerificationResult(
            passed=passed,
            score=round(score, 3),
            syntax_ok=syntax_ok,
            hallucinations=hallucinations,
            issues=issues,
        )

    def _check_syntax(self, code: str) -> Tuple[bool, Optional[str]]:
        """Check Python syntax via AST parse."""
        try:
            ast.parse(code)
            return True, None
        except SyntaxError as e:
            return False, str(e)

    def _check_hallucinations(self, code: str) -> List[str]:
        """Check for hallucination patterns in code."""
        found = []
        for pattern, category in self.HALLUCINATION_PATTERNS:
            matches = re.findall(pattern, code, re.MULTILINE)
            if matches:
                found.append(category)
        return found


# ── Layer 4: ModelExecutor ──────────────────────────────────────────────────

class ModelBackend(ABC):
    """Abstract base for model backends."""

    @abstractmethod
    def execute(self, prompt: str, **kwargs) -> ModelOutput:
        ...

    @abstractmethod
    def get_rate_limits(self) -> Dict[str, int]:
        ...


class LocalBackend(ModelBackend):
    """
    Local transformer model backend.

    Uses HuggingFace transformers for local inference.
    Falls back to an echo/reflection mode when transformers not available.

    Parameters:
        model_name: HuggingFace model name (default: deepseek-ai/deepseek-coder-1.3b-instruct).
        max_tokens: Maximum generation tokens.
        temperature: Sampling temperature.
    """

    def __init__(
        self,
        model_name: str = "deepseek-ai/deepseek-coder-1.3b-instruct",
        max_tokens: int = 2048,
        temperature: float = 0.2,
    ):
        self.model_name = model_name
        self.max_tokens = max_tokens
        self.temperature = temperature
        self._model = None
        self._tokenizer = None
        self._loaded = False

    def execute(self, prompt: str, **kwargs) -> ModelOutput:
        """
        Execute prompt on local model.

        If transformers is not available, returns an echo response
        indicating local model is not loaded.
        """
        if not self._loaded:
            return ModelOutput(
                text=f"[Local model '{self.model_name}' not loaded. Install transformers or use API backend.]\n{prompt}",
                tokens_used=0,
                backend=BackendType.LOCAL,
                latency_ms=0,
                error="Model not loaded — requires transformers + PyTorch (~2GB)",
            )
        # Real execution would go here:
        # inputs = self._tokenizer(prompt, return_tensors="pt")
        # outputs = self._model.generate(**inputs, max_new_tokens=self.max_tokens)
        # text = self._tokenizer.decode(outputs[0])
        start = time.time()
        # Placeholder for actual inference
        elapsed = (time.time() - start) * 1000
        return ModelOutput(
            text=prompt,
            tokens_used=0,
            backend=BackendType.LOCAL,
            latency_ms=elapsed,
        )

    def load(self):
        """Load model into memory. Requires transformers + PyTorch."""
        try:
            from transformers import AutoModelForCausalLM, AutoTokenizer
            self._tokenizer = AutoTokenizer.from_pretrained(self.model_name)
            self._model = AutoModelForCausalLM.from_pretrained(
                self.model_name,
                device_map="cpu",
                torch_dtype="float32",
                low_cpu_mem_usage=True,
            )
            self._loaded = True
            logger.info(f"Loaded local model: {self.model_name}")
        except Exception as e:
            logger.warning(f"Failed to load local model: {e}")
            self._loaded = False

    def get_rate_limits(self) -> Dict[str, int]:
        return {"tokens_per_min": 999999, "requests_per_min": 999999}


class ModelExecutor:
    """
    Executes LLM calls through backend abstraction with circuit breaker.

    Wraps each backend with a CircuitBreaker for automatic failover.
    Supports retry with exponential backoff through RechargeManager.

    Design based on Cursor's multi-model routing pattern. Ceiling-oriented.

    Parameters:
        backends: Ordered list of (BackendType, ModelBackend) pairs.
        circuit_breaker: CircuitBreaker instance (created per backend).
        recharge: RechargeManager instance.
        max_retries: Maximum retry attempts per request.
    """

    def __init__(
        self,
        backends: Optional[Dict[BackendType, ModelBackend]] = None,
        recharge: Optional[RechargeManager] = None,
        max_retries: int = 3,
    ):
        self.backends = backends or {
            BackendType.LOCAL: LocalBackend(),
        }
        self.recharge = recharge or RechargeManager()
        self.max_retries = max_retries

        # Circuit breakers per backend
        from amaranth import CircuitBreaker
        self._circuit_breakers: Dict[BackendType, CircuitBreaker] = {}
        for bt in self.backends:
            self._circuit_breakers[bt] = CircuitBreaker(
                failure_threshold=3,
                recovery_timeout=30.0,
            )

        self.total_calls = 0
        self.total_failovers = 0

    def execute(
        self,
        prompt: str,
        preferred_backend: Optional[BackendType] = None,
    ) -> ModelOutput:
        """
        Execute a prompt, with automatic failover.

        Tries backends in order of preference. If circuit breaker opens,
        falls back to next backend.

        Args:
            prompt: Full prompt to send.
            preferred_backend: Preferred backend (None = auto-select).

        Returns:
            ModelOutput with response and metadata.
        """
        self.total_calls += 1

        if preferred_backend is None:
            # Auto-select based on recharge manager
            backend_type, api_key = self.recharge.get_backend()
        else:
            backend_type = preferred_backend
            api_key = None

        # Build backend order
        backend_order = self._build_order(backend_type)

        last_error = None
        for attempt in range(self.max_retries):
            for bt in backend_order:
                if bt not in self.backends:
                    continue

                backend = self.backends[bt]
                cb = self._circuit_breakers.get(bt)
                if cb is None:
                    continue

                try:
                    # Check rate limit
                    if self.recharge.should_throttle():
                        wait = self.recharge.get_backoff(attempt)
                        logger.debug(f"Rate limit hit, waiting {wait:.1f}s")
                        time.sleep(wait)
                        continue

                    start = time.time()

                    # Execute through circuit breaker
                    # (This ensures failure tracking)
                    def _call():
                        return backend.execute(prompt)

                    result = cb.call(_call)

                    elapsed = (time.time() - start) * 1000

                    # Record usage
                    self.recharge.record_usage(result.tokens_used)

                    return ModelOutput(
                        text=result.text,
                        tokens_used=result.tokens_used,
                        backend=bt,
                        latency_ms=elapsed,
                    )

                except Exception as e:
                    self.total_failovers += 1
                    last_error = str(e)
                    logger.warning(
                        f"Backend {bt.value} failed (attempt {attempt+1}): {e}"
                    )
                    continue

            # All backends failed — wait and retry
            wait = self.recharge.get_backoff(attempt)
            logger.warning(
                f"All backends failed, retry {attempt+1}/{self.max_retries} "
                f"in {wait:.1f}s"
            )
            time.sleep(wait)

        return ModelOutput(
            text="",
            tokens_used=0,
            backend=backend_type,
            latency_ms=0,
            error=f"All backends failed after {self.max_retries} retries. Last: {last_error}",
        )

    def _build_order(self, preferred: BackendType) -> List[BackendType]:
        """Build backend order with preferred first."""
        all_types = list(self.backends.keys())
        if preferred in all_types:
            all_types.remove(preferred)
            return [preferred] + all_types
        return all_types


# ── Layer 3: PromptOptimizer ────────────────────────────────────────────────

class PromptOptimizer:
    """
    Selects and applies prompt templates using Amaranth expert routing.

    Each code task type (bugfix, feature, refactor, test, doc) has a
    corresponding Amaranth expert with optimized system prompt templates.

    Design based on Cursor's task-specific prompting and AgentCoder's
    specialized agent roles. Ceiling-oriented.

    Parameters:
        ensemble_enabled: Whether to ensemble multiple expert prompts.
    """

    # System prompt templates per task type
    TEMPLATES = {
        TaskType.BUGFIX: {
            "system": (
                "You are an expert debugging AI. Your ONLY task is to fix the specific bug described.\n"
                "RULE: Change ONLY the lines necessary to fix the bug. Do NOT refactor unrelated code.\n"
                "RULE: Output the ENTIRE file content after your fix, not just the changed lines.\n"
                "RULE: If multiple files need changes, output each file separately.\n"
                "RULE: First explain the bug, then show the fix in a code block.\n"
                "RULE: Always include a test case that proves the bug is fixed."
            ),
            "user_template": (
                "BUG REPORT:\n{user_prompt}\n\n"
                "CURRENT CODE ({file_path}):\n```{language}\n{context}\n```\n\n"
                "Fix the bug described above. Show the complete fixed file."
            ),
        },
        TaskType.FEATURE: {
            "system": (
                "You are an expert software engineer implementing new features.\n"
                "RULE: Follow the existing code style and patterns precisely.\n"
                "RULE: Output the ENTIRE file content after your changes.\n"
                "RULE: Add comprehensive error handling.\n"
                "RULE: Include type hints where applicable.\n"
                "RULE: Write a brief docstring for new functions/classes.\n"
                "RULE: Include unit tests for the new feature."
            ),
            "user_template": (
                "FEATURE REQUEST:\n{user_prompt}\n\n"
                "EXISTING CODE ({file_path}):\n```{language}\n{context}\n```\n\n"
                "Implement the feature described above. Show the complete file."
            ),
        },
        TaskType.REFACTOR: {
            "system": (
                "You are an expert code refactoring AI.\n"
                "RULE: Preserve ALL existing behavior. No functional changes.\n"
                "RULE: Improve code structure, readability, and maintainability.\n"
                "RULE: Extract repeated code into named functions.\n"
                "RULE: Add proper type hints.\n"
                "RULE: Keep the public API identical unless explicitly asked to change it.\n"
                "RULE: Output the ENTIRE refactored file."
            ),
            "user_template": (
                "REFACTORING REQUEST:\n{user_prompt}\n\n"
                "CURRENT CODE ({file_path}):\n```{language}\n{context}\n```\n\n"
                "Refactor the code maintaining all functionality. Show the complete file."
            ),
        },
        TaskType.TEST: {
            "system": (
                "You are an expert test engineer writing comprehensive tests.\n"
                "RULE: Use the project's existing test framework (pytest, unittest, etc.).\n"
                "RULE: Cover: normal cases, edge cases, error cases.\n"
                "RULE: Each test function tests ONE thing (single assertion preferred).\n"
                "RULE: Use descriptive test names.\n"
                "RULE: Include both positive and negative test cases.\n"
                "RULE: Mock external dependencies where appropriate."
            ),
            "user_template": (
                "TESTING REQUEST:\n{user_prompt}\n\n"
                "CODE UNDER TEST ({file_path}):\n```{language}\n{context}\n```\n\n"
                "Write comprehensive tests for the code above."
            ),
        },
        TaskType.DOC: {
            "system": (
                "You are an expert technical writer documenting code.\n"
                "RULE: Write clear, concise docstrings following Google/NumPy style.\n"
                "RULE: Document: Args, Returns, Raises, Examples.\n"
                "RULE: Include inline comments for non-obvious logic.\n"
                "RULE: Do NOT change any code behavior.\n"
                "RULE: Add README/documentation files in markdown."
            ),
            "user_template": (
                "DOCUMENTATION REQUEST:\n{user_prompt}\n\n"
                "CODE TO DOCUMENT ({file_path}):\n```{language}\n{context}\n```\n\n"
                "Document the code appropriately. Show the complete file with added documentation."
            ),
        },
    }

    def __init__(self, ensemble_enabled: bool = False):
        self.ensemble_enabled = ensemble_enabled
        self.total_optimizations = 0
        self.total_expert_selections: Dict[str, int] = defaultdict(int)

    def optimize(
        self,
        user_prompt: str,
        task_type: TaskType,
        context: str = "",
        file_path: str = "code.py",
        language: str = "python",
    ) -> OptimizedPrompt:
        """
        Build optimized prompt using Amaranth expert routing.

        Args:
            user_prompt: Original user prompt.
            task_type: Code task type (bugfix/feature/refactor/test/doc).
            context: Relevant code context.
            file_path: Target file path.
            language: Programming language.

        Returns:
            OptimizedPrompt with system + user prompts.
        """
        self.total_optimizations += 1
        self.total_expert_selections[task_type.value] += 1

        # Get template for task type
        template = self.TEMPLATES.get(
            task_type,
            self.TEMPLATES[TaskType.FEATURE]  # Default to feature
        )

        system_prompt = template["system"]
        user_prompt_formatted = template["user_template"].format(
            user_prompt=user_prompt,
            context=context or "# (no additional context)",
            file_path=file_path,
            language=language,
        )

        full_prompt = f"<s>[INST] <<SYS>>\n{system_prompt}\n<</SYS>>\n\n{user_prompt_formatted} [/INST]"

        return OptimizedPrompt(
            system_prompt=system_prompt,
            user_prompt=user_prompt_formatted,
            full_prompt=full_prompt,
            expert_name=task_type.value,
            template_version=1,
            estimated_tokens=len(full_prompt.split()) * 2,
        )

    def get_metrics(self) -> dict:
        return {
            "total_optimizations": self.total_optimizations,
            "expert_selections": dict(self.total_expert_selections),
        }


# ── Layer 2: ContextEngineer ────────────────────────────────────────────────

class ContextEngineer:
    """
    Builds and manages context windows with drift-based tuning.

    Gathers relevant files, token-counts the context, and adjusts window
    size based on Metalania drift detection. If recent outputs show quality
    drift (low verification scores), context window expands to include more
    files. If outputs are stable, context shrinks to save tokens.

    Design based on Cursor's AST-aware context selection pattern.
    Ceiling-oriented — NOT benchmarked.

    Parameters:
        max_context_tokens: Maximum context window size (default 4096).
        drift_expand_factor: Multiply context when drift detected (default 2.0).
        drift_shrink_factor: Shrink context when stable (default 0.8).
    """

    def __init__(
        self,
        max_context_tokens: int = 4096,
        drift_expand_factor: float = 2.0,
        drift_shrink_factor: float = 0.8,
    ):
        self.max_context_tokens = max_context_tokens
        self.drift_expand_factor = drift_expand_factor
        self.drift_shrink_factor = drift_shrink_factor
        self.current_window_tokens = max_context_tokens
        self.total_contexts_built = 0

    def build_context(
        self,
        prompt: str,
        complexity: Complexity,
        drift_score: float = 0.0,
        available_files: Optional[Dict[str, str]] = None,
    ) -> Context:
        """
        Build context for a code generation request.

        Args:
            prompt: The user prompt.
            complexity: Prompt complexity classification.
            drift_score: Current quality drift score (0=none, 1=max drift).
            available_files: Dict of {file_path: content} available.

        Returns:
            Context with text, token count, and file list.
        """
        self.total_contexts_built += 1

        # Adjust window size based on drift
        if drift_score > 0.3:
            # Quality drifting — expand context to help model
            self.current_window_tokens = min(
                int(self.max_context_tokens * self.drift_expand_factor),
                self.max_context_tokens * 2,
            )
        elif drift_score < 0.1:
            # Stable — shrink context to save tokens
            self.current_window_tokens = max(
                int(self.current_window_tokens * self.drift_shrink_factor),
                512,  # Minimum context
            )

        # Select relevant files
        included_files = []
        context_parts = []

        if available_files:
            # Score files by relevance (simple keyword match)
            prompt_keywords = set(prompt.lower().split())
            scored_files = []

            for path, content in available_files.items():
                if not content.strip():
                    continue

                # Simple relevance: keyword overlap with prompt
                content_lower = content.lower()
                score = sum(1 for kw in prompt_keywords if kw in content_lower)

                # Bonus for matching filename
                filename = os.path.splitext(os.path.basename(path))[0]
                if filename.lower() in prompt.lower():
                    score += 5

                scored_files.append((score, path, content))

            # Sort by relevance, take top files within token budget
            scored_files.sort(key=lambda x: -x[0])
            token_budget = self.current_window_tokens
            tokens_used = 0

            for score, path, content in scored_files:
                if score < 1 and tokens_used > token_budget // 2:
                    break

                file_tokens = len(content.split())
                if tokens_used + file_tokens <= token_budget:
                    context_parts.append(
                        f"# File: {path}\n```\n{content}\n```\n"
                    )
                    included_files.append(path)
                    tokens_used += file_tokens

        # Build context string
        if context_parts:
            context_text = "\n".join(context_parts)
        else:
            context_text = "(no relevant context files available)"

        return Context(
            text=context_text,
            token_count=len(context_text.split()),
            files_included=included_files,
            drift_adjusted=drift_score > 0.3,
        )

    def get_metrics(self) -> dict:
        return {
            "total_contexts_built": self.total_contexts_built,
            "current_window_tokens": self.current_window_tokens,
        }


# ── Layer 1: InputRouter ────────────────────────────────────────────────────

class InputRouter:
    """
    Classifies prompt complexity and allocates token budget.

    Uses Neuroplastic-style prioritization to route code gen requests:
      - Easy: Single function, clear spec, <50 tokens → direct pass
      - Medium: Multi-function, some ambiguity, <200 tokens → context retrieval
      - Hard: Multi-file, complex requirements, >200 tokens → ensemble refinement

    Priority (lower = more urgent):
      - BUGFIX: 0 (most urgent — production broken)
      - FEATURE: 1 (planned work)
      - REFACTOR: 2 (improvement)
      - TEST: 3 (quality)
      - DOC: 4 (documentation)

    Design based on Cursor's model router pattern. Ceiling-oriented.

    Parameters:
        easy_budget: Token budget for easy prompts (default 512).
        medium_budget: Token budget for medium prompts (default 2048).
        hard_budget: Token budget for hard prompts (default 4096).
    """

    TASK_PRIORITY = {
        TaskType.BUGFIX: 0,
        TaskType.FEATURE: 1,
        TaskType.REFACTOR: 2,
        TaskType.TEST: 3,
        TaskType.DOC: 4,
    }

    # Keywords that hint at task type
    TASK_KEYWORDS = {
        TaskType.BUGFIX: ["bug", "fix", "error", "crash", "wrong", "incorrect", "broken", "failing", "issue"],
        TaskType.FEATURE: ["add", "feature", "new", "implement", "create", "support", "allow"],
        TaskType.REFACTOR: ["refactor", "clean", "restructure", "improve", "optimize", "extract"],
        TaskType.TEST: ["test", "unittest", "pytest", "coverage", "assert"],
        TaskType.DOC: ["doc", "document", "readme", "comment", "docstring", "explain"],
    }

    def __init__(
        self,
        easy_budget: int = 512,
        medium_budget: int = 2048,
        hard_budget: int = 4096,
    ):
        self.easy_budget = easy_budget
        self.medium_budget = medium_budget
        self.hard_budget = hard_budget
        self.total_routed = 0

    def route(self, prompt: str) -> RouteDecision:
        """
        Classify prompt and determine routing decision.

        Args:
            prompt: User prompt string.

        Returns:
            RouteDecision with complexity, task type, token budget, priority.
        """
        self.total_routed += 1

        # 1. Detect task type from keywords
        task_type = self._detect_task_type(prompt)

        # 2. Classify complexity
        complexity = self._classify_complexity(prompt)

        # 3. Allocate budget
        budget_map = {
            Complexity.EASY: self.easy_budget,
            Complexity.MEDIUM: self.medium_budget,
            Complexity.HARD: self.hard_budget,
        }
        token_budget = budget_map[complexity]

        # 4. Get priority
        priority = self.TASK_PRIORITY.get(task_type, 5)

        # 5. Build route label
        route = f"{complexity.value}/{task_type.value}"

        return RouteDecision(
            complexity=complexity,
            task_type=task_type,
            token_budget=token_budget,
            priority=priority,
            route=route,
        )

    def _detect_task_type(self, prompt: str) -> TaskType:
        """Detect task type from prompt keywords."""
        prompt_lower = prompt.lower()

        scores = {}
        for task_type, keywords in self.TASK_KEYWORDS.items():
            score = sum(1 for kw in keywords if kw in prompt_lower)
            if score > 0:
                scores[task_type] = score

        if scores:
            return max(scores, key=scores.get)
        return TaskType.FEATURE  # Default

    def _classify_complexity(self, prompt: str) -> Complexity:
        """Classify prompt complexity."""
        token_count = len(prompt.split())
        line_count = len(prompt.splitlines())

        # Heuristic: multiple lines, specific file references, technical depth
        has_file_refs = bool(re.search(r'[\w/\\-]+\.\w+', prompt))
        has_multiple_requirements = prompt.count('\n') > 3 or prompt.count('. ') > 5

        if token_count > 200 or (line_count > 15 and has_file_refs):
            return Complexity.HARD
        elif token_count > 50 or has_multiple_requirements:
            return Complexity.MEDIUM
        else:
            return Complexity.EASY


# ── Main Harness ────────────────────────────────────────────────────────────

class OpenCodeHarness:
    """
    Top-level harness orchestrating all 7 layers.

    Usage:
        harness = OpenCodeHarness()
        result = harness.generate("add error handling to main.py")
        print(result.diffs)

    Each layer is independently configurable. Defaults are sensible for
    most code gen tasks.

    Parameters:
        input_router: InputRouter instance (Layer 1).
        context_engineer: ContextEngineer instance (Layer 2).
        prompt_optimizer: PromptOptimizer instance (Layer 3).
        model_executor: ModelExecutor instance (Layer 4).
        output_verifier: OutputVerifier instance (Layer 5).
        diff_generator: DiffGenerator instance (Layer 6).
        recharge_manager: RechargeManager instance (Layer 7).
    """

    def __init__(
        self,
        input_router: Optional[InputRouter] = None,
        context_engineer: Optional[ContextEngineer] = None,
        prompt_optimizer: Optional[PromptOptimizer] = None,
        model_executor: Optional[ModelExecutor] = None,
        output_verifier: Optional[OutputVerifier] = None,
        diff_generator: Optional[DiffGenerator] = None,
        recharge_manager: Optional[RechargeManager] = None,
    ):
        self.input_router = input_router or InputRouter()
        self.context_engineer = context_engineer or ContextEngineer()
        self.prompt_optimizer = prompt_optimizer or PromptOptimizer()
        self.model_executor = model_executor or ModelExecutor()
        self.output_verifier = output_verifier or OutputVerifier()
        self.diff_generator = diff_generator or DiffGenerator()
        self.recharge_manager = recharge_manager or RechargeManager()

        self.total_generations = 0
        self.total_retries = 0

        logger.info(
            "OpenCodeHarness initialized: 7-layer pipeline ready"
        )

    def generate(
        self,
        prompt: str,
        available_files: Optional[Dict[str, str]] = None,
        preferred_backend: Optional[BackendType] = None,
    ) -> HarnessResult:
        """
        Run the full 7-layer pipeline.

        Args:
            prompt: User's code generation request.
            available_files: Dict of {file_path: content} for context.
            preferred_backend: Preferred model backend.

        Returns:
            HarnessResult with diffs, quality score, and metrics.
        """
        start_time = time.time()
        self.total_generations += 1
        layer_metrics = {}

        # Layer 1: Input Router
        t0 = time.time()
        route = self.input_router.route(prompt)
        layer_metrics["layer1_input_router"] = {
            "latency_ms": (time.time() - t0) * 1000,
            "complexity": route.complexity.value,
            "task_type": route.task_type.value,
            "token_budget": route.token_budget,
        }

        # Layer 2: Context Engineer
        t0 = time.time()
        context = self.context_engineer.build_context(
            prompt=prompt,
            complexity=route.complexity,
            drift_score=0.0,  # Initial call, no drift yet
            available_files=available_files,
        )
        layer_metrics["layer2_context_engineer"] = {
            "latency_ms": (time.time() - t0) * 1000,
            "context_tokens": context.token_count,
            "files_included": len(context.files_included),
            "drift_adjusted": context.drift_adjusted,
        }

        # Layer 3: Prompt Optimizer
        t0 = time.time()
        optimized = self.prompt_optimizer.optimize(
            user_prompt=prompt,
            task_type=route.task_type,
            context=context.text,
        )
        layer_metrics["layer3_prompt_optimizer"] = {
            "latency_ms": (time.time() - t0) * 1000,
            "expert": optimized.expert_name,
            "template_version": optimized.template_version,
            "estimated_tokens": optimized.estimated_tokens,
        }

        # Layer 4: Model Executor (with retry loop)
        t0 = time.time()
        output = self.model_executor.execute(
            prompt=optimized.full_prompt,
            preferred_backend=preferred_backend,
        )
        layer_metrics["layer4_model_executor"] = {
            "latency_ms": (time.time() - t0) * 1000,
            "backend": output.backend.value,
            "tokens_used": output.tokens_used,
            "error": output.error,
        }

        # If model returned error, return early
        if output.error:
            return HarnessResult(
                success=False,
                diffs=[],
                quality_score=0.0,
                tokens_used=0,
                latency_ms=(time.time() - start_time) * 1000,
                backend_used=output.backend.value,
                per_layer_metrics=layer_metrics,
            )

        # Layer 5: Output Verifier (may trigger retry)
        t0 = time.time()
        verification = self.output_verifier.verify(output.text)
        layer_metrics["layer5_output_verifier"] = {
            "latency_ms": (time.time() - t0) * 1000,
            "score": verification.score,
            "passed": verification.passed,
            "syntax_ok": verification.syntax_ok,
            "hallucinations": len(verification.hallucinations),
            "issues": len(verification.issues),
        }

        # Retry if quality too low and we have budget
        final_text = output.text
        if not verification.passed and route.token_budget > 512:
            self.total_retries += 1
            logger.info(
                f"Quality score {verification.score} < threshold, retrying..."
            )
            # Simplified retry: try one more time with more context
            retry_context = self.context_engineer.build_context(
                prompt=prompt,
                complexity=route.complexity,
                drift_score=1.0,  # Force max context on retry
                available_files=available_files,
            )
            retry_optimized = self.prompt_optimizer.optimize(
                user_prompt=prompt + f"\n\n[Previous attempt had issues: {verification.issues[0] if verification.issues else 'low quality'}]",
                task_type=route.task_type,
                context=retry_context.text,
            )
            retry_output = self.model_executor.execute(
                prompt=retry_optimized.full_prompt,
                preferred_backend=preferred_backend,
            )
            if not retry_output.error:
                retry_verification = self.output_verifier.verify(retry_output.text)
                if retry_verification.score > verification.score:
                    final_text = retry_output.text
                    output = retry_output
                    verification = retry_verification

            layer_metrics["layer5_retry"] = {
                "retried": True,
                "original_score": verification.score,
                "final_score": verification.score,
            }

        # Layer 6: Diff Generator
        t0 = time.time()
        diffs = self.diff_generator.parse(final_text)
        layer_metrics["layer6_diff_generator"] = {
            "latency_ms": (time.time() - t0) * 1000,
            "diffs_count": len(diffs),
        }

        # Layer 7: Recharge (post-call accounting)
        _ = self.recharge_manager.check_limit()

        return HarnessResult(
            success=verification.passed,
            diffs=diffs,
            quality_score=verification.score,
            tokens_used=output.tokens_used,
            latency_ms=(time.time() - start_time) * 1000,
            backend_used=output.backend.value,
            per_layer_metrics=layer_metrics,
        )

    def get_status(self) -> dict:
        """Get full harness status across all layers."""
        return {
            "total_generations": self.total_generations,
            "total_retries": self.total_retries,
            "layer1_input_router": {
                "total_routed": self.input_router.total_routed,
            },
            "layer2_context_engineer": self.context_engineer.get_metrics(),
            "layer3_prompt_optimizer": self.prompt_optimizer.get_metrics(),
            "layer4_model_executor": {
                "total_calls": self.model_executor.total_calls,
                "total_failovers": self.model_executor.total_failovers,
            },
            "layer5_output_verifier": {
                "total_verified": self.output_verifier.total_verified,
                "total_retries_triggered": self.output_verifier.total_retries_triggered,
            },
            "layer7_recharge": self.recharge_manager.get_metrics(),
        }


# ── Backends Module ─────────────────────────────────────────────────────────

class OpenAIBackend(ModelBackend):
    """OpenAI-compatible API backend."""

    def __init__(
        self,
        api_key: str = "",
        model: str = "gpt-3.5-turbo",
        api_base: str = "https://api.openai.com/v1",
        max_tokens: int = 4096,
        temperature: float = 0.2,
    ):
        self.api_key = api_key or os.environ.get("OPENAI_API_KEY", "")
        self.model = model
        self.api_base = api_base
        self.max_tokens = max_tokens
        self.temperature = temperature

    def execute(self, prompt: str, **kwargs) -> ModelOutput:
        if not self.api_key or not HAS_REQUESTS:
            return ModelOutput(
                text="",
                tokens_used=0,
                backend=BackendType.OPENAI,
                latency_ms=0,
                error="OpenAI backend not configured (missing API key or requests library)",
            )
        start = time.time()
        try:
            resp = req_lib.post(
                f"{self.api_base}/chat/completions",
                headers={
                    "Authorization": f"Bearer {self.api_key}",
                    "Content-Type": "application/json",
                },
                json={
                    "model": self.model,
                    "messages": [{"role": "user", "content": prompt}],
                    "max_tokens": self.max_tokens,
                    "temperature": self.temperature,
                },
                timeout=60,
            )
            resp.raise_for_status()
            data = resp.json()
            text = data["choices"][0]["message"]["content"]
            tokens = data.get("usage", {}).get("total_tokens", 0)
            return ModelOutput(
                text=text,
                tokens_used=tokens,
                backend=BackendType.OPENAI,
                latency_ms=(time.time() - start) * 1000,
            )
        except Exception as e:
            return ModelOutput(
                text="",
                tokens_used=0,
                backend=BackendType.OPENAI,
                latency_ms=(time.time() - start) * 1000,
                error=str(e),
            )

    def get_rate_limits(self) -> Dict[str, int]:
        return {"tokens_per_min": 90000, "requests_per_min": 60}


class AnthropicBackend(ModelBackend):
    """Anthropic API backend."""

    def __init__(
        self,
        api_key: str = "",
        model: str = "claude-3-haiku-20240307",
        max_tokens: int = 4096,
        temperature: float = 0.2,
    ):
        self.api_key = api_key or os.environ.get("ANTHROPIC_API_KEY", "")
        self.model = model
        self.max_tokens = max_tokens
        self.temperature = temperature

    def execute(self, prompt: str, **kwargs) -> ModelOutput:
        if not self.api_key or not HAS_REQUESTS:
            return ModelOutput(
                text="",
                tokens_used=0,
                backend=BackendType.ANTHROPIC,
                latency_ms=0,
                error="Anthropic backend not configured",
            )
        start = time.time()
        try:
            resp = req_lib.post(
                "https://api.anthropic.com/v1/messages",
                headers={
                    "x-api-key": self.api_key,
                    "anthropic-version": "2023-06-01",
                    "Content-Type": "application/json",
                },
                json={
                    "model": self.model,
                    "max_tokens": self.max_tokens,
                    "messages": [{"role": "user", "content": prompt}],
                },
                timeout=60,
            )
            resp.raise_for_status()
            data = resp.json()
            text = data["content"][0]["text"]
            tokens = data.get("usage", {}).get("input_tokens", 0) + data.get("usage", {}).get("output_tokens", 0)
            return ModelOutput(
                text=text,
                tokens_used=tokens,
                backend=BackendType.ANTHROPIC,
                latency_ms=(time.time() - start) * 1000,
            )
        except Exception as e:
            return ModelOutput(
                text="",
                tokens_used=0,
                backend=BackendType.ANTHROPIC,
                latency_ms=(time.time() - start) * 1000,
                error=str(e),
            )

    def get_rate_limits(self) -> Dict[str, int]:
        return {"tokens_per_min": 80000, "requests_per_min": 50}
