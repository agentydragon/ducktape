module

public import Checker.JointPlacementMachine
public import Checker.Machine.Prefix
public import Checker.Machine.Exchange
public import Checker.Schedule.Prepare
public import Checker.Machine.Statement

public section

namespace Debundle.Checker.Compose

open CoreJS CoreJS.LinkedBehavior Statement

private def restrictPrefix {ps : List HostPromise} {s us} {a b : Bool}
    (budget : MachinePrefix.PrefixBudgetFor (Domain ps a) s us) (use : a = true → b = true) :
    MachinePrefix.PrefixBudgetFor (Domain ps b) s us :=
  ⟨budget.threshold, budget.next, fun fuel w hw => budget.run fuel w (fun h => hw (use h))⟩

/-- A maximal explained prefix. Unsupported input remains in the
obligation; it is never treated as having no effect. -/
structure Front (proof : State World.probe → List LinkedUnit → Type) (s : State World.probe)
    (xs : List LinkedUnit) where
  done : List LinkedUnit
  rest : List LinkedUnit
  split : xs = done ++ rest
  budget : proof s done

/-- One traversal for every strength. The evidence determines both the
successor and how the threshold and world domain accumulate. -/
structure Laws (row : State World.probe → LinkedUnit → Type)
    (proof : State World.probe → List LinkedUnit → Type) where
  check : ∀ s u, Option (row s u)
  next : ∀ {s u}, row s u → State World.probe
  empty : ∀ s, proof s []
  prepend : ∀ {s u us} (first : row s u), proof (next first) us → proof s (u :: us)

/-- The only traversal of submitted statements. A local law sees the
current row and cursor, never the unvisited tail. It can return a new
cursor and a proof transformer, or leave the remaining word untouched.
Force the successor only after the stop branch releases the old cursor.
This lets a successful step consume the store it just checked. -/
structure Driver (cursor : Type) (evidence : cursor → List LinkedUnit → Type) where
  stop : ∀ c us, evidence c us
  step : ∀ c u, Option (Unit → (next : cursor) × (∀ tail, evidence next tail → evidence c (u :: tail)))

def Driver.scan {cursor evidence} (driver : Driver cursor evidence) (c : cursor) :
    (us : List LinkedUnit) → evidence c us
  | [] => driver.stop c []
  | u :: us =>
    match driver.step c u with
    | none => driver.stop c (u :: us)
    | some advance =>
      let ⟨next,extend⟩ := advance ()
      extend us (driver.scan next us)

/-- Keep each successful derivation once. Choosing a shorter cut only
composes the saved proofs up to that cut, without repeating any checks. -/
structure History (proof : State World.probe → List LinkedUnit → Type)
    (s : State World.probe) (us : List LinkedUnit) where
  count : Nat
  take : Nat → Front proof s us

def Laws.history {row proof} (laws : Laws row proof) (s : State World.probe) (us : List LinkedUnit) :
    History proof s us :=
  let driver : Driver (State World.probe) (History proof) := {
    stop := fun t xs => ⟨0,fun _ => ⟨[],xs,rfl,laws.empty t⟩⟩
    step := fun t u => do
      let head ← laws.check t u
      return fun _ => ⟨laws.next head,fun xs more =>
        ⟨more.count+1, fun
          | 0 => ⟨[],u :: xs,rfl,laws.empty t⟩
          | k+1 =>
            let tail := more.take k
            ⟨u :: tail.done,tail.rest,congrArg (u :: ·) tail.split,laws.prepend head tail.budget⟩⟩⟩ }
  driver.scan s us

def Laws.scan {row proof} (laws : Laws row proof) (s : State World.probe) (us : List LinkedUnit) :
    Front proof s us :=
  let steps := laws.history s us
  steps.take steps.count

/-- A row can be evaluated on only one side if its inputs are reached
in a different order. Hold it on both sides and repeat until the two
remainders refer to the same occurrences. Each pass that continues must
add an occurrence. Only a pair of proven exits can ignore the inventory
of an unreachable tail. -/
def align {α β : Type} (left : Std.HashSet Nat → α) (right : Std.HashSet Nat → β)
    (pendingL : α → List LinkedUnit) (pendingR : β → List LinkedUnit)
    (exit : List LinkedUnit → Bool) (held : Std.HashSet Nat) : Nat → Option (α × β)
  | 0 => none
  | fuel+1 => do
    let l := left held
    let r := right held
    let xs := pendingL l
    let ys := pendingR r
    if (xs.isEmpty && ys.isEmpty) || (exit xs && exit ys) then return (l,r)
    let ids := fun (us : List LinkedUnit) => us.foldl (fun m u => m.insert u.id) ({} : Std.HashSet Nat)
    let a := ids xs
    let b := ids ys
    if a.size == b.size && xs.all (fun u => b.contains u.id) then return (l,r)
    let next := (xs ++ ys).foldl (fun m u => m.insert u.id) held
    guard (next.size > held.size)
    align left right pendingL pendingR exit next fuel

abbrev Budget (ps : List HostPromise) (s : State World.probe) (us : List LinkedUnit) :=
  (used : Bool) × MachinePrefix.PrefixBudgetFor (Domain ps used) s us

private def exactLaws (ps : List HostPromise) (native : Bool) :
    Laws (fun s u => (used : Bool) × MachineDeclaration.BudgetFor (Domain ps used) s u) (Budget ps) where
  check := step? native ps
  next := fun b => b.2.next
  empty := fun s => ⟨false, .empty s⟩
  prepend := fun ⟨a, head⟩ ⟨b, tail⟩ =>
    let first : MachineDeclaration.BudgetFor (Domain ps (a || b)) _ _ :=
      ⟨head.threshold,head.next,fun fuel w hw => head.run fuel w (fun h => hw (by simp [h]))⟩
    ⟨a || b, .prepend first (restrictPrefix tail (fun h => by simp [h]))⟩

/-- Find the proof first, then build the next store. The success branch then
consumes the old one. `update?` comes first only for speed: it finds a binding
update in one pass. -/
private def advance? (ps : List HostPromise) (native : Bool) (s : State World.probe) (u : LinkedUnit) :
    Except {t // t = s} ((used : Bool) × MachineDeclaration.BudgetFor (Domain ps used) s u) := do
  if let some write := MachineDeclaration.update? s u then
    let b := write.budget
    return ⟨false,b.threshold,b.next,fun fuel w _ => b.run fuel w trivial⟩
  if let some x := Footprint.completes? ps s u then return x.budget
  let some b := form? native ps s u | throw ⟨s,rfl⟩
  return b

/-- Stream the maximal exact prefix. Return its length so a barrier leaves
the proven rows available for sharing. The prefix list itself occurs only
in types, and a failed step gives back its input store. -/
private def scanPrefix (ps : List HostPromise) (s : State World.probe) (us : List LinkedUnit) (nativeSpread : Bool) :
    (n : Nat) × Budget ps s (us.take n) :=
  go (pre := []) us 0 rfl ⟨false, .empty s⟩
where
  go {pre : List LinkedUnit} (remaining : List LinkedUnit) (n : Nat) (count : pre.length = n)
      (base : Budget ps s pre) : (k : Nat) × Budget ps s ((pre ++ remaining).take k) :=
    match remaining with
    | [] => ⟨n, by simpa only [← count, List.append_nil, List.take_length] using base⟩
    | u :: tail =>
      let ⟨a,cost,t,ran⟩ := base
      match advance? ps nativeSpread t u with
      | .error ⟨stopped,eq⟩ => ⟨n, by
        rw [← count, List.take_left]
        exact ⟨a,cost,stopped,by rw [eq]; exact ran⟩⟩
      | .ok ⟨b,threshold,next,step⟩ =>
        let more : Budget ps s (pre ++ [u]) := ⟨a || b, max cost threshold, next, by
          intro fuel w hw d
          rw [MachineExchange.append, M.bind_apply, ran fuel w (fun h => hw (by simp [h])) d]
          by_cases low : fuel < cost
          · rw [ite_eq_left low, ite_eq_left (by omega)]
          rw [ite_eq_right low]
          change Machine.runUnits fuel [u] (linkState w d t) = _
          rw [MachinePrefix.runCons u [] (step fuel w (fun h => hw (by simp [h])) d)]
          simp only [show fuel < max cost threshold ↔ fuel < threshold by omega]
          rfl⟩
        (List.append_assoc pre [u] tail) ▸ go (pre := pre ++ [u]) tail (n+1) (by simp [count]) more

def prefix? (ps : List HostPromise) (s : State World.probe) (us : List LinkedUnit) (nativeSpread := false) :
    Option (Budget ps s us) := do
  let ⟨n,base⟩ := scanPrefix ps s us nativeSpread
  if h : n = us.length then return (by simpa only [h,List.take_length] using base)
  none

/-- Share only the completed part of the common prefix, after checking
its scopes and first tick. A failed comparison restarts both scans. -/
private def sharedCut (ps : List HostPromise) (s : State World.probe) (us vs : List LinkedUnit) (native : Bool) :
    (k : Nat) × Budget ps s (us.take k) × Budget ps s (vs.take k) := Id.run do
  let empty : (k : Nat) × Budget ps s (us.take k) × Budget ps s (vs.take k) :=
    ⟨0,⟨false,.empty s⟩,false,.empty s⟩
  let limit := MachineExchange.commonPrefixLength us vs
  if limit == 0 then return empty
  let ⟨n,front⟩ := scanPrefix ps s (us.take limit) native
  let k := min n limit
  if k == 0 then return empty
  let left := us.take k
  let right := vs.take k
  let base : Budget ps s left := by simpa only [List.take_take] using front
  if let .ok ⟨ordered⟩ := MachineExchange.checkOrdered left right then
    if ok : left.isEmpty = right.isEmpty ∧ OrderedMachine.sameStart left right = true then
      return ⟨k,base,base.1,base.2.threshold,base.2.next,by
        intro n w hw d
        exact (OrderedMachine.runUnits_from_two ok.1
          (fun m => congrFun (ordered.runs w m) (linkState w d s)) n (fun _ => ok.2)).symm.trans
            (base.2.run n w hw d)⟩
  return empty

/-- The two cuts are the input to every consumer. A weaker request
continues at these states and inherits exactly these outstanding rows. -/
structure Cuts (ps : List HostPromise) (s : State World.probe) (us vs : List LinkedUnit) where
  left : Front (Budget ps) s us
  right : Front (Budget ps) s vs

private def extend {ps s pre} (base : Budget ps s pre) {us}
    (tail : Front (Budget ps) base.2.next us) : Front (Budget ps) s (pre ++ us) :=
  let used := base.1 || tail.budget.1
  let start := restrictPrefix (b := used) base.2 (fun h => by simp [used,h])
  ⟨pre ++ tail.done,tail.rest,by rw [List.append_assoc]; exact congrArg (pre ++ ·) tail.split, used,
    start.extend (restrictPrefix (b := used) tail.budget.2 (fun h => by simp [used,h]))⟩

/-- A cut is closed when all source occurrences in it rank inside the
same target prefix. A checked bijection makes containment sufficient.
The actual machine equations below still check both selected prefixes. -/
private def lastClosed (index : Schedule.Inventory) (start limit : Nat) : Nat := Id.run do
  let mut greatest := start
  let mut closed := 0
  for offset in [:limit] do
    let i := start + offset
    greatest := max greatest (index.val.rank i)
    if greatest ≤ i + 1 then closed := offset + 1
  return closed

/-- A single rotation has no closed interior cut. If either order stops
inside it, the whole interval remains pending. Otherwise both final budgets
suffice. Keep per-row history only when a shorter cut could be selected. -/
private def scanTails (ps : List HostPromise) (native : Bool) (index : Schedule.Inventory) (k : Nat)
    (s t : State World.probe) (xs ys : List LinkedUnit) :
    Front (Budget ps) s xs × Front (Budget ps) t ys := Id.run do
  let n := xs.length
  if n == ys.length && lastClosed index k (n-1) == 0 && lastClosed index k n == n then
    let pending : Front (Budget ps) s xs × Front (Budget ps) t ys :=
      ⟨⟨[],xs,rfl,false,.empty s⟩,⟨[],ys,rfl,false,.empty t⟩⟩
    let some left := prefix? ps s xs native | return pending
    let some right := prefix? ps t ys native | return pending
    return ⟨⟨xs,[],(List.append_nil xs).symm,left⟩,⟨ys,[],(List.append_nil ys).symm,right⟩⟩
  let laws := exactLaws ps native
  let left := laws.history s xs
  let right := laws.history t ys
  let stop := lastClosed index k (min left.count right.count)
  return (left.take stop, right.take stop)

def scanPair (ps : List HostPromise) (s : State World.probe) (us vs : List LinkedUnit) (native : Bool)
    (inventory : Option Schedule.Inventory := Schedule.inventory? us vs) :
    Option (Cuts ps s us vs) := do
  let some index := inventory | none
  let ⟨k,a,b⟩ := sharedCut ps s us vs native
  let (left,right) := scanTails ps native index k a.2.next b.2.next (us.drop k) (vs.drop k)
  return ⟨(List.take_append_drop k us) ▸ extend a left, (List.take_append_drop k vs) ▸ extend b right⟩

/-- Both budgets must give the same result at every fuel. Retain the
prefix in the obligation; it can exclude low fuel at a later crossing. -/
def compareAt {ps : List HostPromise} {s : State World.probe} {us vs : List LinkedUnit}
    (cuts : Cuts ps s us vs) (offset : Nat)
    (frame : ∀ pre xs ys, Except ExactProjectedSwap.ExchangeRefusal ((used : Bool) ×
      PLift (∀ w, Domain ps used w → ∀ d n, Machine.runUnits (n+offset) (pre ++ xs) (linkState w d s) =
        Machine.runUnits (n+offset) (pre ++ ys) (linkState w d s))))
    (mismatch : Schedule.Inventory → ExactProjectedSwap.ExchangeRefusal → ExactProjectedSwap.ExchangeRefusal :=
      fun _ => id) :
    Except ExactProjectedSwap.ExchangeRefusal ((used : Bool) × PLift (∀ w, Domain ps used w → ∀ d n,
      Machine.runUnits (n+offset) us (linkState w d s) = Machine.runUnits (n+offset) vs (linkState w d s))) := do
  let l := cuts.left
  let r := cuts.right
  let used := l.budget.1 || r.budget.1
  let left := restrictPrefix (b := used) l.budget.2 (fun h => by simp [used,h])
  let right := restrictPrefix (b := used) r.budget.2 (fun h => by simp [used,h])
  let some ⟨_,runs⟩ := MachinePrefix.compareBudgets? left right
    | do
      let why := "different machine thresholds or states after completed statements"
      if let some slots := Schedule.inventory? l.done r.done then
        if let some ⟨_, a, b, _, _⟩ := slots.single?.bind (ExchangeScript.position? l.done) then
          throw (mismatch slots {
            reason := s!"cannot exchange units {a.id} and {b.id}: {why}", units := [a.id,b.id]
            exchange := some ⟨(a.id,b.id), Thunk.mk fun _ => do
              let steps ← Schedule.plan? l.rest r.rest
              ExchangeScript.requestedPairs (l.rest.map (·.id)) steps.toList⟩ })
      throw (why : ExactProjectedSwap.ExchangeRefusal)
  let ⟨more, ⟨rest⟩⟩ ← frame l.done l.rest r.rest
  return ⟨used || more, ⟨by
    intro w hw d n
    have hr : Domain ps more w := fun h => hw (by simp [h])
    replace hw : Domain ps used w := fun h => hw (by simp [h])
    rw [l.split, r.split, MachineExchange.append _ l.done, MachineExchange.append _ r.done,
      M.bind_apply, M.bind_apply, ← runs w hw d (n+offset)]
    have close := rest w hr d n
    rw [MachineExchange.append _ l.done, MachineExchange.append _ l.done, M.bind_apply, M.bind_apply] at close
    exact close⟩⟩

def compareOrders? (ps : List HostPromise) (s : State World.probe) (us vs : List LinkedUnit)
    (nativeSpread := false) :
    Option ((used : Bool) × PLift (∀ w, Domain ps used w → ∀ d fuel,
      Machine.runUnits fuel us (linkState w d s) = Machine.runUnits fuel vs (linkState w d s))) :=
  (scanPair ps s us vs nativeSpread).bind fun cuts => (compareAt cuts 0 fun
    | _, [], [] => .ok ⟨false, ⟨fun _ _ _ _ => rfl⟩⟩
    | _, _, _ => .error "incomplete machine prefix").toOption

/-- Standalone callers supply raw rows, so check captures and multiplicities
here. The layout checker has already prepared both checks. -/
def inferRuns? (ps : List HostPromise) (s : State World.probe) (us vs : List LinkedUnit) :
    Option ((used : Bool) × PLift (∀ w, Domain ps used w → ∀ d fuel,
      Machine.runUnits fuel us (linkState w d s) = Machine.runUnits fuel vs (linkState w d s))) := do
  guard (unmatchedUnitIds us vs).isEmpty
  compareOrders? ps s us vs

def compareFor? {worlds : World → Prop} (ps : List HostPromise)
    (admit : ∀ w, worlds w → HostPromise.Worlds ps w)
    (s : State World.probe) (us vs : List LinkedUnit) :
    Option (PLift (∀ w, worlds w → ∀ d fuel, Machine.runUnits fuel us (linkState w d s) =
      Machine.runUnits fuel vs (linkState w d s))) := do
  let ⟨_, ⟨runs⟩⟩ ← inferRuns? ps s us vs
  return ⟨fun w hw => runs w (fun _ => admit w hw)⟩

def compare? := compareFor? [] noPromises

/-- Every adjacent step in a shortest script removes one inversion.
Checking target ranks directly handles any shortest script without first
constructing a canonical script for comparison. -/
def validatePositions (us vs : List LinkedUnit) (steps : ExchangeScript.Plan) : Option Unit := do
  let inventory ← Schedule.inventory? us vs
  let mut ranks := inventory.val.forward
  let mut positions := steps
  for _ in [:steps.length] do
    let (i,rest) ← positions.uncons
    positions := rest
    let a ← ranks[i]?
    let b ← ranks[i+1]?
    guard (b < a)
    ranks := (ranks.set! i b).set! (i+1) a
  guard (ranks.toList == List.range ranks.size)

/-- When a client supplies positions, validate those positions against
the submitted orders before using the ordinary machine derivation. -/
def compareScript? (s : State World.probe) (us vs : List LinkedUnit) (steps : Option (List Nat)) :
    Option (PLift (∀ w d fuel, Machine.runUnits fuel us (linkState w d s) =
      Machine.runUnits fuel vs (linkState w d s))) := do
  validatePositions us vs (.ofList (← steps))
  let ⟨same⟩ ← compare? s us vs
  return ⟨fun w => same w trivial⟩

def checkFor? {worlds : World → Prop} (ps : List HostPromise)
    (admit : ∀ w, worlds w → HostPromise.Worlds ps w) (work : MachineFamily.Prepared p q)
    (boundary : Thunk (Option (PLift (MachineFamily.Boundary work.pair)))) :
    Option (JointPlacement.Saved worlds work) := do
  let ⟨runs⟩ ← compareFor? ps admit work.pair.before.ready work.left work.right
  JointPlacement.finishMachineFor _ work boundary (fun w hw d n => runs w hw d (n+2))

def check? {p q : Program} := checkFor? (p := p) (q := q) [] noPromises

end Debundle.Checker.Compose

end
