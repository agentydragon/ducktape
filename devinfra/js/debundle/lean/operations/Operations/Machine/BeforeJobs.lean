module

public import Operations.Machine.Compose
public import Operations.Machine.DenseSpread
public import Operations.Machine.Family
public import Operations.SuspendedPrefix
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

/-- The full schedule can already settle the comparison, e.g. when
the common prefix throws. Only the active-row fallback needs its plan. -/
def reachedFrom (pair : CheckedProbePair p q) (rows : ScheduleRows pair)
    (readySame : pair.before.ready = pair.after.ready)
    (l : CheckedLink p w d) (r : CheckedLink q w d)
    (n : Nat) (plan : Thunk (Option (List Nat))) (contract : MachineProjection.Contract w) :
    Option (PLift (Machine.runUnits (n+8) (unitsOf l.linked) l.ready =
      Machine.runUnits (n+8) (unitsOf r.linked) r.ready)) := by
  let initial := linkState w d pair.before.ready
  let runs? : Option (PLift (Machine.runUnits (n+8) rows.before.full initial =
      Machine.runUnits (n+8) rows.after.full initial)) :=
    MachineExchange.checkAfterCommonPrefix? rows.before.full rows.after.full n initial contract <|>
      (MachineExchange.checkSchedule? rows.before.units rows.after.units n initial plan.get contract).map
        fun ⟨activeRuns⟩ => ⟨by
          have root : initial.region = 0 := pair.before.ready_root
          rw [← rows.before.all_eq, ← rows.after.all_eq,
            filter_inert (n+6) (unitsOf pair.before.linked) initial root,
            filter_inert (n+6) (unitsOf pair.after.linked) initial root]
          rw [← rows.before.active_eq, ← rows.after.active_eq] at activeRuns
          exact activeRuns⟩
  exact runs?.map fun ⟨runs⟩ => ⟨by
    rw [unique l (pair.before.forWorld w d), unique r (pair.after.forWorld w d)]
    simp only [CheckedLink.forWorld, ← readySame]
    rw [rows.before.all_eq, rows.after.all_eq]
    exact runs⟩

/-- Deferring the active script preserves both success and refusal for
every supplied or generated plan, including a missing script. -/
theorem reachedFrom_isSome_iff (pair : CheckedProbePair p q) (rows : ScheduleRows pair)
    (readySame : pair.before.ready = pair.after.ready)
    (l : CheckedLink p w d) (r : CheckedLink q w d)
    (n : Nat) (plan : Thunk (Option (List Nat))) (contract : MachineProjection.Contract w) :
    (reachedFrom pair rows readySame l r n plan contract).isSome = true ↔
      (MachineExchange.checkAfterCommonPrefix? rows.before.full rows.after.full n
        (linkState w d pair.before.ready) contract).isSome = true ∨
      (MachineExchange.checkSchedule? rows.before.units rows.after.units n
        (linkState w d pair.before.ready) plan.get contract).isSome = true := by
  simp [reachedFrom]

/-- Only the machine evidence from a checked layout is needed before the
job drain. An unchanged layout carries program equality directly. A caller
without a layout must still check the given links and schedule. -/
inductive MachineRoute (p q : Program) where
  | linked (pair : CheckedProbePair p q)
  | ordered (pair : CheckedProbePair p q) (saved : OrderedPlacement p q)
  | certified (proof : MachineFamily.Checked p q)
  | script (work : MachineFamily.Prepared p q) (steps : SuspendExchange.PrefixPlan)
  | initial (same : p = q)

/-- Try a world-independent rule through the last reordered unit first.
Conditional reads and calls instead need the state reached in this world. -/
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
  if let some (.script _ (.supplied positions)) := route then
    let actual ← positions
    guard (ExchangeScript.scriptFor rows.before.units rows.after.units == some actual)
  if work.count == 0 then
    -- A bare pair has no saved ordered witness.
    let placement ← (checkOrderedPlacement pair rows ready false).toOption
    return ← ordered pair placement
  else
    -- A dense comparison needs no adjacent exchanges. On a bare pair
    -- defer planning until a script rule needs it, and share its result.
    let plan := match route with
      | some (.script _ saved) => saved
      | _ => SuspendExchange.PrefixPlan.generated (Thunk.mk fun _ =>
          ExchangeScript.scriptFor rows.before.units rows.after.units)
    if let .ok ⟨checked⟩ := work.suffix.get then
      have finish (runs : MachineFamily.EqualPrefix pair.before.ready n work.left work.right) :=
        checked.before (n := n) (by rw [← work.left_active, ← work.right_active]; exact runs) w d
      if ps.contains .nativeArrayIteration && MachineDenseSpread.closedSpread rows.before.units &&
          MachineDenseSpread.closedSpread rows.after.units then
        if let some ⟨_,⟨same⟩⟩ := Compose.compareOrders? [] pair.before.ready work.left work.right true then
          return ⟨finish (fun w d => same w (fun _ => Compose.noPromises w trivial) d (n+8))⟩
      if let .ok ⟨runs⟩ := SuspendExchange.checkPrefix pair.before.ready n work.left work.right plan then
        return ⟨finish runs⟩
    if let some ⟨same⟩ := reachedFrom pair rows ready l r n (Thunk.mk fun _ => plan.materialize) contract then
      return ⟨by simp only [beforeJobs, M.bind_apply, l.equation, r.equation, same]⟩
    -- A supplied plan must describe both actual orders. Even then a script
    -- cannot justify the transfer: require the same all-budget composition.
    let some (.script _ steps) := route | none
    guard (exportsMatchFrom l r)
    let ⟨checked⟩ ← work.suffix.get.toOption
    let ⟨runs⟩ ← Compose.compareScript? pair.before.ready work.left work.right steps.materialize
    return ⟨checked.before (n := n) (by
      rw [← work.left_active, ← work.right_active]
      exact fun w d => runs w d (n+8)) w d⟩

def transferSchedule (ps : List HostPromise) (l : CheckedLink p w d)
    (r : CheckedLink q w d) (n : Nat) :
    Option (PLift (Machine.runProgram w d (n+8) p = Machine.runProgram w d (n+8) q)) := do
  let ⟨same⟩ ← MachineRoute.before? ps l r n none .empty
  return ⟨MachineCheckpoint.transfer same⟩

end EsmSplit.Approaches.Operations

end
