module

public import Operations.JointPlacementMachine
public import Operations.ReachedRecord
public import EsmSplit.CoreJS.DenseArraySpread
public import EsmSplit.CoreJS.ExchangeScript
public import EsmSplit.CoreJS.UnitMatch

public section

namespace EsmSplit.Approaches.Operations.DenseDecision

open CoreJS CoreJS.LinkedBehavior

/-- Argument lists count their empty tail. A spread also needs the final
iterator step. Keep the reached descriptor record, including its length. -/
inductive Arguments (s : State World.probe) (env : Env) : List Expr → List Val → Nat → Nat → Nat → Prop where
  | nil : Arguments s env [] [] 1 0 0
  | text {es vs n frames need} (x : JSString) (tail : Arguments s env es vs n frames need) :
      Arguments s env (.str x :: es) (.str x :: vs) (max 1 n + 1) (frames+4) (need-1)
  | binding {es vs n frames need x v}
      (read : ∀ w d, readVar env x (linkState w d s) = .ok v (linkState w d s))
      (tail : Arguments s env es vs n frames need) :
      Arguments s env (.var x :: es) (v :: vs) (max 1 n + 1) (frames+4) (need-1)
  | spread {x c a b o es vs n frames need} (bound : env.vars.lookup x = some c)
      (live : s.cellAt c = some ⟨some (.obj a), b⟩) (found : s.objAt a = some o)
      (snapshot : DenseStringSnapshot o) (native : NativeArrayIteration s)
      (tail : Arguments s env es vs n frames need) :
      Arguments s env (.spreadArg (.var x) :: es) (snapshot.texts.map Val.str ++ vs)
        (max (snapshot.texts.length+1) n + 1) (frames+4)
        (max (snapshot.texts.length+1 - (frames+2)) (need-1))

/-- Each expression records its own depth and exact store. A discarded
array has the same allocation obligation as a published one. -/
inductive Value (s : State World.probe) (env : Env) : Expr → Val → State World.probe → Nat → Nat → Prop where
  | text (x : JSString) : Value s env (.str x) (.str x) s 1 4
  | number (x : Float) : Value s env (.num x) (.num x) s 1 4
  | array {es vs n frames need a t} (args : Arguments s env es vs n frames need) (made : alloc (arrayObject vs) s = .ok a t) :
      Value s env (.arr es) (.obj a) t (n+1) (frames+3+max 3 need)

inductive Step (s : State World.probe) : LinkedUnit → State World.probe → Nat → Nat → Prop where
  | record {u t a} (built : ReachedRecord.Built s u t a) :
      Step s u t (ReachedRecord.width u + 3) (ReachedRecord.width u * 6 + 6)
  | declare {id env x e v t n cost c} (bound : env.vars.lookup x = some c)
      (value : Value {s with region := id+1} env e v t n cost) :
      Step s (id, .decl .const x e, env) {t.assign c v with region := 0} (n+1) cost
  | discard {id env es v t n cost} (value : Value {s with region := id+1} env (.arr es) v t n cost) :
      Step s (id, .expr (.arr es), env) {t with region := 0} (n+1) cost

inductive Trace : State World.probe → List LinkedUnit → State World.probe → Nat → Nat → Prop where
  | nil (s) : Trace s [] s 0 0
  | cons {s u t n cost us last m price} (first : Step s u t n cost) (rest : Trace t us last m price) :
      Trace s (u :: us) last (max n m) (max cost price)

section
variable {s t : State World.probe} {env : Env} {es : List Expr} {vs : List Val}
  {n frames need cost : Nat} {u : LinkedUnit} {us : List LinkedUnit}

private theorem Arguments.machine (args : Arguments s env es vs n frames need)
    (w : World) (d : Display) (k : List Machine.Frame) (m : Nat) :
    Machine.run (m + frames + 1) (.args env es, k) (linkState w d s) =
      if need ≤ m then Machine.run m (.ret (.vals vs), k) (linkState w d s) else .fuel := by
  induction args generalizing m k with
  | nil => rw [ite_eq_left (Nat.zero_le m)]; rfl
  | @text es vs n frames need x tail ih =>
    rw [show m + (frames+4) + 1 = m+1 + frames + 1 + 3 by omega,
      OrderedMachine.literalHead (e := .str x) (v := .str x) rfl, ih]
    by_cases h : need ≤ m+1
    · rw [ite_eq_left h, ite_eq_left (by omega)]
      match vs with
      | [] | [_] | _ :: _ :: _ => rfl
    · rw [ite_eq_right h, ite_eq_right (by omega)]
  | @binding es vs n frames need x v read tail ih =>
    have head (j : Nat) :
        Machine.run (j+3) (.args env (.var x :: es), k) (linkState w d s) =
          Machine.run j (.args env es, .argTail [v] :: k) (linkState w d s) := by
      change Machine.run (j+1+1) (.expr env (.var x), .argHead env false es :: k) _ = _
      rw [MachineProjection.Reads.named (read w d)]
      rfl
    rw [show m + (frames+4) + 1 = m+1 + frames + 1 + 3 by omega, head, ih]
    by_cases h : need ≤ m+1
    · rw [ite_eq_left h, ite_eq_left (by omega)]
      match vs with
      | [] | [_] | _ :: _ :: _ => rfl
    · rw [ite_eq_right h, ite_eq_right (by omega)]
  | @spread x c a b o es vs n frames need bound live found snapshot native tail ih =>
    have read : readVar env x (linkState w d s) = .ok (.obj a) (linkState w d s) := by
      have cell : (linkState w d s).cellAt c = some ⟨some (.obj a), b⟩ := live
      simp only [readVar, bound, M.bind_apply, getState, cell]
      rfl
    have iteration : NativeArrayIteration (linkState w d s) := by
      obtain ⟨⟨p, hp, pp, it⟩, ⟨q, hq, pq, next⟩⟩ := native
      exact ⟨⟨p, hp, pp, it⟩, ⟨q, hq, pq, next⟩⟩
    have record : (linkState w d s).objAt a = some o := found
    -- The iterator sees the remaining tail frames, the empty argument
    -- step and the saved argTail. The tail itself sees one extra tick.
    rw [show m + (frames+4) + 1 = m+1 + frames + 1 + 1 + 1 + 1 by omega]
    change Machine.run (m+1 + frames + 1 + 1 + 1)
      (.expr env (.var x), .argHead env true es :: k) (linkState w d s) = _
    rw [MachineProjection.Reads.named read,
      MachineDenseSpread.spreadHead env a (snapshot.texts.map Val.str) es k (m+1 + frames + 1)
        (snapshot.texts.length+1) (snapshot.iterate record iteration _ _)]
    by_cases h : snapshot.texts.length+1 ≤ m+1 + frames + 1
    · rw [ite_eq_left h, ih]
      by_cases enough : need ≤ m+1
      · rw [ite_eq_left enough, ite_eq_left (by omega)]
        match vs with
        | [] | [_] | _ :: _ :: _ => rfl
      · rw [ite_eq_right enough, ite_eq_right (by omega)]
    · rw [ite_eq_right h, ite_eq_right (by omega)]

private theorem Step.machine (row : Step s u t n cost) (w : World) (d : Display) (fuel : Nat) :
    CoreJS.inRegion u.id (Machine.execStmt fuel u.env u.stmt) (linkState w d s) =
      if fuel < cost then .fuel else .ok .normal (linkState w d t) := by
  cases row with
  | record built => exact built.machine w d fuel
  | @declare id env x e v mid n cost c bound value =>
    cases value with
    | text | number =>
      match fuel with
      | 0 | 1 => rfl
      | m+2 =>
        simp only [show m+2 < 4 ↔ m < 2 by omega, LinkedUnit.id, LinkedUnit.env, LinkedUnit.stmt]
        exact SharedPrefix.literalWrite (by decide) bound rfl m
    | @array es vs n frames need a _ args made =>
      apply MachineDenseSpread.budgetOfRun
      intro m w d
      have allocated := wi_alloc (display := d) w (arrayObject vs) {s with region := id+1}
      rw [made, transportResult] at allocated
      have ran := args.machine w d [.arrayDone, .declStmt env .const x] (m+2)
      change Machine.run (m+2 + frames + 1) (.args env es, _) {linkState w d s with region := id+1} = _ at ran
      simp only [LinkedUnit.id, LinkedUnit.env, LinkedUnit.stmt, CoreJS.inRegion, modifyState, M.bind_apply]
      have exec : Machine.execStmt (m + frames + 5) env (.decl .const x (.arr es))
          {linkState w d s with region := id+1} =
          if 0 < m ∧ need ≤ m+2 then .ok .normal ((linkState w d mid).assign c (.obj a)) else .fuel := by
        change (Machine.run (m + frames + 3) (.args env es, [.arrayDone, .declStmt env .const x]) >>=
          Machine.Ret.flow?) {linkState w d s with region := id+1} = _
        rw [show m + frames + 3 = m+2 + frames + 1 by omega, M.bind_apply, ran]
        by_cases h : need ≤ m+2
        · rw [ite_eq_left h, ← M.bind_apply, MachineDenseSpread.declared bound allocated]
          cases m <;> simp [h]
        · rw [ite_eq_right h, ite_eq_right (fun p => h p.2)]
      rw [exec]
      by_cases enough : 0 < m ∧ need ≤ m+2 <;> simp only [enough, ↓reduceIte] <;> rfl
  | @discard id env es v mid n cost value =>
    cases value with
    | @array _ vs n frames need a _ args made =>
      apply MachineDenseSpread.budgetOfRun
      intro m w d
      have allocated := wi_alloc (display := d) w (arrayObject vs) {s with region := id+1}
      rw [made, transportResult] at allocated
      have ran := args.machine w d [.arrayDone, .exprStmt] (m+2)
      change Machine.run (m+2 + frames + 1) (.args env es, _) {linkState w d s with region := id+1} = _ at ran
      simp only [LinkedUnit.id, LinkedUnit.env, LinkedUnit.stmt, CoreJS.inRegion, modifyState, M.bind_apply]
      have exec : Machine.execStmt (m + frames + 5) env (.expr (.arr es))
          {linkState w d s with region := id+1} =
          if 0 < m ∧ need ≤ m+2 then .ok .normal (linkState w d mid) else .fuel := by
        change (Machine.run (m + frames + 3) (.args env es, [.arrayDone, .exprStmt]) >>=
          Machine.Ret.flow?) {linkState w d s with region := id+1} = _
        rw [show m + frames + 3 = m+2 + frames + 1 by omega, M.bind_apply, ran]
        by_cases h : need ≤ m+2
        · rw [ite_eq_left h, ← M.bind_apply, MachineDenseSpread.discarded allocated]
          cases m <;> simp [h]
        · rw [ite_eq_right h, ite_eq_right (fun p => h p.2)]
      rw [exec]
      by_cases enough : 0 < m ∧ need ≤ m+2 <;> simp only [enough, ↓reduceIte] <;> rfl

theorem Trace.machine (rows : Trace s us t n cost) (w : World) (d : Display) (fuel : Nat) :
    Machine.runUnits fuel us (linkState w d s) =
      if fuel < cost then .fuel else .ok () (linkState w d t) := by
  induction rows with
  | nil => rw [ite_eq_right (Nat.not_lt_zero fuel)]; rfl
  | @cons s u mid n cost us last m price first rest ih =>
    rw [MachinePrefix.runCons u us (first.machine w d fuel)]
    by_cases h : fuel < cost
    · rw [ite_eq_left h, ite_eq_left (show fuel < max cost price by omega)]
    · rw [ite_eq_right h, ih]
      simp only [show (fuel < max cost price) ↔ fuel < price by omega]

end

/-- Compare completed traces, keeping every machine fuel bound. The right trace
also carries the left depth for callers that still store that index. -/
def pairTraces? {s t u : State World.probe} {us vs : List LinkedUnit} {n m cost price : Nat}
    (left : Trace s us t n cost) (right : Trace s vs u m price) :
    Option (PLift (Trace s vs t n cost ∧ ∀ (w : World) (d : Display) (fuel : Nat),
      Machine.runUnits fuel us (linkState w d s) = Machine.runUnits fuel vs (linkState w d s))) := do
  let .isTrue depth := (inferInstance : Decidable (n = m)) | none
  let .isTrue budget := (inferInstance : Decidable (cost = price)) | none
  let ⟨same⟩ ← StateMatch.probe t u
  return ⟨⟨by rw [same, depth, budget]; exact right, fun w d fuel => by
    rw [left.machine, right.machine, same, budget]⟩⟩

private def arguments? (plain : Bool) (s : State World.probe) (env : Env) (tables : List Addr) :
    (es : List Expr) → Option ((vs : List Val) × (n : Nat) × (frames : Nat) × (need : Nat) ×
      Option (List JSString) × PLift (Arguments s env es vs n frames need))
  | [] => some ⟨[], 1, 0, 0, none, ⟨.nil⟩⟩
  | .str x :: es => do
    let ⟨vs, n, frames, need, _, ⟨tail⟩⟩ ← arguments? plain s env tables es
    return ⟨.str x :: vs, max 1 n + 1, frames+4, need-1, none, ⟨.text x tail⟩⟩
  | .var x :: es => do
    guard plain
    let ⟨addr, bound⟩ ← (env.vars.lookup x).attach
    match live : s.cellAt addr with
    | some ⟨some v, _⟩ =>
      let ⟨vs, n, frames, need, _, ⟨tail⟩⟩ ← arguments? plain s env tables es
      return ⟨v :: vs, max 1 n + 1, frames+4, need-1, none, ⟨.binding (by
        intro w d
        have cell : (linkState w d s).cellAt addr = _ := live
        simp only [readVar, bound, M.bind_apply, getState, cell]
        rfl) tail⟩⟩
    | _ => none
  | .spreadArg (.var x) :: es => do
    guard (!plain)
    let some c := (env.vars.lookup x).attach | none
    guard (tables.contains c.val)
    match live : s.cellAt c.val with
    | some ⟨some (.obj a), _⟩ =>
      let some o := (s.objAt a).attach | none
      let snapshot ← denseStringSnapshot? o.val
      let ⟨native⟩ ← nativeArrayIteration? s
      let ⟨vs, n, frames, need, _, ⟨tail⟩⟩ ← arguments? plain s env tables es
      let depth := snapshot.texts.length+1
      return ⟨snapshot.texts.map Val.str ++ vs, max depth n + 1, frames+4,
        max (depth - (frames+2)) (need-1), some snapshot.texts,
        ⟨.spread c.property live o.property snapshot native tail⟩⟩
    | _ => none
  | _ => none

/-- Match the original projection's shape retention: literal tables
include the empty table. A spread result can supply a later operand only
when its first string can carry the padding for the remaining strings. -/
private def reusable (es : List Expr) (vs : List Val) (depth : Nat) : Bool :=
  es.all (· matches .str _) || (!vs.isEmpty && vs.length + 1 ≤ depth)

private def value? (plain : Bool) (s : State World.probe) (env : Env) (tables : List Addr) :
    (e : Expr) → Option ((v : Val) × (t : State World.probe) × (n : Nat) × (cost : Nat) ×
      Bool × Option (List JSString) × PLift (Value s env e v t n cost))
  | .str x => some ⟨_, _, _, 4, false, none, ⟨.text x⟩⟩
  | .num x => some ⟨_, _, _, 4, false, none, ⟨.number x⟩⟩
  | .arr es => do
    let ⟨vs, n, frames, need, texts, ⟨args⟩⟩ ← arguments? plain s env tables es
    match made : alloc (arrayObject vs) s with
    | .ok a t => return ⟨.obj a, t, n+1, frames+3+max 3 need, reusable es vs n, texts, ⟨.array args made⟩⟩
    | _ => none
  | _ => none

private def step? (plain : Bool) (s : State World.probe) (tables : List Addr) :
    (u : LinkedUnit) → Option ((t : State World.probe) × (n : Nat) × (cost : Nat) × List Addr ×
      Option (List JSString) × PLift (Step s u t n cost))
  | (id, .decl .const x (.obj ps), env) => do
    guard plain
    let ⟨t, _, ⟨built⟩⟩ ← ReachedRecord.build? s (id, .decl .const x (.obj ps), env)
    return ⟨t, _, _, [], none, ⟨.record built⟩⟩
  | (id, .decl .const x e, env) => do
    let some c := (env.vars.lookup x).attach | none
    guard (c.val.region == id+1 && (s.cellAt c.val).isSome)
    let ⟨v, t, n, cost, keep, texts, ⟨value⟩⟩ ← value? plain {s with region := id+1} env tables e
    -- If the spread cannot be projected at its original depth, the
    -- projection forgets every table, including unrelated suppliers.
    let next := match e with
      | .arr _ => if keep then c.val :: tables else []
      | _ => tables.filter (· != c.val)
    return ⟨{t.assign c.val v with region := 0}, n+1, cost, next, texts, ⟨.declare c.property value⟩⟩
  | (id, .expr (.arr es), env) => do
    let ⟨_, t, n, cost, keep, texts, ⟨value⟩⟩ ← value? plain {s with region := id+1} env tables (.arr es)
    -- Discarding the result does not suppress the iterator or preserve
    -- projection facts when the original array fails the depth check.
    let next := if keep then tables else []
    return ⟨{t with region := 0}, n+1, cost, next, texts, ⟨.discard value⟩⟩
  | _ => none

/-- For a renamed single spread, retain the strings read by that row
from this execution. The other schedule supplies its own snapshot. -/
private def traceWith? (plain : Bool) (watch : Option Nat) (s : State World.probe) (tables : List Addr) :
    (us : List LinkedUnit) → Option ((t : State World.probe) × (n : Nat) × (cost : Nat) ×
      List Addr × Option (List JSString) × PLift (Trace s us t n cost))
  | [] => some ⟨s, 0, 0, tables, none, ⟨.nil s⟩⟩
  | u :: us => do
    guard (u.id+1 < s.heap.size && u.id+1 < s.cells.size)
    let ⟨mid, n, cost, next, texts, ⟨first⟩⟩ ← step? plain s tables u
    let ⟨last, m, price, retained, later, ⟨rest⟩⟩ ← traceWith? plain watch mid next us
    let seen := if watch == some u.id then texts else later
    return ⟨last, max n m, max cost price, retained, seen, ⟨.cons first rest⟩⟩

def trace? := @traceWith? false

/-- Compare the exact prefix without consulting iterator contracts. A read
must succeed at its own position in each original schedule. -/
def plainTrace? (s : State World.probe) (us : List LinkedUnit) :=
  traceWith? true none s [] us

private def copy (u : LinkedUnit) : Bool :=
  match u.stmt with
  | .decl .const _ (.arr es) => es.any (· matches .spreadArg (.var _))
  | _ => false

/-- An unchanged tail is lifted by the checked schedule. Keep the
original literal subset without replaying its allocations. -/
private def literalTail (s : State World.probe) (u : LinkedUnit) : Bool := Id.run do
  unless u.id+1 < s.heap.size && u.id+1 < s.cells.size do return false
  match u.stmt with
  | .decl .const x e =>
    let some c := u.env.vars.lookup x | return false
    unless c.region == u.id+1 && (s.cellAt c).isSome do return false
    match e with
    | .num _ | .str _ => return true
    | .arr es => return es.all (· matches .str _)
    | _ => return false
  | .expr (.arr es) => return es.all (· matches .str _)
  | _ => return false

/-- Both traces start from the actual common link state. Only the audit
interprets their shared depth as a recursive evaluator bound. -/
inductive Checked (ps : List HostPromise) (p q : Program) : Prop where
  | mk (work : MachineFamily.Prepared p q) (offered : HostPromise.nativeArrayIteration ∈ ps)
      (saved : JointPlacement.Saved (fun _ => True) work) {last n cost}
      (left : Trace work.pair.before.ready work.left last n cost)
      (right : Trace work.pair.before.ready work.right last n cost) : Checked ps p q

/-- A copy rotation moves each row of the second block across the
first block. Its first index is the last row of the first block;
its smallest index is the start. Check each descending run before
rotating the original rows, including their captured environments. -/
private def rotation? (us tail : List LinkedUnit) (script : List Nat) : Option (List LinkedUnit) := do
  let first :: _ := script | none
  guard (first+1 < us.length)
  let start := script.foldl min first
  let width := first+1 - start
  let (pre, group) := us.splitAt start
  -- The projection leaves expression statements as written. Only
  -- literal discards can cross a declaration in its exchange script.
  guard (group.all fun u => match u.stmt with
    | .expr (.arr es) => es.all (· matches .str _)
    | _ => true)
  -- Scalar declarations can cross each other or a discarded literal
  -- array. Two discards have no declaration to justify their exchange.
  if group.all (fun u => u.stmt matches .decl .const _ (.str _) | .decl .const _ (.num _) |
      .expr (.arr _)) then
    guard (pre.any copy || tail.any copy)
    let mut order := group.toArray
    for pos in script do
      let i := pos - start
      let some l := order[i]? | none
      let some r := order[i+1]? | none
      guard (l.id != r.id && ((l.stmt matches .decl ..) || (r.stmt matches .decl ..)))
      order := (order.setIfInBounds i r).setIfInBounds (i+1) l
    let target := order.toList
    guard (ExchangeScript.scriptFor group target == some (script.map (· - start)))
    return pre ++ target
  let (left, right) := group.splitAt width
  guard (script.length == width * right.length)
  let some head := left.head? | none
  let later := copy head
  -- For two single-source copies, both orders must find each supplier
  -- in the reached tables. A read of the peer fails in one order.
  let peers := script.length == 1 && group.all (fun u =>
    u.stmt matches .decl .const _ (.arr [.spreadArg (.var _)]))
  guard (peers || (left.all (fun u => copy u == later) && right.all (fun u => copy u != later)))
  let mut rest := script
  let reversed := left.reverse
  for r in right, offset in [:right.length] do
    let mut index := first + offset
    for l in reversed do
      let pos :: tail := rest | none
      guard (pos == index && l.id != r.id)
      rest := tail
      index := index - 1
  return pre ++ right ++ left

private def literalSupplier (pre : List LinkedUnit) (cell : Addr) : Bool :=
  pre.any fun u => match u.stmt with
    | .decl .const x (.arr es) => u.env.vars.lookup x == some cell && es.all (· matches .str _)
    | _ => false

/-- For one adjacent swap, compare the declarations without the renamed
operand. This checks the destination, receiver and all untouched rows.
Both original traces must still read equal strings at this row. -/
private def rename? (rotated target : List LinkedUnit) (script : List Nat) (i : Nat) :
    Option Nat := do
  let [pos] := script | none
  guard (i == pos || i == pos+1)
  let a ← rotated[i]?
  let b ← target[i]?
  let .decl .const x (.arr [.spreadArg (.var src)]) := a.stmt | none
  let .decl .const y (.arr [.spreadArg (.var dst)]) := b.stmt | none
  guard (src != dst)
  let left ← a.env.vars.lookup src
  let right ← b.env.vars.lookup dst
  guard (literalSupplier (rotated.take pos) left && literalSupplier (target.take pos) right)
  let _ ← sameUnits? (rotated.set i (a.id, .decl .const x (.arr []), a.env))
    (target.set i (b.id, .decl .const y (.arr []), b.env))
  return a.id

/-- A changed binding uses unchanged syntax. Only a changed spread name
requires a separate snapshot comparison, identified by the original ID. -/
private def captures? (rotated target : List LinkedUnit) (script : List Nat) : Option (Option Nat) :=
  match compareUnits rotated target with
  | .ok _ => some none
  | .error why => match why.get with
    | .statement i _ => (rename? rotated target script i).map some
    | .scopeBinding i _ name => do
      let row ← rotated[i]?
      let peer ← target[i]?
      let .decl .const dst (.arr args) := row.stmt | none
      guard (name != dst && args.any fun
        | .spreadArg (.var src) => src == name
        | _ => false)
      let replacement ← peer.env.vars.lookup name
      let env := {row.env with vars := (name, replacement) :: row.env.vars}
      let _ ← sameUnits? (rotated.set i (row.id, row.stmt, env)) target
      return none
    | _ => none

/-- All rows are active, so the script selects the same positions
before and after flattening. Each spread must read a reached table.
A copy need retain its shape only if a later row reads it. -/
def joint? (ps : List HostPromise) (work : MachineFamily.Prepared p q) (plan : Option (List Nat))
    (boundary : MachineFamily.Boundary work.pair) :
    Option (MachineFamily.Checked p q × PLift (Checked ps p q)) := do
  let script ← plan
  let .isTrue offered := (inferInstance : Decidable (HostPromise.nativeArrayIteration ∈ ps)) | none
  guard (work.rows.before.full.all (fun u => !u.stmt.inert) &&
    work.rows.after.full.all (fun u => !u.stmt.inert))
  let us := work.left
  let vs := work.right
  let tail := work.rows.before.units.drop work.count
  let rotated ← rotation? us tail script
  let watch ← captures? rotated vs script
  let start := work.pair.before.ready
  let _ ← nativeArrayIteration? start
  let ⟨t, _, _, before, xs, ⟨left⟩⟩ ← trace? watch start [] us
  let ⟨_, _, _, after, ys, ⟨right⟩⟩ ← trace? watch start [] vs
  if watch.isSome then guard (xs.isSome && xs == ys)
  let ⟨aligned, runs⟩ := (← pairTraces? left right).down
  -- Equal concrete states can retain different projection facts: a
  -- spread that loses its shape clears only the tables preceding it.
  -- Check a nonliteral common tail once, using facts valid on both sides.
  unless tail.all (literalTail start) do
    let shared := before.filter (after.contains ·)
    guard (trace? none t shared tail).isSome
  let saved ← JointPlacement.finishMachineFor (fun _ => True) work (Thunk.mk fun _ => some ⟨boundary⟩)
    (fun w _ d fuel => runs w d (fuel+2))
  return (saved.checked.unconditional, ⟨.mk work offered saved left aligned⟩)

/-- Filtering host reads can narrow observations, but cannot remove or
synthesize the separate native iterator contract. -/
theorem native_after_writes (written : List HostRef) (ps : List HostPromise) :
    HostPromise.nativeArrayIteration ∈ (HostPromise.withoutReads written ps).1 ↔
    HostPromise.nativeArrayIteration ∈ ps := by
  induction ps with
  | nil => simp [HostPromise.withoutReads]
  | cons p ps ih =>
    simp only [HostPromise.withoutReads]
    cases h : HostPromise.omitReads written p with
    | none =>
      have ne : HostPromise.nativeArrayIteration ≠ p := by
        intro eq
        subst p
        simp [HostPromise.omitReads, HostPromise.reads] at h
      simpa only [List.mem_cons, ne, false_or] using ih
    | some kept =>
      have same : HostPromise.nativeArrayIteration = kept.1 ↔ HostPromise.nativeArrayIteration = p := by
        unfold HostPromise.omitReads at h
        split at h
        · cases h
          exact Iff.rfl
        · cases p <;> try contradiction
          dsimp only at h
          split at h
          · cases h
            simp
          · contradiction
      simp only [List.mem_cons]
      exact or_congr same ih

/-- No amount of filtering unrelated host facts licenses a dense
exchange without the original deployment promise. -/
theorem joint_without_native (written : List HostRef) {ps : List HostPromise}
    (missing : HostPromise.nativeArrayIteration ∉ ps) (work : MachineFamily.Prepared p q)
    (plan : Option (List Nat)) (boundary : MachineFamily.Boundary work.pair) :
    joint? (HostPromise.withoutReads written ps).1 work plan boundary = none := by
  cases joint? (HostPromise.withoutReads written ps).1 work plan boundary with
  | none => rfl
  | some result =>
    cases result.2.down with
    | mk _ offered _ _ _ => exact False.elim (missing ((native_after_writes written ps).mp offered))

end EsmSplit.Approaches.Operations.DenseDecision

end
