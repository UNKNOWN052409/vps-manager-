# Architecture experiment interpretation

This review applies to the source and raw receipts in this run's `evidence/architecture-*` files. It does not certify the production scheduler or compare OMEGAVPS with an established distributed runtime.

Three executable alternatives were compared: H1 assigns individual pure tasks through a central coordinator; H2 leases bounded chunks; H3 adds locality placement and work stealing. All execute bounded SHA workloads with independently computed expected results. SSH reaches separate execution namespaces. Physical host independence is unknown.

The preregistered acceptance rule requires at least 15% median improvement in two workloads without more than 10% regression in the third. Both H2 and H3 qualify. The registration contains no tiebreak for that case, so the decision is `both_qualify_no_preregistered_tiebreak` and the preferred architecture is null. Selecting one after seeing these data would change the experiment. Both prototypes remain available for a subsequent preregistered comparison. The integrated storage, authentication, telemetry and validation repairs do not depend on claiming a unique prototype winner.

| Median tasks per second | H1 | H2 | H3 |
|---|---:|---:|---:|
| CPU workload | 12.7241 | 29.2089 | 27.4862 |
| RPC dominated workload | 16.8886 | 83.5643 | 76.6863 |
| Locality workload | 12.9411 | 37.0861 | 44.3540 |

These values describe three repetitions per architecture and workload, for 27 conditions and 4,320 verified task results. The measured improvements are relative to H1 in this harness. They do not measure application speedup, general CPU capacity, WAN performance or a 10x/100x product improvement. The raw event stream is the source for latency samples and cleanup observations; summary statistics are not independent observations.

Batching has a simple amortization hypothesis. If useful task time is C, fixed dispatch overhead is L and a chunk contains b tasks, approximate per-task time changes from C + L to C + L/b, before imbalance, serialization, transfer and retry costs. H2 should lose its advantage when tasks are sufficiently expensive or chunk imbalance dominates. H3 should help only when the avoided data movement exceeds its placement and stealing overhead. The locality workload tests a deliberately narrow instance of that prediction, not transparent remote memory.

The fault campaign has 14 cases: each architecture faces a single interruption, repeated interruption to bounded retry exhaustion, duplicate results and cancellation; two additional cases exercise invalid/oversized input and process-local idempotent replay. Passing means the stated pure-task result, boundedness and cleanup assertions held. It does not establish durable exactly-once external effects, arbitrary workload checkpointing, coordinator failover or safety under a compromised worker.

Prior art was checked before making any novelty assertion. No novelty is asserted. The primary Ray OSDI 2018 page describes a unified task/actor interface, distributed scheduling and a fault-tolerant control-state store. Thus distributed scheduling and task locality are established directions, not inventions established by this experiment. The retrieved Linux cgroup documentation explains hierarchical resource controls; an unlimited visible leaf cannot prove unlimited physical capacity or disclose hidden ancestor limits. The official Go `os.Root` article explains confinement against path and symlink traversal, including the race that a separate path check cannot close. These sources inform the scheduler evidence boundaries and storage remediation.

Raw retrieval receipts and SHA-256 hashes are in `prior-art/retrieval.json`. The Ray, cgroup and Go pages were retrieved successfully. The preferred Exa CLI was unavailable on the cluster, and the Google MapReduce and Borg pages returned HTTP 403. Those failures are recorded; neither inaccessible paper is treated as reviewed. The available web search tool returned no usable results in this session.

The next architecture gate should preregister a workload mix, tail-latency and fairness objectives, data-transfer accounting, multi-host provenance, coordinator recovery, worker compromise tests and a tiebreak before running. Production adoption also requires actual application integration evidence; this pure-task experiment alone does not provide it.
