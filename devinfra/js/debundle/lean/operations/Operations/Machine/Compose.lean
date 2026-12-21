module

public import Operations.Arithmetic.Placement
public import Operations.Machine.CallRow
public import Operations.Schedule.Prepare
public import Operations.DenseDecision
public import Operations.ForwardedClosure
public import Operations.RecordRotation
public import Operations.Machine.RegExp
public import Operations.Machine.StringAppendPlacement
public import Operations.Machine.Exchange
public import Operations.Machine.Prefix
public import Operations.Machine.Scope.Check

public section

namespace EsmSplit.Approaches.Operations.Compose

open CoreJS CoreJS.LinkedBehavior

/-- Each step proves its exact exhaustion threshold and post-state in
the state produced by the previous step, regardless of syntax. -/
private def basic? (nativeSpread : Bool) (s : State World.probe) (u : LinkedUnit) : Option (MachineDeclaration.Budget s u) :=
  MachinePrefix.ordinary? nativeSpread s u <|> MachineStringAppendPlacement.retained? s u <|>
    ArithmeticPlacement.row? s u <|> DenseDecision.record? s u <|>
    ForwardedClosure.step? s u <|> CallRow.check? s u

/-- Lift any normal expression law over a discarded number. The machine
spends three transitions before the right operand. An await statement
may suspend at entry, so require its ordinary expression frame. -/
def sequence {s : State World.probe} {id : Nat} {env : Env} {e : Expr}
    (k : Float) (enters : MachineScope.enters e = true) (b : MachineDeclaration.Budget s (id, .expr e, env)) :
    MachineDeclaration.Budget s (id, .expr (.seq (.num k) e), env) :=
  ⟨b.threshold+3, b.next, by
    intro fuel w hw d
    match fuel with
    | 0 | 1 | 2 => rfl
    | n+3 =>
      simp only [Nat.add_lt_add_iff_right]
      cases n with
      | zero => exact b.run 0 w hw d
      | succ n =>
        have step := b.run (n+1) w hw d
        simp only [LinkedUnit.env, LinkedUnit.stmt, Machine.execStmt, MachineScope.enterExpr e enters] at step
        exact step⟩

private def expression? (nativeSpread : Bool) (s : State World.probe) (id : Nat) (env : Env) :
    (e : Expr) → Option (MachineDeclaration.Budget s (id, .expr e, env))
  | .seq (.num k) e => do
    if h : MachineScope.enters e then
      return sequence k h (← expression? nativeSpread s id env e)
    else none
  | e => basic? nativeSpread s (id, .expr e, env)

def row? (nativeSpread : Bool) (s : State World.probe) : (u : LinkedUnit) → Option (MachineDeclaration.Budget s u)
  | (id, .expr e, env) => expression? nativeSpread s id env e
  | u => basic? nativeSpread s u

/-- A descriptor read contributes exactly the derived value, cost and
destination. No fact about a neighboring declaration is required. -/
private def capture? (ps : List HostPromise) (s : State World.probe) :
    (u : LinkedUnit) → Option (MachineDeclaration.BudgetFor (HostPromise.Worlds ps) s u)
  | (id,.decl kind x e,env) => do
    let c ← MachineIntrinsicBudget.capture? ps s env x e kind
    return ⟨c.source.cost+3, {s.assign c.dest c.source.value with region := 0}, by
      intro fuel w hw d
      have read := c.source.derivation.read (s := {linkState w d s with region := id+1})
        (HostPromise.intrinsics_worlds hw) (fun _ _ => rfl)
      exact MachineProjection.Reads.declarationBudget (s := linkState w d s) (id := id)
        read c.bound c.access.live fuel⟩
  | _ => none

theorem noPromises (w : World) (_ : True) : HostPromise.Worlds [] w :=
  fun _ h => nomatch h

private def additional? (ps : List HostPromise) (s : State World.probe) (u : LinkedUnit) :=
  MachineRegExp.row? ps s u <|> capture? ps s u <|>
    RecordRotation.readBudget? ps (fun _ hw => hw) s u

/-- The tag is computed from the proof used, not the presence of promises
on the command line. A conditional row restricts the whole prefix. -/
abbrev Domain (ps : List HostPromise) (used : Bool) (w : World) :=
  used = true → HostPromise.Worlds ps w

def step? (nativeSpread : Bool) (ps : List HostPromise) (s : State World.probe) (u : LinkedUnit) :
    Option ((used : Bool) × MachineDeclaration.BudgetFor (Domain ps used) s u) := do
  if let some b := row? nativeSpread s u then
    return ⟨false,b.threshold,b.next,fun fuel w _ => b.run fuel w trivial⟩
  if let some b := additional? [] s u then
    return ⟨false,b.threshold,b.next,fun fuel w _ => b.run fuel w (noPromises w trivial)⟩
  guard (!ps.isEmpty)
  let b ← additional? ps s u
  return ⟨true,b.threshold,b.next,fun fuel w hw => b.run fuel w (hw rfl)⟩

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
cursor and a proof transformer, or leave the remaining word untouched. -/
structure Driver (cursor : Type) (evidence : cursor → List LinkedUnit → Type) where
  stop : ∀ c us, evidence c us
  step : ∀ c u, Option ((next : cursor) × (∀ tail, evidence next tail → evidence c (u :: tail)))

def Driver.scan {cursor evidence} (driver : Driver cursor evidence) (c : cursor) :
    (us : List LinkedUnit) → evidence c us
  | [] => driver.stop c []
  | u :: us =>
    match driver.step c u with
    | none => driver.stop c (u :: us)
    | some ⟨next,extend⟩ => extend us (driver.scan next us)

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
      return ⟨laws.next head,fun xs more =>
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

def prefix? (ps : List HostPromise) (s : State World.probe) (us : List LinkedUnit) (nativeSpread := false) :
    Option ((used : Bool) × MachinePrefix.PrefixBudgetFor (Domain ps used) s us) := do
  let front := (exactLaws ps nativeSpread).scan s us
  if h : front.rest = [] then
    have same : front.done = us := by simpa only [h,List.append_nil] using front.split.symm
    return ⟨front.budget.1, cast (congrArg (MachinePrefix.PrefixBudgetFor (Domain ps front.budget.1) s) same) front.budget.2⟩
  else none

/-- Only reuse a prefix after checking linked scopes and the first tick.
Otherwise compare the complete orders from the original state. -/
private def sharedCut (us vs : List LinkedUnit) :
    {k : Nat // ∀ w n, (Machine.runUnits n (us.take k) : M w Unit) = Machine.runUnits n (vs.take k)} := Id.run do
  let k := MachineExchange.commonPrefixLength us vs
  let left := us.take k
  let right := vs.take k
  if let .ok ⟨ordered⟩ := MachineExchange.checkOrdered left right then
    if ok : left.isEmpty = right.isEmpty ∧ OrderedMachine.sameStart left right = true then
      return ⟨k, fun w n => funext fun t =>
        OrderedMachine.runUnits_from_two ok.1 (fun m => congrFun (ordered.runs w m) t) n (fun _ => ok.2)⟩
  return ⟨0, fun _ _ => rfl⟩

private def shared (ps : List HostPromise) (s : State World.probe) (us vs : List LinkedUnit) (native : Bool) :
    (k : Nat) × Budget ps s (us.take k) × PLift (∀ w n, (Machine.runUnits n (us.take k) : M w Unit) =
      Machine.runUnits n (vs.take k)) := Id.run do
  let ⟨k,same⟩ := sharedCut us vs
  if let some start := prefix? ps s (us.take k) native then return ⟨k,start,⟨same⟩⟩
  return ⟨0,⟨false,.empty s⟩,⟨fun _ _ => rfl⟩⟩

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

def scanPair (ps : List HostPromise) (s : State World.probe) (us vs : List LinkedUnit) (native : Bool)
    (inventory : Option Schedule.Inventory := Schedule.inventory? us vs) :
    Option (Cuts ps s us vs) := do
  let some index := inventory | none
  let ⟨k,base,⟨same⟩⟩ := shared ps s us vs native
  let laws := exactLaws ps native
  let left := laws.history base.2.next (us.drop k)
  let right := laws.history base.2.next (vs.drop k)
  let stop := lastClosed index k (min left.count right.count)
  let l := left.take stop
  let r := right.take stop
  let other : Budget ps s (vs.take k) := ⟨base.1,base.2.threshold,base.2.next,by
    intro n w hw d
    rw [← same w n]
    exact base.2.run n w hw d⟩
  return ⟨(List.take_append_drop k us) ▸ extend base l,
          (List.take_append_drop k vs) ▸ extend other r⟩

/-- Both budgets must give the same result at every fuel. Retain the
prefix in the obligation; it can exclude low fuel at a later crossing. -/
def compareAt {ps : List HostPromise} {s : State World.probe} {us vs : List LinkedUnit}
    (cuts : Cuts ps s us vs) (offset : Nat)
    (frame : ∀ pre xs ys, Except ExactProjectedSwap.ExchangeRefusal (PLift (∀ w d n,
      Machine.runUnits (n+offset) (pre ++ xs) (linkState w d s) =
        Machine.runUnits (n+offset) (pre ++ ys) (linkState w d s)))) :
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
      if let some index := (Schedule.inventory? l.done r.done).bind Schedule.Inventory.single? then
        if let some ⟨_, a, b, _, _⟩ := ExchangeScript.position? l.done index then
          throw { reason := s!"cannot exchange units {a.id} and {b.id}: {why}", units := [a.id,b.id],
                  exchange := some ⟨(a.id,b.id), Thunk.mk fun _ => do
                    let steps ← Schedule.plan? l.rest r.rest
                    ExchangeScript.requestedPairs (l.rest.map (·.id)) steps.toList⟩ }
      throw (why : ExactProjectedSwap.ExchangeRefusal)
  let ⟨rest⟩ ← frame l.done l.rest r.rest
  return ⟨used, ⟨by
    intro w hw d n
    rw [l.split, r.split, MachineExchange.append _ l.done, MachineExchange.append _ r.done,
      M.bind_apply, M.bind_apply, ← runs w hw d (n+offset)]
    have close := rest w d n
    rw [MachineExchange.append _ l.done, MachineExchange.append _ l.done, M.bind_apply, M.bind_apply] at close
    exact close⟩⟩

def compareOrders? (ps : List HostPromise) (s : State World.probe) (us vs : List LinkedUnit)
    (nativeSpread := false) :
    Option ((used : Bool) × PLift (∀ w, Domain ps used w → ∀ d fuel,
      Machine.runUnits fuel us (linkState w d s) = Machine.runUnits fuel vs (linkState w d s))) :=
  (scanPair ps s us vs nativeSpread).bind fun cuts => (compareAt cuts 0 fun
    | _, [], [] => .ok ⟨fun _ _ _ => rfl⟩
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

end EsmSplit.Approaches.Operations.Compose

end
