module

public import Operations.GuardedSeed
public import EsmSplit.CoreJS.OrderedRows

public section

namespace EsmSplit.Approaches.Operations.GuardedSeedPair

open CoreJS GuardedSeed

variable {e f : Env} {x y p q : Name} {a : Row e x p} {b : Row f y q}
variable {w : World} {s : State w} {v : Val}

/-- The peer still reads the immutable seed and its own mutable destination.
The source cannot alias the first destination: their mutability bits disagree. -/
theorem preserve (ga : Guard a s v) (gb : Guard b s v)
    (shared : a.src = b.src) (apart : a.dest ≠ b.dest) :
    Guard b {s.assign a.dest v with region := 0} v := by
  have untouched : b.src ≠ a.dest := shared ▸ ga.distinct
  obtain ⟨old, h⟩ := gb.writable
  exact ⟨(s.cellAt_assign_other a.dest v b.src untouched).trans gb.seedValue,
    old, (s.cellAt_assign_other a.dest v b.dest apart.symm).trans h⟩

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
      one b (preserve ga gb shared apart), one a (preserve gb ga shared.symm apart.symm), same]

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
