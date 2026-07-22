"""
build_code_dataset.py — Generate 500+ Python code examples with bodies.
"""
import sys, os, math
sys.path.insert(0, os.path.join(os.path.dirname(__file__), '..'))
import logging
logging.basicConfig(level=logging.WARNING)
from model.micro_model import ByteTokenizer

def make_datasets():
    """Generate all function datasets."""
    M = [
        ('add', 'a, b', 'a + b'),
        ('sub', 'a, b', 'a - b'),
        ('mul', 'a, b', 'a * b'),
        ('div', 'a, b', 'a / b if b != 0 else 0'),
        ('mod', 'a, b', 'a % b'),
        ('power', 'base, exp', 'base ** exp'),
        ('sqrt', 'x', 'x ** 0.5'),
        ('square', 'x', 'x * x'),
        ('cube', 'x', 'x * x * x'),
        ('double', 'x', 'x * 2'),
        ('triple', 'x', 'x * 3'),
        ('half', 'x', 'x / 2'),
        ('negate', 'x', '-x'),
        ('increment', 'x', 'x + 1'),
        ('decrement', 'x', 'x - 1'),
        ('abs_val', 'x', 'x if x >= 0 else -x'),
        ('max_of_two', 'a, b', 'a if a > b else b'),
        ('min_of_two', 'a, b', 'a if a < b else b'),
        ('clamp', 'x, lo, hi', 'max(lo, min(hi, x))'),
        ('sign', 'x', '1 if x > 0 else -1 if x < 0 else 0'),
        ('is_even', 'n', 'n % 2 == 0'),
        ('is_odd', 'n', 'n % 2 != 0'),
        ('is_positive', 'x', 'x > 0'),
        ('is_negative', 'x', 'x < 0'),
        ('is_zero', 'x', 'x == 0'),
        ('sum_to_n', 'n', 'n * (n + 1) // 2'),
        ('gcd', 'a, b', 'a if b == 0 else gcd(b, a % b)'),
        ('lcm', 'a, b', 'a * b // gcd(a, b)'),
        ('factorial', 'n', '1 if n <= 1 else n * factorial(n - 1)'),
        ('fibonacci', 'n', 'n if n <= 1 else fibonacci(n - 1) + fibonacci(n - 2)'),
        ('avg', 'a, b', '(a + b) / 2'),
        ('avg3', 'a, b, c', '(a + b + c) / 3'),
        ('sum3', 'a, b, c', 'a + b + c'),
        ('sum4', 'a, b, c, d', 'a + b + c + d'),
        ('prod', 'a, b', 'a * b'),
        ('prod3', 'a, b, c', 'a * b * c'),
        ('mean', 'lst', 'sum(lst) / len(lst) if lst else 0'),
        ('range_sum', 'a, b', 'sum(range(a, b+1))'),
        ('divisors', 'n', '[x for x in range(1, n+1) if n % x == 0]'),
        ('is_perfect_square', 'n', 'int(n**0.5)**2 == n'),
        ('digit_sum', 'n', 'sum(int(d) for d in str(n))'),
        ('digit_count', 'n', 'len(str(abs(n)))'),
        ('reverse_int', 'n', 'int(str(n)[::-1])'),
        ('is_palindrome_int', 'n', 'str(n) == str(n)[::-1]'),
        ('multiple', 'n, m', 'n % m == 0'),
    ]
    
    S = [
        ('reverse_str', 's', 's[::-1]'),
        ('count_vowels', 's', 'sum(1 for c in s.lower() if c in "aeiou")'),
        ('count_words', 's', 'len(s.split())'),
        ('count_chars', 's', 'len(s)'),
        ('is_palindrome', 's', 's == s[::-1]'),
        ('to_upper', 's', 's.upper()'),
        ('to_lower', 's', 's.lower()'),
        ('capitalize', 's', 's.capitalize()'),
        ('has_substring', 's, sub', 'sub in s'),
        ('truncate', 's, n', 's[:n] + "..." if len(s) > n else s'),
        ('first_char', 's', 's[0] if s else ""'),
        ('last_char', 's', 's[-1] if s else ""'),
        ('remove_spaces', 's', 's.replace(" ", "")'),
        ('replace_spaces', 's', 's.replace(" ", "_")'),
        ('count_digits', 's', 'sum(1 for c in s if c.isdigit())'),
        ('count_letters', 's', 'sum(1 for c in s if c.isalpha())'),
        ('is_uppercase', 's', 's.isupper()'),
        ('is_lowercase', 's', 's.islower()'),
        ('is_alpha', 's', 's.isalpha()'),
        ('is_digit', 's', 's.isdigit()'),
        ('is_alnum', 's', 's.isalnum()'),
        ('repeat_str', 's, n', 's * n'),
        ('swap_case', 's', 's.swapcase()'),
        ('strip_ws', 's', 's.strip()'),
        ('count_substr', 's, sub', 's.count(sub)'),
        ('find_first', 's, sub', 's.find(sub)'),
        ('find_last', 's, sub', 's.rfind(sub)'),
        ('starts_with', 's, prefix', 's.startswith(prefix)'),
        ('ends_with', 's, suffix', 's.endswith(suffix)'),
    ]
    
    L = [
        ('list_sum', 'lst', 'sum(lst)'),
        ('list_avg', 'lst', 'sum(lst) / len(lst) if lst else 0'),
        ('list_max', 'lst', 'max(lst)'),
        ('list_min', 'lst', 'min(lst)'),
        ('list_reverse', 'lst', 'lst[::-1]'),
        ('list_sorted', 'lst', 'sorted(lst)'),
        ('list_unique', 'lst', 'list(set(lst))'),
        ('first_elem', 'lst', 'lst[0] if lst else None'),
        ('last_elem', 'lst', 'lst[-1] if lst else None'),
        ('list_length', 'lst', 'len(lst)'),
        ('count_elem', 'lst, x', 'lst.count(x)'),
        ('list_contains', 'lst, x', 'x in lst'),
        ('index_of', 'lst, x', 'lst.index(x) if x in lst else -1'),
        ('even_numbers', 'n', '[x for x in range(n) if x % 2 == 0]'),
        ('odd_numbers', 'n', '[x for x in range(n) if x % 2 != 0]'),
        ('squares', 'n', '[x*x for x in range(n)]'),
        ('list_take', 'lst, n', 'lst[:n]'),
        ('list_drop', 'lst, n', 'lst[n:]'),
        ('filter_even', 'lst', '[x for x in lst if x % 2 == 0]'),
        ('filter_odd', 'lst', '[x for x in lst if x % 2 != 0]'),
        ('filter_positive', 'lst', '[x for x in lst if x > 0]'),
        ('filter_negative', 'lst', '[x for x in lst if x < 0]'),
        ('filter_nonzero', 'lst', '[x for x in lst if x != 0]'),
        ('map_square', 'lst', '[x*x for x in lst]'),
        ('map_cube', 'lst', '[x*x*x for x in lst]'),
        ('map_double', 'lst', '[x*2 for x in lst]'),
        ('map_abs', 'lst', '[abs(x) for x in lst]'),
        ('list_intersection', 'a, b', '[x for x in a if x in b]'),
        ('list_union', 'a, b', 'list(set(a) | set(b))'),
    ]
    
    D = [
        ('merge_dicts', 'a, b', '{**a, **b}'),
        ('invert_dict', 'd', '{v: k for k, v in d.items()}'),
        ('dict_keys', 'd', 'list(d.keys())'),
        ('dict_values', 'd', 'list(d.values())'),
        ('dict_items', 'd', 'list(d.items())'),
        ('dict_has_key', 'd, k', 'k in d'),
        ('dict_length', 'd', 'len(d)'),
    ]
    
    Misc = [
        ('greet', 'name', '"Hello " + name'),
        ('farewell', 'name', 'f"Goodbye {name}"'),
        ('to_int', 's', 'int(s)'),
        ('to_float', 's', 'float(s)'),
        ('to_str', 'x', 'str(x)'),
        ('to_bool', 'x', 'bool(x)'),
        ('to_list', 's', 'list(s)'),
        ('to_set', 's', 'set(s)'),
        ('header', 'text', 'f"=== {text} ==="'),
        ('bullet', 'text', 'f"  - {text}"'),
        ('line', 'n', '"-" * n'),
    ]
    
    return M, S, L, D, Misc


def generate_examples():
    """Generate 500+ validated Python function definitions."""
    M, S, L, D, Misc = make_datasets()
    
    all_funcs = []
    for cat in [M, S, L, D, Misc]:
        all_funcs.extend(cat)
    
    examples = []
    
    # Each function as "def name(args): return body"
    for name, args, body in all_funcs:
        examples.append(f'def {name}({args}): return {body}')
    
    # Variations with _v2 to increase pattern density
    for name, args, body in all_funcs:
        examples.append(f'def {name}_v2({args}): return {body}')
    
    # Conditional wrappers
    for name, args, body in all_funcs[:80]:
        if 'if' not in body:
            examples.append(f'def {name}_if({args}): return {body} if True else None')
    
    # Multi-line functions
    multi = [
        'def factorial_iter(n):\n    result = 1\n    for i in range(2, n + 1):\n        result *= i\n    return result',
        'def fib_iter(n):\n    a, b = 0, 1\n    for _ in range(n):\n        a, b = b, a + b\n    return a',
        'def is_prime(n):\n    if n < 2: return False\n    for i in range(2, int(n**0.5) + 1):\n        if n % i == 0: return False\n    return True',
        'def linear_search(arr, x):\n    for i, v in enumerate(arr):\n        if v == x: return i\n    return -1',
        'def binary_search(arr, x):\n    lo, hi = 0, len(arr) - 1\n    while lo <= hi:\n        mid = (lo + hi) // 2\n        if arr[mid] == x: return mid\n        elif arr[mid] < x: lo = mid + 1\n        else: hi = mid - 1\n    return -1',
        'def bubble_sort(arr):\n    n = len(arr)\n    for i in range(n):\n        for j in range(0, n - i - 1):\n            if arr[j] > arr[j + 1]:\n                arr[j], arr[j + 1] = arr[j + 1], arr[j]\n    return arr',
        'def selection_sort(arr):\n    for i in range(len(arr)):\n        m = i\n        for j in range(i + 1, len(arr)):\n            if arr[j] < arr[m]: m = j\n        arr[i], arr[m] = arr[m], arr[i]\n    return arr',
        'def insertion_sort(arr):\n    for i in range(1, len(arr)):\n        key = arr[i]\n        j = i - 1\n        while j >= 0 and arr[j] > key:\n            arr[j + 1] = arr[j]\n            j -= 1\n        arr[j + 1] = key\n    return arr',
        'def count_occurrences(arr, x):\n    count = 0\n    for v in arr:\n        if v == x:\n            count += 1\n    return count',
    ]
    examples.extend(multi)
    
    # Classes
    classes = [
        'class Stack:\n    def __init__(self): self.items = []\n    def push(self, x): self.items.append(x)\n    def pop(self): return self.items.pop() if self.items else None\n    def peek(self): return self.items[-1] if self.items else None\n    def empty(self): return len(self.items) == 0',
        'class Queue:\n    def __init__(self): self.items = []\n    def enqueue(self, x): self.items.append(x)\n    def dequeue(self): return self.items.pop(0) if self.items else None\n    def empty(self): return len(self.items) == 0',
        'class Counter:\n    def __init__(self): self.n = 0\n    def inc(self, x=1): self.n += x\n    def dec(self, x=1): self.n -= x\n    def reset(self): self.n = 0',
        'class Rectangle:\n    def __init__(self, w, h): self.w = w; self.h = h\n    def area(self): return self.w * self.h\n    def perimeter(self): return 2 * (self.w + self.h)\n    def is_square(self): return self.w == self.h',
        'class Circle:\n    def __init__(self, r): self.r = r\n    def area(self): return 3.14159 * self.r * self.r\n    def circumference(self): return 2 * 3.14159 * self.r',
    ]
    examples.extend(classes)
    
    return examples


def validate_and_save():
    """Validate all examples, deduplicate, save."""
    tok = ByteTokenizer()
    
    raw = generate_examples()
    
    # Validate
    valid = []
    invalid = 0
    seen = set()
    for ex in raw:
        if ex in seen:
            continue
        seen.add(ex)
        try:
            compile(ex, '<test>', 'exec')
            valid.append(ex)
        except SyntaxError:
            invalid += 1
    
    valid.sort()
    
    # Write
    out = []
    out.append('# Auto-generated code dataset')
    out.append(f'# Total: {len(valid)} valid examples ({invalid} invalid rejected)')
    out.append('')
    out.append('')
    out.append('CODE_DATASET = [')
    for ex in valid:
        # Proper escaping for Python string literal
        escaped = ex.replace('\\', '\\\\').replace("'", "\\'").replace('\n', '\\n')
        out.append(f"    '{escaped}',")
    out.append(']')
    out.append('')
    out.append(f'# Total: {len(valid)} examples')
    
    path = os.path.join(os.path.dirname(__file__), 'code_dataset.py')
    with open(path, 'w', encoding='utf-8') as f:
        f.write('\n'.join(out))
    
    print(f'Generated {len(valid)} valid Python examples -> {path}')
    print(f'Rejected {invalid} invalid')
    
    total_bytes = sum(len(ex) for ex in valid)
    print(f'Total size: {total_bytes/1024:.0f} KB')
    print(f'Avg length: {total_bytes/len(valid):.0f} chars')
    
    all_ids = []
    for ex in valid:
        ids = tok.encode(ex, add_bos=True, add_eos=False)
        all_ids.append(len(ids))
    print(f'Avg tokens: {sum(all_ids)/len(all_ids):.0f}')
    print(f'Max tokens: {max(all_ids)}')
    print(f'Total tokens: {sum(all_ids):,}')


if __name__ == '__main__':
    validate_and_save()
