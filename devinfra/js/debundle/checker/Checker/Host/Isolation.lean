module

public import Checker.Ordered.Execution
public import EsmSplit.CoreJS.CallIsolation
public import EsmSplit.CoreJS.Equivalence.StateMatch
public import EsmSplit.CoreJS.VisibleFrame

@[expose] public section

namespace Debundle.Checker.HostExchange

open CoreJS CoreJS.LinkedBehavior

variable {p q : Program} {w : World} {d : Display}

def unitEq : SyntaxMatch.MatchEq LinkedUnit
  | (id, st, env), (id', st', env') => do
    let ⟨i⟩ ← SyntaxMatch.scalarEq id id'
    let ⟨s⟩ ← SyntaxMatch.stmtEq st st'
    let ⟨e⟩ ← SyntaxMatch.scalarEq env env'
    return ⟨by rw [i, s, e]⟩

/-- Compare the linked schedules before running either prefix. Keep the
full links for execution and compare the scopes captured by each unit. -/
structure Swap (p q : Program) (w : World) (d : Display) where
  a : CheckedLink p w d
  b : CheckedLink q w d
  same : a.ready = b.ready
  root : a.ready.region = 0
  pre : List LinkedUnit
  id : Nat
  x : Name
  env : Env
  flag : Bool
  cell : Addr
  link : env.vars.lookup x = some cell
  call : LinkedUnit
  before : captureUnits (OrderedMachine.active a) =
    (pre ++ [(id, .decl .const x (.bool flag), env)]) ++ [call]
  after : captureUnits (OrderedMachine.active b) =
    pre ++ [call, (id, .decl .const x (.bool flag), env)]
  entries : EntryExports.Bindings
  publicCells : exports w p = some entries
  sameExports : SameExports p q

def checkSwap (p q : Program) (w : World) (d : Display) (count : Nat) :
    Except String (Swap p q w d) := do
  let pair ← checkProbePair p q
  let a := pair.before.forWorld w d
  let b := pair.after.forWorld w d
  let some ⟨ready⟩ := StateMatch.probe pair.before.ready pair.after.ready
    | throw "different initial states"
  have same : a.ready = b.ready := congrArg (linkState w d) ready
  let some ⟨root⟩ := SyntaxMatch.scalarEq a.ready.region 0 | throw "not at root"
  let some ⟨matched⟩ := SyntaxMatch.scalarEq (exportsMatchFrom pair.before pair.after) true
    | throw "different exports"
  let ⟨entries, exported⟩ ← (show Except String { entries // exports w p = some entries } from
    match exports w p with
    | some entries => .ok ⟨entries, rfl⟩
    | none => .error "unresolved exports")
  let us := captureUnits (OrderedMachine.active a)
  let pre := us.take count
  match shape : us.drop count with
  | [(id, .decl .const x (.bool flag), env), call] =>
    let pivot : LinkedUnit := (id, .decl .const x (.bool flag), env)
    let some ⟨after⟩ := SyntaxMatch.listEq unitEq (captureUnits (OrderedMachine.active b)) (pre ++ [call, pivot])
      | throw "different captured schedule"
    match link : env.vars.lookup x with
    | none => throw "missing cell"
    | some cell =>
      have before : us = (pre ++ [pivot]) ++ [call] := by
        rw [List.append_assoc]
        exact (List.take_append_drop count us).symm.trans (congrArg (pre ++ ·) shape)
      return ⟨a, b, same, root, pre, id, x, env, flag, cell, link, call, before, after,
        entries, exported, pair.sameExports matched⟩
  | _ => throw "expected boolean initializer and terminal call"

def allowed (cell : Addr) : HeapNode → Bool
  | .cell a => a != cell
  | .obj _ => true

abbrev Outside (cell : Addr) (node : HeapNode) := allowed cell node = true

theorem outsideVal (cell : Addr) (v : Val) : SafeVal (Outside cell) v := by
  cases v <;> simp [SafeVal, Val.nodes, Outside, allowed]

/-- The public frame excludes only the private cell. In addition,
exclude its entire row from the direct call's roots and stored edges. -/
structure Isolation (s : State w) (cell : Addr) (entries : EntryExports.Bindings)
    (callee argument : Val) : Prop where
  access : Access (entries.map fun e => some e.2) (Outside cell) s
  isolated : CallIsolation.isolated s cell [] callee [argument]
  queued : ∀ job ∈ s.jobs, ∀ node ∈ job.nodes, Outside cell node

def checkIsolation (s : State w) (cell : Addr) (entries : EntryExports.Bindings)
    (callee argument : Val) : Except String (PLift (Isolation s cell entries callee argument)) := do
  let roots := entries.map fun e => some e.2
  if safe : accessOk s roots (allowed cell) ∧
      CallIsolation.isolated s cell [] callee [argument] ∧
      s.jobs.toList.all (fun j => j.nodes.all (allowed cell)) then
    return ⟨accessOk_sound safe.1, safe.2.1, fun job mem =>
      List.all_eq_true.mp (List.all_eq_true.mp safe.2.2 job (by simpa using mem))⟩
  throw "exposed initializer"

/-- A reply can advance host state but cannot mutate JS memory or
manufacture a new handle. -/
def update (s : State w) (next : w.σ) : State w :=
  { s with world := { s.world with state := next } }

variable {s : State w} {cell : Addr} {entries : EntryExports.Bindings} {callee argument : Val}

theorem Isolation.frame (c : Isolation s cell entries callee argument) (flag : Bool) (next : w.σ) :
    VisibleFrame (Outside cell) (update (s.assign cell (.bool flag)) next)
      (update s next) := by
  apply VisibleFrame.symm
  refine ⟨rfl, rfl, rfl, rfl, fun node zero => ?_, c.access.handed, c.queued,
    fun v _ => outsideVal _ v, ?_, fun _ _ => rfl, fun a ha => ?_⟩
  · cases node with
    | obj => rfl
    | cell a => exact bne_iff_ne.mpr fun eq => CallIsolation.isolated.nonzero c.isolated (eq ▸ zero)
  · exact (c.access.world (update s next).world c.access.handed).closed
  · exact (State.cellAt_assign_other s cell (.bool flag) a (bne_iff_ne.mp ha)).symm

theorem Isolation.exported (c : Isolation s cell entries callee argument) (flag : Bool) (next : w.σ)
    {name a} (member : (name, a) ∈ entries) :
    (update (s.assign cell (.bool flag)) next).cellAt a = (update s next).cellAt a :=
  (c.frame flag next).cells a (c.access.supplied a (List.mem_map.mpr ⟨_, member, rfl⟩))

end Debundle.Checker.HostExchange

end
