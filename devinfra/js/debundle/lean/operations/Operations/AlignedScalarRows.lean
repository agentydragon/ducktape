module

public import Std.Data.HashMap.Lemmas
public import Operations.FixedLayoutContract
public import Operations.OrderedExecution
public import EsmSplit.CoreJS.CapturedRun
public import EsmSplit.CoreJS.StateMatch

@[expose] public section

namespace EsmSplit.Approaches.Operations.AlignedScalarRows

open CoreJS CoreJS.LinkedBehavior

/-- Every actual row participates, including the inert ones. The default merely
totalizes the function outside the source IDs: permutation and nodup are checked. -/
def rowAt (rows : List LinkedUnit) (id : Nat) : LinkedUnit :=
  (rows.find? (fun u => u.id == id)).getD (id, .expr .undef, ⟨[], .undef, none⟩)

/-- Insert in reverse so the first occurrence wins, even on duplicate IDs. -/
@[noinline] def rowIndex (rows : List LinkedUnit) : Std.HashMap Nat LinkedUnit :=
  rows.foldr (fun u t => t.insert u.id u) {}

theorem rowIndex_find (rows : List LinkedUnit) (id : Nat) :
    (rowIndex rows)[id]? = rows.find? (fun u => u.id == id) := by
  induction rows with
  | nil => simp [rowIndex]
  | cons u us ih =>
    simp only [rowIndex, List.foldr_cons] at ih ⊢
    rw [Std.HashMap.getElem?_insert]
    by_cases h : u.id = id
    · simp [h]
    · simp [h, ih]

def indexedRow (t : Std.HashMap Nat LinkedUnit) (id : Nat) : LinkedUnit :=
  t[id]?.getD (id, .expr .undef, ⟨[], .undef, none⟩)

theorem indexedRow_eq (rows : List LinkedUnit) : indexedRow (rowIndex rows) = rowAt rows := by
  funext id
  simp [indexedRow, rowAt, rowIndex_find]

def ids (rows : List LinkedUnit) : List Nat := rows.map (·.id)

/-- A hoisted declaration still occupies its row, but executing that row does not
consult its surrounding scope. Linking its function and captures is a separate check. -/
theorem inertScope {w : World} {stmt : Stmt} (idle : stmt.inert = true)
    (n : Nat) (a b : Env) :
    (Machine.execStmt n a stmt : M w Flow) = Machine.execStmt n b stmt := by
  apply Stmt.inertCases (P := fun s => (Machine.execStmt n a s : M w Flow) = Machine.execStmt n b s) idle <;>
    intros <;> cases n <;> rfl

/-- Compare same-occurrence scopes only. Even for inert rows the caller
checks IDs, syntax and free cells, including the names used at hoisting. -/
def supportedScope (a b : LinkedUnit) : Bool :=
  decide (a.env = b.env) || OrderedMachine.supported a.stmt || a.stmt.inert

private theorem scopeStep {a b : LinkedUnit} (ok : supportedScope a b = true)
    (agree : Agree a.stmt.free a.env b.env) (n : Nat) :
    (Machine.execStmt (n+2) a.env a.stmt : M w Flow) = Machine.execStmt (n+2) b.env a.stmt := by
  simp only [supportedScope, Bool.or_eq_true, decide_eq_true_eq, OrderedMachine.supported] at ok
  rcases ok with ((same | (call | scopeOK)) | idle)
  · rw [same]
  · exact OrderedCall.same agree call n
  · exact MachineScope.statement agree scopeOK n
  · exact inertScope idle _ _ _

/-- SameUnits checks equal lengths, IDs, complete statements, receivers, home
objects and free bindings. The zip below therefore covers every row. For the
machine, sameStart checks the first tick on the full schedule. -/
structure Side (actual : List LinkedUnit) (row : Nat → LinkedUnit) : Prop where
  units : SameUnits actual ((ids actual).map row)
  supported : (actual.zip ((ids actual).map row)).all (fun (a,b) => supportedScope a b) = true
  start : OrderedMachine.sameStart actual ((ids actual).map row) = true

def side? (actual : List LinkedUnit) (row : Nat → LinkedUnit) : Option (PLift (Side actual row)) := do
  let common := (ids actual).map row
  let ⟨units⟩ ← sameUnits? actual common
  if supported : (actual.zip common).all (fun (a,b) => supportedScope a b) then
    if start : OrderedMachine.sameStart actual common then
      return ⟨⟨units, supported, start⟩⟩
    else none
  else none

theorem Side.eval {us row} (side : Side us row) (n : Nat) :
    (runUnits n us : M w Unit) = runUnits n ((ids us).map row) := runUnits_same n side.units

theorem Side.machine {us row} (side : Side us row) (n : Nat) (s : State w) :
    Machine.runUnits n us s = Machine.runUnits n ((ids us).map row) s := by
  apply OrderedMachine.runUnits_from_two _ _ n (fun _ => side.start)
  · cases us <;> rfl
  · intro k
    apply congrFun (OrderedMachine.run_congr side.units _ ?_) s
    intro pair member agree
    exact scopeStep (List.all_eq_true.mp side.supported pair member) agree k

def sourceRows (pair : CheckedProbePair p q) := unitsOf pair.before.linked
def targetRows (pair : CheckedProbePair p q) := unitsOf pair.after.linked
def row (pair : CheckedProbePair p q) := rowAt (sourceRows pair)
def source (pair : CheckedProbePair p q) := ids (sourceRows pair)
def target (pair : CheckedProbePair p q) := ids (targetRows pair)

/-- The two unequal schedules share an initial store and entry live addresses.
Both complete orders contain exactly the same distinct original IDs. Neither
a permutation nor this alignment proves that exchanging their actions is safe. -/
structure Alignment (pair : CheckedProbePair p q) : Prop where
  ready : pair.before.ready = pair.after.ready
  exports : SameExports p q
  sourceUnique : (source pair).Nodup
  targetUnique : (target pair).Nodup
  order : (source pair).Perm (target pair)
  left : Side (sourceRows pair) (row pair)
  right : Side (targetRows pair) (row pair)

/-- Share the lookup checked on both sides with the subsequent effect scan. -/
structure Prepared (pair : CheckedProbePair p q) (C : Prop) where
  lookup : Nat → LinkedUnit
  agrees : lookup = row pair
  aligned : Alignment pair
  coverage : C

/-- Check occurrence coverage after ready state and exports, before either
row comparison. The caller may retain the witness for its schedule scan. -/
def checkWith (pair : CheckedProbePair p q) {C : Prop}
    (cover : Unit → Except String (PLift (C ∧ (source pair).Nodup ∧ (source pair).Perm (target pair)))) :
    Except String (Prepared pair C) := do
  let some ⟨ready⟩ := StateMatch.probe pair.before.ready pair.after.ready | throw "different initialized links"
  if exports : exportsMatchFrom pair.before pair.after then
    let ⟨⟨evidence, left, perm⟩⟩ ← cover ()
    let rows := sourceRows pair
    let table := rowIndex rows
    let lookup := indexedRow table
    have agrees : lookup = row pair := indexedRow_eq rows
    let some ⟨a⟩ := side? rows lookup | throw "source row mismatch"
    let some ⟨b⟩ := side? (targetRows pair) lookup | throw "candidate row mismatch"
    return ⟨lookup, agrees,
      ⟨ready, pair.sameExports exports, left, perm.nodup_iff.mp left, perm, agrees ▸ a, agrees ▸ b⟩,
      evidence⟩
  else throw "changed entry exports"

def check (pair : CheckedProbePair p q) : Except String (PLift (Alignment pair)) := do
  let h ← checkWith pair (C := True) fun _ => do
    let .isTrue left := (inferInstance : Decidable (source pair).Nodup) | throw "duplicate source occurrence"
    unless (target pair).Nodup do throw "duplicate target occurrence"
    let .isTrue perm := (inferInstance : Decidable ((source pair).Perm (target pair))) | throw "different occurrence sets"
    return ⟨⟨trivial, left, perm⟩⟩
  return ⟨h.aligned⟩

private theorem linked {p w d} (probe : CheckedLink p World.probe []) (actual : CheckedLink p w d) :
    actual.linked = probe.linked ∧ actual.ready = linkState w d probe.ready :=
  Res.ok.inj (actual.equation.symm.trans (link_from_probe probe w d))

/-- Supply the exchange on the one row function at the original bound. Transport
from each true link first, so row scopes need only agree on the relevant cells. -/
def exactLayout {ps p q} {pair : CheckedProbePair p q} (a : Alignment pair)
    (exchange : ∀ w, HostPromise.Worlds ps w → ∀ d n,
      let s := linkState w d pair.before.ready
      runUnits n ((source pair).map (row pair)) s = runUnits n ((target pair).map (row pair)) s) :
    FixedLayout.Exact ps p q where
  pair := pair
  exports := a.exports
  rows := by
    intro w hw d n l r
    obtain ⟨ls, lr⟩ := linked pair.before l
    obtain ⟨rs, rr⟩ := linked pair.after r
    rw [ls, rs, lr, rr, ← a.ready]
    exact (congrFun (a.left.eval n) _).trans ((exchange w hw d n).trans (congrFun (a.right.eval n) _).symm)

theorem checkpoint {p q} {pair : CheckedProbePair p q} (a : Alignment pair) (w : World) (d : Display) (n : Nat)
    (exchange : let s := linkState w d pair.before.ready
      Machine.runUnits n ((source pair).map (row pair)) s = Machine.runUnits n ((target pair).map (row pair)) s) :
    beforeJobs w d n p = beforeJobs w d n q := by
  simp only [beforeJobs, M.bind_apply, link_from_probe pair.before w d, link_from_probe pair.after w d, ← a.ready]
  exact (a.left.machine n _).trans (exchange.trans (a.right.machine n _).symm)

end EsmSplit.Approaches.Operations.AlignedScalarRows

end
