module

public import Operations.Machine.Compose
public import Operations.JointDecision
public import Operations.Machine.DenseSpread
public import Operations.Machine.Family
public import Operations.Machine.Prefix
public import Operations.Ordered.Placement

@[expose] public section

namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.LinkedBehavior OrderedMachine

variable {w : World} {p q : Program} {d : Display} {ps : List HostPromise}

/-- Identity gives every machine bound, but the entry's exports must
still resolve before the layout can supply a family certificate. -/
def MachineFamily.initialFor? (ps : List HostPromise) (pair : CheckedProbePair p q) (same : p = q) :
    Option (PLift (MachineFamily.CheckedFor (HostPromise.Worlds ps) p q)) :=
  if h : exportsMatchFrom pair.before pair.after = true then
    some ⟨pair.sameExports h, fun w _ d fuel => congrArg (beforeJobs w d fuel) same⟩
  else none

/-- The saved machine evidence covers emptiness at zero. At one tick
compare the full schedules before dropping any inert declaration. -/
def MachineFamily.orderedFromWitness? (ps : List HostPromise) (pair : CheckedProbePair p q)
    (saved : OrderedPlacement p q) (present : saved.machine.isSome = true) :
    Option (PLift (MachineFamily.CheckedFor (HostPromise.Worlds ps) p q)) :=
  if start : linkedStart pair = true then
    some ⟨saved.links.sameExports, fun w _ d fuel =>
      (saved.machine.get present).down.beforeLinked pair fuel (fun _ => start) w d⟩
  else none

theorem MachineFamily.orderedFromWitness?_iff (ps : List HostPromise) (pair : CheckedProbePair p q)
    (saved : OrderedPlacement p q) (present : saved.machine.isSome = true) :
    (orderedFromWitness? ps pair saved present).isSome = true ↔ linkedStart pair = true := by
  cases h : linkedStart pair <;> simp [orderedFromWitness?, h]

def MachineFamily.orderedFor? (ps : List HostPromise) (pair : CheckedProbePair p q)
    (saved : OrderedPlacement p q) :
    Option (PLift (MachineFamily.CheckedFor (HostPromise.Worlds ps) p q)) :=
  if present : saved.machine.isSome = true then orderedFromWitness? ps pair saved present
  else none

theorem MachineFamily.orderedFor?_iff (ps : List HostPromise) (pair : CheckedProbePair p q)
    (saved : OrderedPlacement p q) :
    (orderedFor? ps pair saved).isSome = true ↔
      saved.machine.isSome = true ∧ linkedStart pair = true := by
  by_cases present : saved.machine.isSome = true <;>
    simp [orderedFor?, present, orderedFromWitness?_iff]

def atBound (s : State World.probe) (d : Display) (n : Nat)
    (contract : MachineProjection.Contract w) :
    JointDecision.Laws s (fun a b => PLift (Machine.runUnits (n+8) a (linkState w d s) =
      Machine.runUnits (n+8) b (linkState w d s))) where
  lift h := ⟨h w d (n+6)⟩
  trans a b := ⟨a.down.trans b.down⟩
  append a tail := ⟨by
    rw [MachineExchange.append, MachineExchange.append, M.bind_apply, M.bind_apply, a.down]⟩
  pair pre a b tail _ := MachineExchange.reachedStep? contract none n (linkState w d s) pre a b tail

/-- A shared prefix can stop before a crossing. Its scopes must match
before this stop is evidence about both schedules. -/
def residualAt? (s : State World.probe) (d : Display) (n : Nat) (contract : MachineProjection.Contract w)
    (us vs : List LinkedUnit) (positions : Option ExchangeScript.Plan) (completed : Nat) (sharePrefix : Bool) :
    Option (PLift (Machine.runUnits (n+8) us (linkState w d s) =
      Machine.runUnits (n+8) vs (linkState w d s))) := do
  let k := MachineExchange.commonPrefixLength us vs
  let before := us.take k
  let other := vs.take k
  let initial := linkState w d s
  let stopped : Res w Unit → Bool := fun r => match r with
    | .ok .. => false
    | _ => true
  if h : stopped (Machine.runUnits (n+8) before initial) then
    guard sharePrefix
    let ⟨ordered⟩ ← (MachineExchange.checkOrdered before other).toOption
    return ⟨by
      have cut : before ++ us.drop k = us := List.take_append_drop _ _
      have cut' : other ++ vs.drop k = vs := List.take_append_drop _ _
      rw [← cut, ← cut', MachineExchange.afterPrefix (n+8) initial before (us.drop k) (vs.drop k)
        (by intro t ran; rw [ran] at h; contradiction),
        MachineExchange.append, MachineExchange.append, ordered.runs w (n+6)]⟩
  let laws := atBound s d n contract
  if let some supplied := positions then
    return ← (JointDecision.replay laws us vs (SuspendExchange.outstanding completed supplied)).toOption
  let slots ← Schedule.inventory? us vs
  (JointDecision.close laws [] us vs slots).toOption

/-- Specialize the two cuts to a single fuel. A completed prefix
hands its actual state to the outstanding crossings. An exhausted
prefix yields equality directly. -/
def Compose.Cuts.atFuel? {s us vs} (cuts : Compose.Cuts [] s us vs)
    (w : World) (d : Display) (n : Nat) (contract : MachineProjection.Contract w)
    (positions : Option ExchangeScript.Plan) (sharePrefix : Bool) :
    Option (PLift (Machine.runUnits (n+8) us (linkState w d s) =
      Machine.runUnits (n+8) vs (linkState w d s))) := do
  let left := cuts.left.budget.2
  let right := cuts.right.budget.2
  let ⟨same⟩ ← StateMatch.probe left.next right.next
  let .isTrue costs := (inferInstance : Decidable (left.threshold = right.threshold)) | none
  if short : n+8 < left.threshold then
    guard sharePrefix
    return ⟨by
      conv => lhs; rw [cuts.left.split, MachineExchange.append]
      conv => rhs; rw [cuts.right.split, MachineExchange.append]
      rw [M.bind_apply, M.bind_apply, left.run (n+8) w (fun _ => Statement.noPromises w trivial) d,
        right.run (n+8) w (fun _ => Statement.noPromises w trivial) d, ← costs, ← same, ite_eq_left short]⟩
  let ⟨rest⟩ ← residualAt? left.next d n contract cuts.left.rest cuts.right.rest positions cuts.left.done.length sharePrefix
  return ⟨by
    conv => lhs; rw [cuts.left.split, MachineExchange.append]
    conv => rhs; rw [cuts.right.split, MachineExchange.append]
    rw [M.bind_apply, M.bind_apply, left.run (n+8) w (fun _ => Statement.noPromises w trivial) d,
      right.run (n+8) w (fun _ => Statement.noPromises w trivial) d, ← costs, ← same]
    by_cases short : n+8 < left.threshold
    · rw [ite_eq_left short]
    · rw [ite_eq_right short]; exact rest⟩

/-- Only the machine evidence from a checked layout is needed before the
job drain. An unchanged layout carries program equality directly. A caller
without a layout must still check the given links and schedule. -/
inductive MachineRoute (p q : Program) where
  | linked (pair : CheckedProbePair p q)
  | ordered (pair : CheckedProbePair p q) (saved : OrderedPlacement p q)
  | certified (proof : MachineFamily.Checked p q)
  | script (work : MachineFamily.Prepared p q) (steps : SuspendExchange.PrefixPlan)
  | initial (same : p = q)

/-- Consume saved evidence, or request the same comparison at one fuel. -/
def MachineRoute.before? (ps : List HostPromise) (l : CheckedLink p w d)
    (r : CheckedLink q w d) (n : Nat) (route : Option (MachineRoute p q) := none)
    (contract : MachineProjection.Contract w := .empty) :
    Option (PLift (beforeJobs w d (n+8) p = beforeJobs w d (n+8) q)) := do
  if let some (.initial same) := route then
    -- Equal programs can still have an unresolved entry export.
    guard (exportsMatchFrom l r)
    return ⟨congrArg (beforeJobs w d (n+8)) same⟩
  let ordered (pair : CheckedProbePair p q) (saved : OrderedPlacement p q) :=
    (saved.before? pair (n+8)).map fun same => PLift.up (same.down w d)
  if let some (.ordered pair saved) := route then
    return ← ordered pair saved
  if let some (.certified checked) := route then
    return ⟨checked.before w d (n+8)⟩
  let work ← match route with
    | some (.script work _) => some work
    | some (.linked pair) => some (MachineFamily.prepare pair (scheduleRows pair))
    | some _ => none
    | none => do
      let pair ← (checkProbePair p q).toOption
      pure (MachineFamily.prepare pair (scheduleRows pair))
  let pair := work.pair
  let rows := work.rows
  let ⟨ready⟩ ← work.initial
  -- Check explicit positions before any comparison, including when
  -- the entire machine result can be derived without swaps.
  let positions ← match route with
    | some (.script _ plan) => do
      let steps ← plan.positions.get
      Compose.validatePositions rows.before.units rows.after.units steps
      pure (some steps)
    | _ => pure none
  if work.count == 0 then
    -- A bare pair has no saved ordered witness.
    let placement ← (checkOrderedPlacement pair rows ready false).toOption
    return ← ordered pair placement
  let cuts ← Compose.scanPair [] pair.before.ready rows.before.units rows.after.units
    (ps.contains .nativeArrayIteration)
  -- Filtering inert rows must not turn equal exhaustion at an
  -- incompatible shared prefix into evidence for the rest.
  let k := MachineExchange.commonPrefixLength rows.before.full rows.after.full
  let share := (MachineExchange.checkOrdered (rows.before.full.take k) (rows.after.full.take k)).isOk
  let ⟨runs⟩ ← cuts.atFuel? w d n contract positions share
  return ⟨by
    rw [beforeJobs,beforeJobs,M.bind_apply,M.bind_apply, l.equation,r.equation]
    have root : (linkState w d pair.before.ready).region = 0 := pair.before.ready_root
    rw [unique l (pair.before.forWorld w d), unique r (pair.after.forWorld w d)]
    have eq : pair.before.ready = pair.after.ready := ready
    simp only [CheckedLink.forWorld, ← eq]
    rw [filter_inert (n+6) (unitsOf pair.before.linked) _ root,
      filter_inert (n+6) (unitsOf pair.after.linked) _ root]
    rw [← rows.before.active_eq, ← rows.after.active_eq] at runs
    exact runs⟩

def transferSchedule (ps : List HostPromise) (l : CheckedLink p w d)
    (r : CheckedLink q w d) (n : Nat) :
    Option (PLift (Machine.runProgram w d (n+8) p = Machine.runProgram w d (n+8) q)) := do
  let ⟨same⟩ ← MachineRoute.before? ps l r n none .empty
  return ⟨MachineCheckpoint.transfer same⟩

end EsmSplit.Approaches.Operations

end
