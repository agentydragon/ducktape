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

/-- Statement-only disjuncts of supportedScope. The environment alternative
must still be checked independently for each aligned pair. -/
def scopeShape (s : Stmt) : Bool := OrderedMachine.supported s || s.inert

structure PreparedScope (row : Nat → LinkedUnit) where
  shape : Nat → Bool
  correct : ∀ id, shape id = scopeShape (row id).stmt

/-- Delay the grammar check until a row has different environment objects.
First occurrence wins as in rowAt. -/
@[noinline] def shapeIndex (rows : List LinkedUnit) : Std.HashMap Nat (Thunk Bool) :=
  rows.foldr (fun u t => t.insert u.id (Thunk.mk fun _ => scopeShape u.stmt)) {}

theorem shapeIndex_find (rows : List LinkedUnit) (id : Nat) :
    (shapeIndex rows)[id]? =
      (rows.find? (fun u => u.id == id)).map (fun u => Thunk.mk fun _ => scopeShape u.stmt) := by
  induction rows with
  | nil => simp [shapeIndex]
  | cons u us ih =>
    simp only [shapeIndex, List.foldr_cons] at ih ⊢
    rw [Std.HashMap.getElem?_insert]
    by_cases h : u.id = id
    · simp [h]
    · simp [h, ih]

def prepareScope (rows : List LinkedUnit) : PreparedScope (rowAt rows) :=
  let t := shapeIndex rows
  ⟨fun id => (t[id]?.getD (Thunk.mk fun _ => scopeShape (.expr .undef))).get, by
    intro id
    simp only [t, shapeIndex_find, rowAt]
    cases rows.find? (fun u => u.id == id) <;> rfl⟩

def PreparedScope.test (p : PreparedScope row) (u v : LinkedUnit) : Bool :=
  withPtrEq u.env v.env (fun _ => p.shape u.id || decide (u.env = v.env))
    (fun h => by simp [h])

theorem PreparedScope.test_eq (p : PreparedScope row) (u : LinkedUnit)
    (same : SameUnit u (row u.id)) : p.test u (row u.id) = supportedScope u (row u.id) := by
  simp only [PreparedScope.test, withPtrEq, p.correct, ← same.2.1, scopeShape, supportedScope]
  ac_rfl

theorem PreparedScope.all_eq (p : PreparedScope row) (us : List LinkedUnit)
    (units : SameUnits us ((ids us).map row)) :
    (us.zip ((ids us).map row)).all (fun (a,b) => p.test a b) =
      (us.zip ((ids us).map row)).all (fun (a,b) => supportedScope a b) := by
  induction us with
  | nil => rfl
  | cons u us ih =>
    cases units with
    | cons head tail =>
      simp only [ids, List.map_cons, List.zip_cons_cons, List.all_cons] at ih ⊢
      rw [p.test_eq u head, ih tail]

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

def sideWithScope? (actual : List LinkedUnit) (row : Nat → LinkedUnit)
    (p : PreparedScope row) : Option (PLift (Side actual row)) := do
  let common := (ids actual).map row
  let ⟨units⟩ ← sameUnits? actual common
  if supported : (actual.zip common).all (fun (a,b) => p.test a b) then
    if start : OrderedMachine.sameStart actual common then
      return ⟨⟨units, (p.all_eq actual units).symm.trans supported, start⟩⟩
    else none
  else none

def side? (actual : List LinkedUnit) (row : Nat → LinkedUnit) : Option (PLift (Side actual row)) :=
  sideWithScope? actual row ⟨fun id => scopeShape (row id).stmt, fun _ => rfl⟩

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

/-- With distinct occurrence IDs, looking up a source row returns the entire row,
including its environment. The index default is unreachable on these keys. -/
private theorem rowAt_member {rows : List LinkedUnit} (unique : (ids rows).Nodup)
    {u : LinkedUnit} (member : u ∈ rows) : rowAt rows u.id = u := by
  induction rows with
  | nil => simp at member
  | cons v vs ih =>
    obtain ⟨fresh, distinct⟩ := List.nodup_cons.mp unique
    rcases List.mem_cons.mp member with eq | tail
    · subst u; simp [rowAt]
    · have ne : v.id ≠ u.id := by
        intro e
        apply fresh
        change v.id ∈ ids vs
        rw [e]
        exact List.mem_map_of_mem tail
      simpa [rowAt, List.find?_cons, ne] using ih distinct tail

/-- The source side is reflexive after key validation. Keep the first-tick
recognizer on the actual head; there is no need to reconstruct or walk the
whole list to compare it to itself. -/
theorem sourceSide (rows : List LinkedUnit) (unique : (ids rows).Nodup)
    (start : OrderedMachine.sameStart rows rows = true) : Side rows (rowAt rows) := by
  have eq : (ids rows).map (rowAt rows) = rows := by
    calc
      _ = rows.map id := by
        rw [ids, List.map_map]
        exact List.map_congr_left fun u hu => rowAt_member unique hu
      _ = rows := List.map_id rows
  constructor <;> rw [eq]
  · suffices ∀ us : List LinkedUnit, SameUnits us us from this rows
    intro us
    induction us with
    | nil => exact .nil
    | cons u us ih => exact .cons ⟨rfl, rfl, Agree.refl _ _⟩ ih
  · suffices ∀ us : List LinkedUnit, (us.zip us).all (fun (a,b) => supportedScope a b) = true from this rows
    intro us
    induction us with
    | nil => rfl
    | cons u us ih =>
      change (supportedScope u u && _) = true
      exact Bool.and_eq_true_iff.mpr ⟨by simp [supportedScope], ih⟩
  · exact start

/-- Share the source lookup with candidate alignment and the subsequent effect scan. -/
structure Prepared (pair : CheckedProbePair p q) (C : Prop) where
  lookup : Nat → LinkedUnit
  agrees : lookup = row pair
  aligned : Alignment pair
  coverage : C

/-- Check occurrence coverage after ready state and exports, before either
side is discharged. The caller may retain the witness for its schedule scan. -/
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
    let base := prepareScope rows
    let prep : PreparedScope lookup := ⟨base.shape, agrees.symm ▸ base.correct⟩
    let .isTrue start := decEq (OrderedMachine.sameStart rows rows) true | throw "source row mismatch"
    let some ⟨b⟩ := sideWithScope? (targetRows pair) lookup prep | throw "candidate row mismatch"
    return ⟨lookup, agrees,
      ⟨ready, pair.sameExports exports, left, perm.nodup_iff.mp left, perm, sourceSide rows left start, agrees ▸ b⟩,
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
