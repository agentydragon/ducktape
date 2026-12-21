module

public import Operations.Machine.Projection
public import Operations.Machine.Prefix
import EsmSplit.CoreJS.SuspendingFuel

public section

namespace EsmSplit.Approaches.Operations.ArithmeticPlacement

open CoreJS CoreJS.LinkedBehavior

/-- Limit operand tracking to the grammar covered by the frame proof.
The machine derivation checks each operation and supplies its cost. -/
@[expose] def supported : Expr → Bool
  | .num _ | .str _ | .var _ => true
  | .unary _ a => supported a
  | .binary _ a b => supported a && supported b
  | _ => false

/-- A nested assignment also records the writable cell whose new value
flows into the declaration. -/
inductive Init (s : State World.probe) (env : Env) : Expr → Val → State World.probe → Nat → Prop where
  | read {e v cells cost} (source : MachineProjection.Derivation [] s env e v cells cost)
      (shape : supported e = true) : Init s env e v s cost
  | write {x c old rhs v cells cost} (bound : env.vars.lookup x = some c)
      (live : s.cellAt c = some ⟨some old, true⟩)
      (source : MachineProjection.Derivation [] s env rhs v cells cost)
      (shape : supported rhs = true) :
      Init s env (.assign (.var x) rhs) v (s.assign c v) (cost+4)

private def init? (s : State World.probe) (env : Env) : (e : Expr) →
    Option ((v : Val) ×' (t : State World.probe) ×' (cost : Nat) ×' Init s env e v t cost)
  | .assign (.var x) rhs => do
    let ⟨c, bound⟩ ← (env.vars.lookup x).attach
    match live : s.cellAt c with
    | some ⟨some _, true⟩ =>
      let .isTrue shape := decEq (supported rhs) true | none
      let a ← MachineProjection.intrinsic? [] s env rhs
      return ⟨_, _, _, .write bound live a.derivation shape⟩
    | _ => none
  | e => do
    let .isTrue shape := decEq (supported e) true | none
    let a ← MachineProjection.intrinsic? [] s env e
    return ⟨_, _, _, .read a.derivation shape⟩

private theorem Init.machine {s env e v t cost} (h : Init s env e v t cost)
    (w : World) (d : Display) (r : Nat) :
    Machine.Evaluates {linkState w d s with region := r} env e cost v {linkState w d t with region := r} := by
  cases h with
  | read source _ => exact source.read (by simp [StableIntrinsic.Worlds]) (fun _ _ => rfl)
  | @write x c old rhs v cells cost bound live source _ =>
    intro k n
    rw [show n+(cost+4) = n+1+cost+3 by omega]
    let a := {linkState w d s with region := r}
    change Machine.run (n+1+cost) (.expr env rhs, .assignPut env (.name x) :: k) a = _
    rw [source.read (s := a) (by simp [StableIntrinsic.Worlds]) (fun _ _ => rfl)]
    change ((Machine.Next.over k <$> Machine.guarded (do writeVar env x v; Machine.give (.val v))) >>=
      Machine.run n) a = _
    simp only [map_eq_pure_bind, Machine.guarded, attempt, M.bind_apply,
      SharedPrefix.writeLive bound (show a.cellAt c = _ from live) v]
    rfl

theorem declBudget {s t : State World.probe} {env e v cost id dest kind x}
    (h : Init s env e v t cost) (bound : env.vars.lookup x = some dest)
    (lex : kind ≠ .var) (w : World) (d : Display) (fuel : Nat) :
    CoreJS.inRegion id (Machine.execStmt fuel env (.decl kind x e)) (linkState w d s) =
      if fuel < cost+3 then .fuel else .ok .normal (linkState w d {t.assign dest v with region := 0}) := by
  have atBoundary (k : Nat) :
      CoreJS.inRegion id (Machine.execStmt (k+1+cost+1) env (.decl kind x e)) (linkState w d s) =
        if k = 0 then .fuel else .ok .normal (linkState w d {t.assign dest v with region := 0}) := by
    let a := {linkState w d s with region := id+1}
    let b := {linkState w d t with region := id+1}
    have step : Machine.execStmt (k+1+cost+1) env (.decl kind x e) a =
        (Machine.run (k+1) (.ret (.val v), [.declStmt env kind x]) >>= Machine.Ret.flow?) b := by
      change (Machine.run (k+1+cost) (.expr env e, [.declStmt env kind x]) >>= Machine.Ret.flow?) a = _
      rw [M.bind_apply, h.machine w d (id+1), ← M.bind_apply]
    have finish : (Machine.run (k+1) (.ret (.val v), [.declStmt env kind x]) : M w Machine.Ret) =
        ((Machine.Next.over [] <$> Machine.guarded (do initVar env x v; Machine.give (.flow .normal))) >>=
          Machine.run k) := by cases kind <;> first | contradiction | rfl
    rw [inRegion_result, step, finish]
    simp only [initVar, bound]
    cases k <;> rfl
  by_cases low : fuel < cost+3
  · rw [ite_eq_left low]
    exact Machine.Suspending.unitStep_fuel_of_le (by omega) (atBoundary 0)
  · rw [ite_eq_right low, show fuel = fuel-(cost+2)+1+cost+1 by omega, atBoundary, ite_eq_right (by omega)]

inductive Row (s : State World.probe) : LinkedUnit → State World.probe → Prop where
  | decl {env e v t cost id dest kind x} (h : Init s env e v t cost)
      (bound : env.vars.lookup x = some dest) (lex : kind ≠ .var) :
      Row s (id, .decl kind x e, env) {t.assign dest v with region := 0}

inductive Rows : State World.probe → List LinkedUnit → State World.probe → Prop where
  | nil : Rows s [] s
  | cons : Row s u t → Rows t us last → Rows s (u::us) last

structure Budget (s : State World.probe) (us : List LinkedUnit) extends toPrefixBudget : MachinePrefix.PrefixBudget s us where
  rows : Rows s us next

/-- Build a one-row budget from a checked initializer at this state. Replay
can use this constructor without rechecking syntax or repeating the machine proof. -/
@[expose] def single {s mid : State World.probe} {env e v cost id dest kind x}
    (h : Init s env e v mid cost) (bound : env.vars.lookup x = some dest) (lex : kind ≠ .var) :
    Budget s [(id,.decl kind x e,env)] :=
  let next := {mid.assign dest v with region := 0}
  let step : MachineDeclaration.Budget s (id,.decl kind x e,env) :=
    ⟨cost+3, next, fun n w _ d => declBudget h bound lex w d n⟩
  ⟨.prepend step (.empty next), .cons (.decl h bound lex) .nil⟩

/-- Check one declaration using the same derivation as the prefix checker. -/
def singleton? (s : State World.probe) : (u : LinkedUnit) → Option (Budget s [u])
  | (id, .decl kind x e, env) => do
    let .isTrue lex := (inferInstance : Decidable (kind ≠ .var)) | none
    let ⟨dest, bound⟩ ← (env.vars.lookup x).attach
    let ⟨_,_,_,h⟩ ← init? s env e
    return single h bound lex
  | _ => none

def row? (s : State World.probe) : (u : LinkedUnit) → Option (MachineDeclaration.Budget s u)
  | (id, .decl kind x e, env) => do
    let .isTrue lex := (inferInstance : Decidable (kind ≠ .var)) | none
    let ⟨dest, bound⟩ ← (env.vars.lookup x).attach
    let ⟨v,t,cost,h⟩ ← init? s env e
    return ⟨cost+3, {t.assign dest v with region := 0}, fun fuel w _ d => declBudget h bound lex w d fuel⟩
  | _ => none

structure Comparison (s : State World.probe) (us vs : List LinkedUnit) : Prop where
  machine : ∀ w d fuel, Machine.runUnits fuel us (linkState w d s) = Machine.runUnits fuel vs (linkState w d s)

def check? (s : State World.probe) (us vs : List LinkedUnit) : Option (PLift (Comparison s us vs)) := do
  -- A closed product can move across a read even when the assignment
  -- lies entirely in the unchanged suffix.
  guard (us.any fun u => u.stmt matches .decl _ _ (.assign (.var _) _) | .decl _ _ (.binary ..))
  let l ← MachinePrefix.prefixBudgetFor? row? s us
  let r ← MachinePrefix.prefixBudgetFor? row? s vs
  let ⟨_, runs⟩ ← MachinePrefix.compareBudgets? l r
  return ⟨⟨fun w => runs w trivial⟩⟩

end EsmSplit.Approaches.Operations.ArithmeticPlacement
