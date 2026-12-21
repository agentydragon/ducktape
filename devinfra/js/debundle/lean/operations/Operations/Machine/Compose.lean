module

public import Operations.Arithmetic.Placement
public import Operations.Machine.CallRow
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

def Laws.scan {row proof} (laws : Laws row proof) (s : State World.probe) :
    (us : List LinkedUnit) → Front proof s us
  | [] => ⟨[], [], rfl, laws.empty s⟩
  | u :: us =>
    match laws.check s u with
    | none => ⟨[], u :: us, rfl, laws.empty s⟩
    | some head =>
      let tail := laws.scan (laws.next head) us
      ⟨u :: tail.done, tail.rest, congrArg (u :: ·) tail.split, laws.prepend head tail.budget⟩

private abbrev Budget (ps : List HostPromise) (s : State World.probe) (us : List LinkedUnit) :=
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

/-- Discharge a residual without needing to know the result of any
opaque statement. The continuation must be valid from *every* state.
The two computed prefixes share an exhaustion threshold and a whole
post-state before the residual relation can be used. -/
def compareAt? (ps : List HostPromise) (s : State World.probe) (us vs : List LinkedUnit)
    (native : Bool) (offset : Nat)
    (frame : ∀ xs ys, Option (PLift (∀ w n, (Machine.runUnits (n+offset) xs : M w Unit) =
      Machine.runUnits (n+offset) ys))) :
    Option ((used : Bool) × PLift (∀ w, Domain ps used w → ∀ d n,
      Machine.runUnits (n+offset) us (linkState w d s) = Machine.runUnits (n+offset) vs (linkState w d s))) := do
  let ⟨k, same⟩ := sharedCut us vs
  let some ⟨base, start⟩ := prefix? ps s (us.take k) native | do
    -- A shared opaque action has no concrete successor. The frame must
    -- cover the entire obligation, including that action.
    let ⟨rest⟩ ← frame us vs
    return ⟨false, ⟨fun w _ d n => congrFun (rest w n) (linkState w d s)⟩⟩
  let l := (exactLaws ps native).scan start.next (us.drop k)
  let r := (exactLaws ps native).scan start.next (vs.drop k)
  let ⟨rest⟩ ← frame l.rest r.rest
  let used := base || l.budget.1 || r.budget.1
  let pre := restrictPrefix (b := used) start (fun h => by simp [used, h])
  let left := pre.extend (restrictPrefix (b := used) l.budget.2 (fun h => by simp [used, h]))
  let right := pre.extend (restrictPrefix (b := used) r.budget.2 (fun h => by simp [used, h]))
  let ⟨_, runs⟩ ← MachinePrefix.compareBudgets? left right
  return ⟨used, ⟨by
    intro w hw d n
    rw [← List.take_append_drop k us, ← List.take_append_drop k vs]
    conv => rhs; rw [MachineExchange.append, ← same w _, ← MachineExchange.append]
    rw [l.split, r.split,
      ← List.append_assoc, ← List.append_assoc, MachineExchange.append _ (_ ++ l.done),
      MachineExchange.append _ (_ ++ r.done), M.bind_apply, M.bind_apply,
      runs w hw d (n+offset), rest w n]⟩⟩

def compareOrders? (ps : List HostPromise) (s : State World.probe) (us vs : List LinkedUnit)
    (nativeSpread := false) :
    Option ((used : Bool) × PLift (∀ w, Domain ps used w → ∀ d fuel,
      Machine.runUnits fuel us (linkState w d s) = Machine.runUnits fuel vs (linkState w d s))) :=
  compareAt? ps s us vs nativeSpread 0 fun
    | [], [] => some ⟨fun _ _ => rfl⟩
    | _, _ => none

/-- Standalone callers supply raw rows, so check captures and multiplicities
here. The layout checker has already prepared both checks. -/
def inferRuns? (ps : List HostPromise) (s : State World.probe) (us vs : List LinkedUnit) :
    Option ((used : Bool) × PLift (∀ w, Domain ps used w → ∀ d fuel,
      Machine.runUnits fuel us (linkState w d s) = Machine.runUnits fuel vs (linkState w d s))) := do
  guard (unmatchedUnitIds us vs).isEmpty
  let _ ← ExchangeScript.planFor us vs
  compareOrders? ps s us vs

def compareFor? {worlds : World → Prop} (ps : List HostPromise)
    (admit : ∀ w, worlds w → HostPromise.Worlds ps w)
    (s : State World.probe) (us vs : List LinkedUnit) :
    Option (PLift (∀ w, worlds w → ∀ d fuel, Machine.runUnits fuel us (linkState w d s) =
      Machine.runUnits fuel vs (linkState w d s))) := do
  let ⟨_, ⟨runs⟩⟩ ← inferRuns? ps s us vs
  return ⟨fun w hw => runs w (fun _ => admit w hw)⟩

def compare? := compareFor? [] noPromises

/-- When a client supplies positions, validate those positions against
the submitted orders before using the ordinary machine derivation. -/
def compareScript? (s : State World.probe) (us vs : List LinkedUnit) (steps : Option (List Nat)) :
    Option (PLift (∀ w d fuel, Machine.runUnits fuel us (linkState w d s) =
      Machine.runUnits fuel vs (linkState w d s))) := do
  let actual ← steps
  guard (ExchangeScript.scriptFor us vs == some actual)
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
