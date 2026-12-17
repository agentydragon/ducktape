module

public import Operations.MachineDenseSpread
public import Operations.MachineFamily
public import Operations.MachinePrefix
public import Operations.OrderedPlacement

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
def MachineFamily.orderedFor? (ps : List HostPromise) (pair : CheckedProbePair p q)
    (saved : OrderedPlacement p q) :
    Option (PLift (MachineFamily.CheckedFor (HostPromise.Worlds ps) p q)) := do
  let some ⟨ev⟩ := saved.machine | none
  if start : sameStart (unitsOf pair.before.linked) (unitsOf pair.after.linked) = true then
    return ⟨saved.links.sameExports, fun w _ d fuel =>
      (ev.schedule pair 0 (.inr start)).before w d (Nat.zero_le fuel)⟩
  else none

/-- A reached-state script can mix literal, alias and constant-call exchanges.
Check the links in the probe world, then establish each conditional pair at
the end of its current prefix in the selected world and display. -/
def reachedFrom (pair : CheckedProbePair p q) (rows : ScheduleRows pair)
    (readySame : pair.before.ready = pair.after.ready)
    (l : CheckedLink p w d) (r : CheckedLink q w d)
    (n : Nat) (plan : Option (List Nat)) (contract : MachineProjection.Contract w) :
    Option (PLift (Machine.runUnits (n+8) (unitsOf l.linked) l.ready =
      Machine.runUnits (n+8) (unitsOf r.linked) r.ready)) := do
  let .isTrue root := (inferInstance : Decidable (pair.before.ready.region = 0)) | none
  let initial := linkState w d pair.before.ready
  let ⟨runs⟩ ← MachineExchange.checkSchedule? rows.before.units rows.after.units n initial plan contract
  have rootBefore : initial.region = 0 := root
  return ⟨by
    rw [unique l (pair.before.forWorld w d), unique r (pair.after.forWorld w d)]
    simp only [CheckedLink.forWorld, ← readySame]
    rw [filter_inert (n+6) (unitsOf pair.before.linked) initial rootBefore,
      filter_inert (n+6) (unitsOf pair.after.linked) initial rootBefore]
    rw [← rows.before.active_eq, ← rows.after.active_eq] at runs
    exact runs⟩

/-- Only the machine evidence from a checked layout is needed before the
job drain. An unchanged layout carries program equality directly. A caller
without a layout must still check the given links and schedule. -/
inductive MachineRoute (p q : Program) where
  | linked (pair : CheckedProbePair p q)
  | ordered (pair : CheckedProbePair p q) (saved : OrderedPlacement p q)
  | certified (proof : MachineFamily.Checked p q)
  | script (work : MachineFamily.Prepared p q) (steps : Option (List Nat))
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
  let ⟨pair, rows, count, startProof, suffix, _⟩ := work
  let ⟨ready⟩ ← startProof
  if count == 0 then
    -- A bare pair has no saved ordered witness.
    let placement ← (checkOrderedPlacement pair rows ready false).toOption
    return ← ordered pair placement
  else
    -- A dense comparison needs no adjacent exchanges. On a bare pair
    -- defer planning until a script rule needs it, and share its result.
    let plan := Thunk.mk fun _ => match route with
      | some (.script _ plan) => plan
      | _ => ExchangeScript.scriptFor rows.before.units rows.after.units
    if let .ok ⟨checked⟩ := suffix.get then
      let us := rows.before.units.take count
      let vs := rows.after.units.take count
      if ps.contains .nativeArrayIteration && MachineDenseSpread.closedSpread rows.before.units &&
          MachineDenseSpread.closedSpread rows.after.units then
        if let some ⟨same⟩ := MachinePrefix.compare? pair.before.ready us vs then
          return ⟨by
            unfold us vs at same
            rw [← rows.before.active_eq, ← rows.after.active_eq] at same
            exact checked.before (fun w d => same w d (n+8)) w d⟩
      if let .ok ⟨prefixRuns⟩ := SuspendExchange.checkPrefix pair.before.ready n us vs plan.get then
        return ⟨by
          unfold us vs at prefixRuns
          rw [← rows.before.active_eq, ← rows.after.active_eq] at prefixRuns
          exact checked.before prefixRuns w d⟩
    let ⟨same⟩ ← reachedFrom pair rows ready l r n plan.get contract
    return ⟨by simp only [beforeJobs, M.bind_apply, l.equation, r.equation, same]⟩

def transferSchedule (ps : List HostPromise) (l : CheckedLink p w d)
    (r : CheckedLink q w d) (n : Nat) :
    Option (PLift (Machine.runProgram w d (n+8) p = Machine.runProgram w d (n+8) q)) := do
  let ⟨same⟩ ← MachineRoute.before? ps l r n none .empty
  return ⟨MachineCheckpoint.transfer same⟩

end EsmSplit.Approaches.Operations

end
