module

public import Operations.GuardedSeed
public import EsmSplit.CoreJS.OrderedRows

public section

namespace EsmSplit.Approaches.Operations.GuardedSeedPair

open CoreJS GuardedSeed

variable {e f : Env} {x y p q : Name} {a : Row e x p} {b : Row f y q}
variable {w : World} {s : State w} {v : Val}

/-- A write leaves an initialized mutable destination writable, even when it
replaces that destination's old value. No source-cell premise is needed. -/
theorem writableAfterAssign {dst : Addr} (live : ∃ old, s.cellAt dst = some ⟨some old, true⟩)
    (written : Addr) (value : Val) :
    ∃ old, (s.assign written value).cellAt dst = some ⟨some old, true⟩ := by
  obtain ⟨old,h⟩ := live
  by_cases eq : dst = written
  · subst written
    exact ⟨value, by rw [State.cellAt_assign_self, h]; rfl⟩
  · exact ⟨old, (s.cellAt_assign_other written value dst eq).trans h⟩

/-- A copy from the shared immutable seed preserves the peer's guard.
Destination separation is needed by the exchange, not by this step. -/
theorem preserve (ga : Guard a s v) (gb : Guard b s v)
    (shared : a.src = b.src) :
    Guard b {s.assign a.dest v with region := 0} v := by
  have untouched : b.src ≠ a.dest := shared ▸ ga.distinct
  exact ⟨(s.cellAt_assign_other a.dest v b.src untouched).trans gb.seedValue,
    writableAfterAssign gb.writable a.dest v⟩

/-- A step for the suffix invariant: starting from two established guards,
a normally completed copy in either runner retains the other's guard. -/
theorem preserveNormal (ga : Guard a s v) (gb : Guard b s v) (shared : a.src = b.src)
    (i n : Nat) {t : State w}
    (hit : runUnits n [unit i e x p] s = .ok () t ∨
      Machine.runUnits n [unit i e x p] s = .ok () t) : Guard b t v := by
  rw [GuardedSeed.evaluator a ga, GuardedSeed.machine a ga] at hit
  rcases hit with h | h <;> split at h <;> cases h <;> exact preserve ga gb shared

/-- Both guards must hold at the same cut. Each order uses the same per-row
budget: either the first row exhausts it or the peer runs with its guard intact. -/
private theorem swap (ga : Guard a s v) (gb : Guard b s v)
    (shared : a.src = b.src) (apart : a.dest ≠ b.dest) (i j n cost : Nat)
    (run : List LinkedUnit → M w Unit)
    (append : ∀ us vs, run (us ++ vs) = (run us >>= fun _ => run vs))
    (one : ∀ {env : Env} {name seed : Name} (row : Row env name seed) {t : State w}
      (_ : Guard row t v) (id : Nat), run [unit id env name seed] t =
      if n < cost then .fuel else .ok () {t.assign row.dest v with region := 0}) :
    run [unit i e x p, unit j f y q] s = run [unit j f y q, unit i e x p] s := by
  have same :
      {({s.assign a.dest v with region := 0}).assign b.dest v with region := 0} =
      {({s.assign b.dest v with region := 0}).assign a.dest v with region := 0} := by
    simpa only [State.assign] using congrArg (fun t : State w => {t with region := 0})
      (s.assign_comm a.dest b.dest v v apart)
  change run ([unit i e x p] ++ [unit j f y q]) s = run ([unit j f y q] ++ [unit i e x p]) s
  rw [append, append [unit j f y q], M.bind_apply, M.bind_apply]
  by_cases short : n < cost
  · simp only [one a ga, one b gb, short, ↓reduceIte]
  · simp only [one a ga, one b gb, short, ↓reduceIte,
      one b (preserve ga gb shared), one a (preserve gb ga shared.symm), same]

theorem evaluator (ga : Guard a s v) (gb : Guard b s v)
    (shared : a.src = b.src) (apart : a.dest ≠ b.dest) (i j n : Nat) :
    runUnits n [unit i e x p, unit j f y q] s = runUnits n [unit j f y q, unit i e x p] s :=
  swap ga gb shared apart i j n 2 (runUnits n)
    (OrderedRows.append _ (execStmt n) (fun _ _ => rfl) rfl)
    (fun {_ _ _} r {_} g id => GuardedSeed.evaluator r g id n)

theorem machine (ga : Guard a s v) (gb : Guard b s v)
    (shared : a.src = b.src) (apart : a.dest ≠ b.dest) (i j n : Nat) :
    Machine.runUnits n [unit i e x p, unit j f y q] s = Machine.runUnits n [unit j f y q, unit i e x p] s :=
  swap ga gb shared apart i j n 4 (Machine.runUnits n)
    (OrderedRows.append _ (Machine.execStmt n) (fun _ _ => rfl) rfl)
    (fun {_ _ _} r {_} g id => GuardedSeed.machine r g id n)

end EsmSplit.Approaches.Operations.GuardedSeedPair

end
