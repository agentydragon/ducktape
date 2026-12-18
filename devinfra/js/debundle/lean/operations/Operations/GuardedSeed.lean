module

public import Operations.SharedPrefix
public import EsmSplit.CoreJS.BindingUpdate
public import EsmSplit.CoreJS.Eval

@[expose] public section

namespace EsmSplit.Approaches.Operations.GuardedSeed

open CoreJS

/-- A var initializer with both names resolved in the row's own environment. -/
structure Row (env : Env) (x seed : Name) where
  dest : Addr
  src : Addr
  target : env.vars.lookup x = some dest
  source : env.vars.lookup seed = some src

variable {env : Env} {x seed : Name} (r : Row env x seed)

def resolve? (env : Env) (x seed : Name) : Option (Row env x seed) := do
  let dest ← (env.vars.lookup x).attach
  let src ← (env.vars.lookup seed).attach
  return ⟨dest.val, src.val, dest.property, src.property⟩

abbrev unit (id : Nat) (env : Env) (x seed : Name) : LinkedUnit :=
  (id, .decl .var x (.var seed), env)

/-- A guard at the reached state, not a cached value from linkage. -/
structure Guard {w : World} (s : State w) (v : Val) : Prop where
  seedValue : s.cellAt r.src = some ⟨some v, false⟩
  writable : ∃ old, s.cellAt r.dest = some ⟨some old, true⟩

variable {w : World} {s t : State w} {v : Val}

/-- A checked copy can use the guard from a different linked row and world if
its two resolved binding records at this cut agree. No fact about the rest of
the store (or the display) is needed. -/
theorem Guard.ofBindings {a : Row env x seed} {b : Row env' x' seed'} {u : World} {t : State u}
    (g : Guard a s v) (src : t.cellAt b.src = s.cellAt a.src)
    (dst : t.cellAt b.dest = s.cellAt a.dest) : Guard b t v :=
  ⟨src.trans g.seedValue, by rw [dst]; exact g.writable⟩

/-- Linking in another world and display preserves both resolved bindings. -/
theorem Guard.forWorld {r : Row env x seed} {s : State World.probe} (g : Guard r s v)
    (w : World) (d : Display) : Guard r (LinkedBehavior.linkState w d s) v :=
  g.ofBindings rfl rfl

/-- Resolving both names allows aliases. The reached cell cannot be both
immutable and writable, so the guard excludes them. -/
theorem Guard.distinct {r : Row env x seed} (g : Guard r s v) : r.src ≠ r.dest := by
  intro same
  obtain ⟨_, live⟩ := g.writable
  have source := g.seedValue
  rw [same, live] at source
  cases source

private theorem read (g : Guard r s v) (id : Nat) :
    readVar env seed {s with region := id+1} = .ok v {s with region := id+1} := by
  have cell : ({s with region := id+1} : State w).cellAt r.src = _ := g.seedValue
  simp only [readVar, r.source, M.bind_apply, getState, cell]
  rfl

theorem evaluator (g : Guard r s v) (id n : Nat) :
    runUnits n [unit id env x seed] s =
      if n < 2 then .fuel else .ok () {s.assign r.dest v with region := 0} := by
  match n with
  | 0 | 1 => rfl
  | k+2 =>
    obtain ⟨old, live⟩ := g.writable
    let start := {s with region := id+1}
    have cell : start.cellAt r.dest = some ⟨some old, true⟩ := live
    have hit : evalExpr (k+1) env (.var seed) start = .ok v start := read r g id
    have step : execStmt (k+2) env (.decl .var x (.var seed)) start =
        .ok .normal (start.assign r.dest v) := by
      simp only [execStmt, M.bind_apply, hit, SharedPrefix.writeLive r.target cell]
      rfl
    dsimp only [start] at step
    simp only [runUnits, runUnit, M.bind_apply, inRegion_result, step]
    rfl

theorem machine (g : Guard r s v) (id n : Nat) :
    Machine.runUnits n [unit id env x seed] s =
      if n < 4 then .fuel else .ok () {s.assign r.dest v with region := 0} := by
  match n with
  | 0 | 1 => rfl
  | k+2 =>
    let start := {s with region := id+1}
    obtain ⟨old, live⟩ := g.writable
    have cell : start.cellAt r.dest = some ⟨some old, true⟩ := live
    have reads := MachineProjection.Reads.named (read r g id)
    have step := SharedPrefix.varWrite (s := s) (t := start) (id := id)
      (e := .var seed) r.target cell k (by
        change (Machine.run (k+1) (.expr env (.var seed), [.declStmt env .var x]) >>= Machine.Ret.flow?) start = _
        rw [M.bind_apply, reads, ← M.bind_apply])
    simp only [Machine.runUnits, M.bind_apply, step]
    by_cases small : k < 2
    · rw [ite_eq_left small, ite_eq_left (by omega)]
    · rw [ite_eq_right small, ite_eq_right (by omega)]
      rfl

/-- Every other binding, including the immutable seed, survives a normal row. -/
theorem frame (g : Guard r s v) (id n : Nat)
    (hit : runUnits n [unit id env x seed] s = .ok () t ∨
      Machine.runUnits n [unit id env x seed] s = .ok () t)
    (a : Addr) (other : a ≠ r.dest) : t.cellAt a = s.cellAt a := by
  rw [evaluator r g, machine r g] at hit
  rcases hit with h | h <;> split at h <;> try contradiction
  all_goals cases h; exact s.cellAt_assign_other r.dest v a other

end EsmSplit.Approaches.Operations.GuardedSeed

end
