"""
train_micro_v2.py — Train 92K model on 319 examples with PyTorch GPU.
"""
import sys, os, time, json, math, logging
logging.basicConfig(level=logging.INFO, format="%(message)s")
sys.path.insert(0, os.path.join(os.path.dirname(__file__), '..'))
sys.path.insert(0, os.path.join(os.path.dirname(__file__), '..', 'data'))

import numpy as np
import torch
import torch.nn as nn
import torch.nn.functional as F

from model.micro_model import MicroLM, MicroConfig, ByteTokenizer
from data.code_dataset import CODE_DATASET

print("="*60)
print("TRAIN MICRO V2 — GPU training, 319 examples, no EOS")
print("="*60)

print(f"\nDataset: {len(CODE_DATASET)} examples")

tok = ByteTokenizer()

# Tokenize WITHOUT EOS
max_length = 128
all_ids = []
for text in CODE_DATASET:
    ids = tok.encode(text, add_bos=True, add_eos=False)
    if len(ids) > max_length - 1:
        ids = ids[:max_length - 1]
    if len(ids) >= 5:
        all_ids.append(ids)

print(f"Valid sequences: {len(all_ids)}")
print(f"Total tokens: {sum(len(x) for x in all_ids):,}")

# Build torch model
device = torch.device('cuda' if torch.cuda.is_available() else 'cpu')
D, H, hd, V, n_exp = 64, 4, 16, 258, 2

class TorchRMSNorm(nn.Module):
    def __init__(self):
        super().__init__()
        self.weight = nn.Parameter(torch.ones(D))
    def forward(self, x):
        rms = torch.sqrt(x.float().pow(2).mean(-1, keepdim=True) + 1e-6)
        return (x.float() / rms * self.weight).to(x.dtype)

class TorchAttn(nn.Module):
    def __init__(self):
        super().__init__()
        self.q = nn.Linear(D, D, bias=False); self.k = nn.Linear(D, hd, bias=False)
        self.v = nn.Linear(D, hd, bias=False); self.o = nn.Linear(D, D, bias=False)
    def forward(self, x):
        B,T,_=x.shape
        q=self.q(x).reshape(B,T,H,hd).transpose(1,2)
        k=self.k(x).reshape(B,T,1,hd).repeat(1,1,H,1).transpose(1,2)
        v=self.v(x).reshape(B,T,1,hd).repeat(1,1,H,1).transpose(1,2)
        a=F.softmax(((q@k.transpose(-2,-1))*(hd**-0.5)).masked_fill(torch.triu(torch.ones(T,T,device=x.device),1).bool(),-1e9).float(),dim=-1).to(x.dtype)
        return self.o((a@v).transpose(1,2).reshape(B,T,D))

class TorchMoE(nn.Module):
    def __init__(self):
        super().__init__()
        self.w1=nn.ModuleList([nn.Linear(D,4*D,bias=False) for _ in range(2)])
        self.w2=nn.ModuleList([nn.Linear(4*D,D,bias=False) for _ in range(2)])
        self.g=nn.Linear(D,2,bias=False)
    def forward(self,x):
        g=F.softmax(self.g(x).float(),dim=-1)[:,:,0:1].to(x.dtype)
        return self.w2[0](F.gelu(self.w1[0](x)))*g

class TorchBlock(nn.Module):
    def __init__(self):
        super().__init__()
        self.an=TorchRMSNorm(); self.attn=TorchAttn()
        self.fn=TorchRMSNorm(); self.ffn=TorchMoE()
    def forward(self,x):
        x=x+self.attn(self.an(x)); x=x+self.ffn(self.fn(x)); return x

class TorchModel(nn.Module):
    def __init__(self):
        super().__init__()
        self.emb=nn.Embedding(V,D); self.blk=TorchBlock(); self.fn=TorchRMSNorm()
    def forward(self,x):
        x=self.emb(x); x=self.blk(x); x=self.fn(x); return x@self.emb.weight.T

model = TorchModel().to(device)
n_params = sum(p.numel() for p in model.parameters())
print(f"Model: {n_params:,} params on {device}")

# Train
optimizer = torch.optim.AdamW(model.parameters(), lr=3e-4, weight_decay=0.01)
epochs = 300
batch_size = 32

t0 = time.time()
losses = []

for epoch in range(epochs):
    np.random.seed(epoch)
    idx = np.random.permutation(len(all_ids))
    epoch_loss = 0.0
    nb = 0
    
    for start in range(0, len(idx), batch_size):
        bi = idx[start:start+batch_size]
        batch = [all_ids[i] for i in bi]
        ml = max(len(x) for x in batch)
        x = torch.zeros((len(batch), ml), dtype=torch.long, device=device)
        y = torch.full((len(batch), ml-1), -100, dtype=torch.long, device=device)
        for i, ids in enumerate(batch):
            x[i,:len(ids)] = torch.tensor(ids, dtype=torch.long)
            if len(ids) > 1:
                y[i,:len(ids)-1] = torch.tensor(ids[1:], dtype=torch.long)
        
        optimizer.zero_grad()
        logits = model(x)
        loss = F.cross_entropy(logits[:,:-1,:].reshape(-1,V), y.reshape(-1), ignore_index=-100)
        loss.backward()
        torch.nn.utils.clip_grad_norm_(model.parameters(), 1.0)
        optimizer.step()
        epoch_loss += loss.item()
        nb += 1
    
    avg_loss = epoch_loss / max(nb, 1)
    losses.append(avg_loss)
    if epoch % 20 == 0 or epoch == epochs - 1:
        dt = time.time() - t0
        print(f"  Epoch {epoch:3d}: loss = {avg_loss:.4f} ({dt:.0f}s)")

t1 = time.time()
print(f"Training: {t1-t0:.1f}s total")
print(f"Loss: {losses[0]:.4f} -> {losses[-1]:.4f}")

# Save torch weights
os.makedirs('ml-engine/models', exist_ok=True)
torch.save(model.state_dict(), 'ml-engine/models/micro_v2_torch.pt')
print(f"Saved: ml-engine/models/micro_v2_torch.pt")

# Export to numpy
model.cpu()
nconfig = MicroConfig(dim=D, n_layers=1, n_heads=H, n_experts=n_exp, n_active_experts=1)
nm = MicroLM(nconfig)
sd = model.state_dict()
nm.token_embedding[:] = sd['emb.weight'].numpy()
nm.block.attn_norm.weight[:] = sd['blk.an.weight'].numpy()
nm.block.attn.q_proj[:] = sd['blk.attn.q.weight'].numpy().T
nm.block.attn.k_proj[:] = sd['blk.attn.k.weight'].numpy().T
nm.block.attn.v_proj[:] = sd['blk.attn.v.weight'].numpy().T
nm.block.attn.o_proj[:] = sd['blk.attn.o.weight'].numpy().T
nm.block.ffn_norm.weight[:] = sd['blk.fn.weight'].numpy()
nm.block.ffn.w1[0][:] = sd['blk.ffn.w1.0.weight'].numpy().T
nm.block.ffn.w2[0][:] = sd['blk.ffn.w2.0.weight'].numpy().T
nm.block.ffn.gate[:] = sd['blk.ffn.g.weight'].numpy().T
nm.final_norm.weight[:] = sd['fn.weight'].numpy()

# Verify
test_in = np.array([[256, 100, 101, 102, 32, 102, 111, 111, 40, 41, 58]])
with torch.no_grad():
    t_out = model(torch.from_numpy(test_in).long()).numpy()
n_out = nm.forward(test_in)
diff = np.abs(t_out - n_out).max()
print(f"Weight transfer diff: {diff:.6f} {'OK' if diff < 0.1 else 'FIX NEEDED'}")

nm.save_weights('ml-engine/models/micro_v2_trained.npz')
print(f"Saved: ml-engine/models/micro_v2_trained.npz")

# ── Test generation ──
print()
print("--- Code Generation Test ---")

def generate(model_np, prompt, temp=0.3, topk=5, max_new=30):
    ids_list = tok.encode(prompt, add_bos=True, add_eos=False)[:48]
    valid = list(range(256))
    gen_ids = list(ids_list)
    for _ in range(max_new):
        inp = np.array([gen_ids + [0]*(64-len(gen_ids))]) if len(gen_ids) < 64 else np.array([gen_ids[:64]])
        l = model_np.forward(inp)
        last = l[0, min(len(gen_ids)-1, 63), :]
        last[257] = -999.0
        probs = np.exp(last / temp); probs /= probs.sum()
        tk_idx = np.argpartition(-probs, topk)[:topk]
        tk_probs = probs[tk_idx]; tk_probs /= tk_probs.sum()
        chosen = int(np.random.choice(tk_idx, p=tk_probs))
        gen_ids.append(chosen)
        if chosen == 257: break
    return tok.decode(gen_ids)

test_prompts = [
    'def factorial(n):',
    'def fibonacci(n):',
    'def is_prime(n):',
    'def gcd(a, b):',
    'def reverse_str(s):',
    'def list_sum(lst):',
    'def is_even(n):',
    'def squares(n):',
    'class Stack:',
    'def count_vowels(s):',
]

n_compile = 0
for prompt in test_prompts:
    out = generate(nm, prompt)
    try:
        compile(out, '<test>', 'exec')
        n_compile += 1
        print(f"  OK {prompt}")
        print(f"     {out[:80]}")
    except SyntaxError as e:
        print(f"  NO {prompt}")
        print(f"     {out[:80]}")

print(f"\nCompile rate: {n_compile}/{len(test_prompts)}")
print(f"Loss: {losses[0]:.2f} -> {losses[-1]:.2f}")
