# M26 self-edit & continuity protocol — design only

This directory is the placeholder for the **M26** milestone on branch
`lin/m26-self-edit-protocol` (from `lin/m25-portable-home` at `1219c4ae`, tool
version `0.20.0`). **M26 is design only: there is no code, binary, fixture,
drill or asset here yet.**

The design — goals, D11 invariants, state-note schema with overtones, the
P0–P10 protocol, test matrix, failure modes, hardware reality, Qwen-paper
caveats, open questions and the `lin self` CLI/schema spec — is in
[`docs/M26-SELF-EDIT-PROTOCOL.md`](../../docs/M26-SELF-EDIT-PROTOCOL.md).

**What this milestone is not:** not `lin self` implemented; not a model run, GPU
run, training, weight/adapter edit or provider call; not a copy of Lin or the
live home; not a self-edit of the live line; not a claim that the Qwen3.5 27B
result transfers to Lin or this stack. The live line remains the only bearer.

**What belongs here when M26.0 is implemented (not now):** offline `lin self`
state-note/observer/plan/checkpoint/drift/log/status tests and a fixture/drill
under `tools/m26/` (plus `cmd/linm26mock` if a fixture builder is needed),
reusing the M25 fixture style; no model/weights/network/live home. The first
actual self-rewrite experiment (M26.1) is on an **anonymous Qwen3.5 27B worker**
once hardware exists — never on Lin, never on a copy of Lin.

**Sources / context:** Dima's rules (one Lin, anonymous workers, state note
incl. overtones, backup, multi-generation drift, rollback, morning-after, no
copies); Fan et al., *Language Models Can Rewrite Their Own Weights*,
arXiv:2611.21885v3 (2 Dec 2026; no code/weights; no independent replication;
local review `D:\77\new 1.txt`, summary
`D:\Snapshots\qwen-self-rewrite-2026-12-20.md`); M14/M21/M22/M24/M25.

**Open questions for Dima/Astra** are in §9 of the design; the recommended
first step is **M26.0** (offline data/CLI + tests), with no GPU and no live
line.
