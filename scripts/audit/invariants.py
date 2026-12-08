"""SMT proofs of codec integer bounds; exhaustive admission interleaving model."""
import hashlib,json
from collections import deque
from pathlib import Path
import z3
ROOT=Path(__file__).resolve().parents[2]

def prove(name, assumptions, violation):
    solver=z3.Solver()
    solver.add(*assumptions, violation)
    result=solver.check()
    row={"name":name,"result":str(result),"smt2":solver.to_smt2()}
    if result==z3.sat: row["counterexample"]=str(solver.model())
    return row

def admission_counterexample():
    # Models the original canAccept check followed by director's separately
    # locked increment. The model intentionally omits transport and rate limiting.
    initial=(0,0,0)
    queue=deque([(initial,[])])
    visited={initial}
    while queue:
        (active,a,b),trace=queue.popleft()
        if active>1: return {"limit":1,"active":active,"trace":trace,"states_explored":len(visited)}
        for thread,pc in enumerate((a,b)):
            if pc==0 and active<1: next_pc,next_active,event=1,active,"check passes then unlock"
            elif pc==1: next_pc,next_active,event=2,active+1,"lock then increment"
            else: continue
            pcs=[a,b];pcs[thread]=next_pc
            state=(next_active,*pcs)
            if state not in visited:
                visited.add(state);queue.append((state,trace+[f"request {thread+1}: {event}"]))
    raise AssertionError("expected current split-check admission counterexample")

def main():
    proofs=[]
    for bits in (32,64):
        n,t,d=z3.Ints(f"n{bits} t{bits} d{bits}")
        maximum=(1<<(bits-1))-1
        base=[n>=7,n<=maximum,t>=0,t<=65535,t<=n-7,d>=0,d<=2**32-1]
        start=7+t
        proofs.append(prove(f"decoder_header_bounds_{bits}",base,z3.Or(start<7,start>n,start>maximum)))
        proofs.append(prove(f"decoder_payload_bounds_{bits}",base+[d==n-start],z3.Or(d>maximum,start+d!=n,start+d>maximum)))
        length=z3.Int(f"length{bits}")
        proofs.append(prove(f"encoder_acceptance_bounds_{bits}",[t>=0,t<=65535,length>=0,length<=2**32-1,length<=maximum-7-t],z3.Or(7+t+length>maximum,7+t+length<0)))
    active,limit=z3.Ints("active limit")
    proofs.append(prove("atomic_admission_preserves_capacity",[active>=0,limit>=1,active<limit],active+1>limit))
    declared=z3.BitVec("declared",32)
    old_length=z3.BV2Int(declared,is_signed=True)
    old=prove("old_decoder_signed_length_counterexample",[z3.UGT(declared,z3.BitVecVal(0x7fffffff,32))],z3.And(7+old_length<=7,old_length<0))
    counterexample=admission_counterexample()
    hashes={p:hashlib.sha256((ROOT/p).read_bytes()).hexdigest() for p in ("protocol/message.go","nexus/internal/lb/balancer.go")}
    report={"proof_scope":"Integer bounds of the stated guards, not an end-to-end verification of Go or UTF-8. Admission counterexample models the original split check/increment; preservation proof assumes one atomic guarded increment.","solver":z3.get_version_string(),"source_hashes":hashes,"proofs":proofs,"counterexamples":[old,{"name":"split_check_increment_admission","result":"counterexample","model":counterexample}]}
    output=ROOT/"audit/context/results/invariants.json"
    output.parent.mkdir(parents=True,exist_ok=True)
    output.write_text(json.dumps(report,indent=2)+"\n")
    print("AUDIT_INVARIANTS_JSON "+json.dumps(report,separators=(",",":")),flush=True)
    return int(any(p["result"]!="unsat" for p in proofs) or old["result"]!="sat")

if __name__=="__main__": raise SystemExit(main())
