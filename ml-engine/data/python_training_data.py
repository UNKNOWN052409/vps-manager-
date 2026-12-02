"""
python_training_data.py — Curated Python dataset for micro-model training.

100+ hand-crafted Python examples covering:
  - Functions (math, string, list operations)
  - Classes (OOP patterns)
  - Control flow (if/else, loops)
  - Algorithms (sorting, searching, recursion)
  - Data structures (dict, set, list comprehensions)
  - Built-in functions (map, filter, lambda)

Each example is a valid Python expression or statement.
Dataset is ~3KB, tokenizes to ~3000 tokens — fits in 27K param model.
"""

# ── Functions: Math ─────────────────────────────────────────────────────────

FUNCTIONS_MATH = [
    "def add(a, b): return a + b",
    "def sub(a, b): return a - b",
    "def mul(a, b): return a * b",
    "def div(a, b): return a / b if b != 0 else 0",
    "def square(x): return x * x",
    "def cube(x): return x * x * x",
    "def power(base, exp): return base ** exp",
    "def sqrt(x): return x ** 0.5",
    "def abs_val(x): return x if x >= 0 else -x",
    "def negate(x): return -x",
    "def increment(x): return x + 1",
    "def decrement(x): return x - 1",
    "def double(x): return x * 2",
    "def half(x): return x / 2",
    "def mod(a, b): return a % b",
    "def is_even(n): return n % 2 == 0",
    "def is_odd(n): return n % 2 != 0",
    "def is_positive(x): return x > 0",
    "def is_negative(x): return x < 0",
    "def is_zero(x): return x == 0",
    "def sign(x): return 1 if x > 0 else -1 if x < 0 else 0",
    "def max_of_two(a, b): return a if a > b else b",
    "def min_of_two(a, b): return a if a < b else b",
    "def clamp(x, lo, hi): return max(lo, min(hi, x))",
    "def between(x, a, b): return a <= x <= b",
    "def factorial(n): return 1 if n <= 1 else n * factorial(n-1)",
    "def fib(n): return n if n <= 1 else fib(n-1) + fib(n-2)",
    "def sum_to(n): return n * (n + 1) // 2",
    "def triangle(n): return sum(range(1, n + 1))",
]

# ── Functions: String ───────────────────────────────────────────────────────

FUNCTIONS_STRING = [
    "def greet(name): return f'Hello, {name}!'",
    "def repeat(s, n): return s * n",
    "def concat(a, b): return a + b",
    "def strlen(s): return len(s)",
    "def first_char(s): return s[0] if s else ''",
    "def last_char(s): return s[-1] if s else ''",
    "def reverse_str(s): return s[::-1]",
    "def to_upper(s): return s.upper()",
    "def to_lower(s): return s.lower()",
    "def has_char(s, c): return c in s",
    "def count_char(s, c): return s.count(c)",
    "def starts_with(s, prefix): return s.startswith(prefix)",
    "def ends_with(s, suffix): return s.endswith(suffix)",
    "def strip_ws(s): return s.strip()",
    "def split_csv(s): return s.split(',')",
    "def join_with(sep, items): return sep.join(map(str, items))",
    "def replace_all(s, old, new): return s.replace(old, new)",
    "def is_palindrome(s): return s == s[::-1]",
    "def count_words(s): return len(s.split())",
    "def truncate(s, n): return s[:n] + '...' if len(s) > n else s",
]

# ── Functions: List ─────────────────────────────────────────────────────────

FUNCTIONS_LIST = [
    "def first(lst): return lst[0] if lst else None",
    "def last(lst): return lst[-1] if lst else None",
    "def list_len(lst): return len(lst)",
    "def list_sum(lst): return sum(lst)",
    "def list_avg(lst): return sum(lst) / len(lst) if lst else 0",
    "def list_max(lst): return max(lst)",
    "def list_min(lst): return min(lst)",
    "def list_sort(lst): return sorted(lst)",
    "def list_reverse(lst): return lst[::-1]",
    "def list_append(lst, x): lst.append(x); return lst",
    "def list_contains(lst, x): return x in lst",
    "def list_count(lst, x): return lst.count(x)",
    "def list_unique(lst): return list(set(lst))",
    "def list_extend(a, b): return a + b",
    "def list_slice(lst, i, j): return lst[i:j]",
    "def list_map(fn, items): return [fn(x) for x in items]",
    "def list_filter(fn, items): return [x for x in items if fn(x)]",
    "def list_zip(a, b): return list(zip(a, b))",
    "def list_flatten(lst): return [x for sub in lst for x in sub]",
    "def list_chunk(lst, n): return [lst[i:i+n] for i in range(0, len(lst), n)]",
]

# ── Functions: Dict ─────────────────────────────────────────────────────────

FUNCTIONS_DICT = [
    "def dict_keys(d): return list(d.keys())",
    "def dict_values(d): return list(d.values())",
    "def dict_items(d): return list(d.items())",
    "def dict_has(d, k): return k in d",
    "def dict_get(d, k, default=None): return d.get(k, default)",
    "def merge_dicts(a, b): return {**a, **b}",
    "def invert_dict(d): return {v: k for k, v in d.items()}",
    "def dict_length(d): return len(d)",
    "def dict_update(d, k, v): d[k] = v; return d",
    "def dict_pop(d, k): return d.pop(k, None)",
]

# ── Classes ─────────────────────────────────────────────────────────────────

CLASSES = [
    "class Point:\n    def __init__(self, x, y): self.x = x; self.y = y\n    def dist(self): return (self.x**2 + self.y**2)**0.5\n    def move(self, dx, dy): self.x += dx; self.y += dy",
    "class Rectangle:\n    def __init__(self, w, h): self.w = w; self.h = h\n    def area(self): return self.w * self.h\n    def perim(self): return 2 * (self.w + self.h)",
    "class Counter:\n    def __init__(self): self.n = 0\n    def inc(self): self.n += 1\n    def dec(self): self.n -= 1\n    def val(self): return self.n\n    def reset(self): self.n = 0",
    "class Stack:\n    def __init__(self): self.items = []\n    def push(self, x): self.items.append(x)\n    def pop(self): return self.items.pop() if self.items else None\n    def peek(self): return self.items[-1] if self.items else None\n    def empty(self): return len(self.items) == 0",
    "class Queue:\n    def __init__(self): self.items = []\n    def enq(self, x): self.items.append(x)\n    def deq(self): return self.items.pop(0) if self.items else None\n    def empty(self): return len(self.items) == 0\n    def size(self): return len(self.items)",
    "class Person:\n    def __init__(self, name, age): self.name = name; self.age = age\n    def greet(self): return f'Hi, I am {self.name}'\n    def birthday(self): self.age += 1\n    def is_adult(self): return self.age >= 18",
    "class Dog:\n    def __init__(self, name): self.name = name\n    def bark(self): return f'{self.name} says woof!'\n    def sit(self): return f'{self.name} sits down'",
    "class Circle:\n    def __init__(self, r): self.r = r\n    def area(self): return 3.14159 * self.r * self.r\n    def circ(self): return 2 * 3.14159 * self.r",
]

# ── Control Flow ────────────────────────────────────────────────────────────

CONTROL_FLOW = [
    "def classify_age(age): return 'child' if age < 13 else 'teen' if age < 18 else 'adult'",
    "def max_of_three(a, b, c): return max(a, b, c)",
    "def min_of_three(a, b, c): return min(a, b, c)",
    "def to_grade(score): return 'A' if score >= 90 else 'B' if score >= 80 else 'C' if score >= 70 else 'D' if score >= 60 else 'F'",
    "def count_positives(lst): return sum(1 for x in lst if x > 0)",
    "def count_negatives(lst): return sum(1 for x in lst if x < 0)",
    "def all_positive(lst): return all(x > 0 for x in lst)",
    "def any_positive(lst): return any(x > 0 for x in lst)",
    "def count_even(lst): return sum(1 for x in lst if x % 2 == 0)",
    "def count_odd(lst): return sum(1 for x in lst if x % 2 != 0)",
]

# ── Loop Patterns ───────────────────────────────────────────────────────────

LOOPS = [
    "def countdown(n):\n    for i in range(n, 0, -1): print(i)",
    "def repeat_print(s, n):\n    for _ in range(n): print(s)",
    "def range_sum(a, b): return sum(range(a, b + 1))",
    "def even_numbers(n): return [x for x in range(n) if x % 2 == 0]",
    "def odd_numbers(n): return [x for x in range(n) if x % 2 != 0]",
    "def squares(n): return [x * x for x in range(n)]",
    "def cubes(n): return [x * x * x for x in range(n)]",
    "def multiples_of(n, limit): return [x * n for x in range(1, limit // n + 1)]",
    "def divisors(n): return [x for x in range(1, n + 1) if n % x == 0]",
    "def prime_factors(n):\n    factors = []\n    d = 2\n    while d * d <= n:\n        while n % d == 0:\n            factors.append(d)\n            n //= d\n        d += 1\n    if n > 1: factors.append(n)\n    return factors",
]

# ── Built-in Patterns ──────────────────────────────────────────────────────

BUILTINS = [
    "def double_all(lst): return list(map(lambda x: x * 2, lst))",
    "def square_all(lst): return list(map(lambda x: x * x, lst))",
    "def only_positive(lst): return list(filter(lambda x: x > 0, lst))",
    "def only_even(lst): return list(filter(lambda x: x % 2 == 0, lst))",
    "def add_pairs(a, b): return list(map(lambda x, y: x + y, a, b))",
    "def to_strings(lst): return list(map(str, lst))",
    "def lengths(lst): return list(map(len, lst))",
    "def sorted_desc(lst): return sorted(lst, reverse=True)",
    "def sorted_by_len(lst): return sorted(lst, key=len)",
    "def enumerate_list(lst): return list(enumerate(lst))",
]

# ── Recursion ───────────────────────────────────────────────────────────────

RECURSION = [
    "def rec_sum(n): return 0 if n <= 0 else n + rec_sum(n - 1)",
    "def rec_pow(b, e): return 1 if e == 0 else b * rec_pow(b, e - 1)",
    "def rec_len(lst): return 0 if not lst else 1 + rec_len(lst[1:])",
    "def rec_max(lst): return lst[0] if len(lst) == 1 else max(lst[0], rec_max(lst[1:]))",
    "def rec_reverse(lst): return [] if not lst else rec_reverse(lst[1:]) + [lst[0]]",
    "def rec_gcd(a, b): return a if b == 0 else rec_gcd(b, a % b)",
    "def rec_factor(n): return [1] if n == 1 else [n] + rec_factor(n - 1)",
]

# ── Simple Algorithms ───────────────────────────────────────────────────────

ALGORITHMS = [
    "def linear_search(lst, x):\n    for i, v in enumerate(lst):\n        if v == x: return i\n    return -1",
    "def binary_search(arr, x):\n    lo, hi = 0, len(arr) - 1\n    while lo <= hi:\n        mid = (lo + hi) // 2\n        if arr[mid] == x: return mid\n        elif arr[mid] < x: lo = mid + 1\n        else: hi = mid - 1\n    return -1",
    "def bubble_sort(lst):\n    n = len(lst)\n    for i in range(n):\n        for j in range(0, n - i - 1):\n            if lst[j] > lst[j + 1]:\n                lst[j], lst[j + 1] = lst[j + 1], lst[j]\n    return lst",
    "def selection_sort(lst):\n    n = len(lst)\n    for i in range(n):\n        min_idx = i\n        for j in range(i + 1, n):\n            if lst[j] < lst[min_idx]: min_idx = j\n        lst[i], lst[min_idx] = lst[min_idx], lst[i]\n    return lst",
    "def is_sorted(lst): return all(lst[i] <= lst[i + 1] for i in range(len(lst) - 1))",
    "def unique(lst): return list(dict.fromkeys(lst))",
    "def intersect(a, b): return [x for x in a if x in b]",
    "def union(a, b): return list(set(a) | set(b))",
    "def difference(a, b): return [x for x in a if x not in b]",
    "def symmetric_diff(a, b): return [x for x in a if x not in b] + [x for x in b if x not in a]",
]

# ── All Categories ──────────────────────────────────────────────────────────

ALL_CATEGORIES = {
    "math": FUNCTIONS_MATH,
    "string": FUNCTIONS_STRING,
    "list": FUNCTIONS_LIST,
    "dict": FUNCTIONS_DICT,
    "classes": CLASSES,
    "control": CONTROL_FLOW,
    "loops": LOOPS,
    "builtins": BUILTINS,
    "recursion": RECURSION,
    "algorithms": ALGORITHMS,
}

def validate_example(ex: str) -> bool:
    """Validate a single example."""
    if len(ex) < 5 or len(ex) > 2000:
        return False
    try:
        compile(ex, '<test>', 'exec')
        return True
    except SyntaxError:
        return False


def get_dataset(validate: bool = True) -> list:
    """Return all examples as a flat list, optionally validated."""
    all_examples = []
    seen = set()
    for cat, examples in ALL_CATEGORIES.items():
        for ex in examples:
            norm = ex.strip()
            if norm in seen:
                continue
            seen.add(norm)
            if validate and not validate_example(ex):
                continue
            all_examples.append(ex)
    return all_examples

def get_category(name: str) -> list:
    """Get examples for a specific category."""
    return ALL_CATEGORIES.get(name, [])

if __name__ == "__main__":
    examples = get_dataset()
    print(f"Total examples: {len(examples)}")
    total_bytes = sum(len(e) for e in examples)
    print(f"Total bytes: {total_bytes}")
    print(f"Categories: {list(ALL_CATEGORIES.keys())}")
    for cat, exs in ALL_CATEGORIES.items():
        print(f"  {cat}: {len(exs)} examples")
    print()
    for ex in examples[:5]:
        print(f"  {ex[:60]}")
    print("  ...")
    for ex in examples[-3:]:
        print(f"  {ex[:60] if len(ex)>60 else ex}")
