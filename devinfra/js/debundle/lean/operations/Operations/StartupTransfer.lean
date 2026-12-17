module

public import Operations.GraphTrace
public import Operations.MachineFamily
public import Operations.MachinePrefix
public import Operations.OrderedPlacement

@[expose] public section

namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.LinkedBehavior OrderedMachine

variable {w : World} {p q : Program} {d : Display} {ps : List HostPromise}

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

/-- Try a world-independent rule through the last reordered unit first.
Conditional reads and calls instead need the state reached in this world. -/
def scheduleBefore? (ps : List HostPromise) (l : CheckedLink p w d)
    (r : CheckedLink q w d) (n : Nat) (layout : Option (CheckedSchedule ps p q) := none)
    (contract : MachineProjection.Contract w := .empty) :
    Option (PLift (beforeJobs w d (n+8) p = beforeJobs w d (n+8) q)) := do
  let ordered (pair : CheckedProbePair p q) (ev : OrderedMachine.Evidence p q) :=
    PLift.up ((ev.schedule pair 2 (.inl (by decide))).before w d (fuel := n+8) (by omega))
  if let some ⟨pair, .ordered saved⟩ := layout then
    let ⟨ev⟩ ← saved.machine
    return ordered pair ev
  if let some ⟨_, .behavioral _ _ (.machine checked)⟩ := layout then
    return ⟨checked.before w d (n+8)⟩
  let work ← match layout with
    | some ⟨_, .behavioral _ _ (.script work _)⟩ => some work
    | some checked => some (MachineFamily.prepare checked.pair (scheduleRows checked.pair))
    | none => do
      let pair ← (checkProbePair p q).toOption
      pure (MachineFamily.prepare pair (scheduleRows pair))
  let ⟨pair, rows, count, initial, suffix⟩ := work
  let ⟨ready⟩ ← initial
  if count == 0 then
    -- A bare pair or the initial reflexive layout has no ordered witness.
    let placement ← (checkOrderedPlacement pair rows ready false).toOption
    let ⟨ev⟩ ← placement.machine
    return ordered pair ev
  else
    let plan := match layout with
      | some ⟨_, .behavioral _ _ (.script _ plan)⟩ => plan
      | _ => ExchangeScript.scriptFor rows.before.units rows.after.units
    if let .ok ⟨checked⟩ := suffix.get then
      if ps.contains .nativeArrayIteration && MachineDenseSpread.closedSpread rows.before.units &&
          MachineDenseSpread.closedSpread rows.after.units then
        if let some ⟨same⟩ := MachinePrefix.compare? pair.before.ready
            (rows.before.units.take count) (rows.after.units.take count) then
          return ⟨by
            rw [← rows.before.active_eq, ← rows.after.active_eq] at same
            exact checked.before (fun w d => same w d (n+8)) w d⟩
      if let .ok ⟨prefixRuns⟩ := SuspendExchange.checkPrefix pair.before.ready n
          (rows.before.units.take count) (rows.after.units.take count) plan then
        return ⟨by
          rw [← rows.before.active_eq, ← rows.after.active_eq] at prefixRuns
          exact checked.before prefixRuns w d⟩
    let ⟨same⟩ ← reachedFrom pair rows ready l r n plan contract
    return ⟨by simp only [beforeJobs, M.bind_apply, l.equation, r.equation, same]⟩

def transferUnits (ps : List HostPromise) (l : CheckedLink p w d)
    (r : CheckedLink q w d) (n : Nat) (layout : Option (CheckedSchedule ps p q) := none)
    (contract : MachineProjection.Contract w := .empty) :
    Option (PLift (Machine.runUnits (n+8) (unitsOf l.linked) l.ready =
      Machine.runUnits (n+8) (unitsOf r.linked) r.ready)) := do
  let ⟨same⟩ ← scheduleBefore? ps l r n layout contract
  return ⟨by simpa only [beforeJobs, M.bind_apply, l.equation, r.equation] using same⟩

/-- Check the schedule before draining jobs, including the reached
state of conditional reads. A missing rule refuses the transfer. -/
def checkBeforeJobs (hw : HostPromise.Worlds ps w) (l : CheckedLink p w d) (r : CheckedLink q w d)
    (n : Nat) (layout : Option (CheckedSchedule ps p q) := none) :
    Except String (PLift (beforeJobs w d (n+8) p = beforeJobs w d (n+8) q)) := do
  let some same := scheduleBefore? ps l r n layout (.admitted hw)
    | throw "unsupported machine schedule"
  return same

def transferSchedule (ps : List HostPromise) (l : CheckedLink p w d)
    (r : CheckedLink q w d) (n : Nat) :
    Option (PLift (Machine.runProgram w d (n+8) p = Machine.runProgram w d (n+8) q)) := do
  let ⟨same⟩ ← scheduleBefore? ps l r n none .empty
  return ⟨MachineCheckpoint.transfer same⟩

/-- The schedule establishes equality before the FIFO drain. Callers can
derive full run equality with `MachineCheckpoint.transfer`. -/
def checkMachineTransfer (hw : HostPromise.Worlds ps w)
    (l : CheckedLink p w d) (r : CheckedLink q w d) (n : Nat)
    (layout : Option (CheckedSchedule ps p q) := none) :
    Except String (PLift (beforeJobs w d (n+8) p = beforeJobs w d (n+8) q)) :=
  (checkBeforeJobs hw l r n layout).mapError ("cannot transfer startup: " ++ ·)

/-- Keep the reference world's identity while transferring the checked
schedule. The CLI packages this witness existentially for readback. -/
def checkStartupAt
    (completed : StartupCompletes ps p d w referenceFuel)
    (layout : CheckedSchedule ps p q)
    (_exactLevel : layout.proof.strength = .allOutcomes) :
    Except String (PLift (StartupAt ps p q d w referenceFuel)) := do
  let l := layout.pair.before.forWorld w d
  let r := layout.pair.after.forWorld w d
  let ⟨same⟩ ← checkMachineTransfer completed.1 l r (referenceFuel - 8) (some layout)
  return ⟨completed.transfer same⟩

/-- A strict publication also requires an exact placement and a
completed reference run in the admitted world. -/
def checkStartup
    (completed : StartupCompletes ps p d w referenceFuel)
    (layout : CheckedSchedule ps p q)
    (exactLevel : layout.proof.strength = .allOutcomes) :
    Except String (PLift (MatchedStartup ps p q d)) := do
  let ⟨startup⟩ ← checkStartupAt completed layout exactLevel
  return ⟨⟨w, referenceFuel, startup⟩⟩

/-- Check a supplied admitted world, including the jobs it schedules. -/
def checkWorldStartup (p q : Program) (d : Display)
    (hw : HostPromise.Worlds ps w) :
    Except String (PLift (MatchedStartup ps p q d)) := do
  let l := (← checkLink p).forWorld w d
  let r := (← checkLink q).forWorld w d
  let ⟨same⟩ ← checkMachineTransfer hw l r (referenceFuel - 8)
  match hit : Machine.runProgram w d referenceFuel p with
  | .ok () final =>
    have completed : StartupCompletes ps p d w referenceFuel := ⟨hw, final, hit⟩
    return ⟨⟨w, referenceFuel, completed.transfer same⟩⟩
  | _ => throw "machine startup did not complete normally"

end EsmSplit.Approaches.Operations

end
