module

public import Operations.GraphTrace
public import Operations.MachineBeforeJobs

@[expose] public section

namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.LinkedBehavior OrderedMachine

variable {w : World} {p q : Program} {d : Display} {ps : List HostPromise}

/-- Keep the behavioral proof at publication. Only the saved machine route
is consumed when checking equality before the job drain. -/
def CheckedSchedule.machineRoute (layout : CheckedSchedule ps p q) : MachineRoute p q :=
  match layout.proof with
  | .ordered saved => .ordered layout.pair saved
  | .behavioral _ _ (.machine checked) => .certified checked
  | .behavioral _ _ (.conditional _ work plan) => .script work plan
  | .behavioral _ _ (.script work plan) => .script work plan
  | .behavioral _ _ (.initial same) => .initial same

/-- Reuse a saved schedule at every fuel in admitted worlds. A script
only checks a particular bound and cannot supply this certificate. -/
def CheckedSchedule.checkedFor? (layout : CheckedSchedule ps p q) :
    Option (PLift (MachineFamily.CheckedFor (HostPromise.Worlds ps) p q)) :=
  match layout.proof with
  | .ordered saved => MachineFamily.orderedFor? ps layout.pair saved
  | .behavioral _ _ (.machine checked) =>
    some ⟨checked.sameExports, fun w _ => checked.before w⟩
  | .behavioral _ _ (.conditional proof _ _) => some ⟨proof⟩
  | .behavioral _ _ (.initial same) => MachineFamily.initialFor? ps layout.pair same
  | .behavioral _ _ (.script ..) => none

def scheduleBefore? (ps : List HostPromise) (l : CheckedLink p w d)
    (r : CheckedLink q w d) (n : Nat) (layout : Option (CheckedSchedule ps p q) := none)
    (contract : MachineProjection.Contract w := .empty) :
    Option (PLift (beforeJobs w d (n+8) p = beforeJobs w d (n+8) q)) :=
  MachineRoute.before? ps l r n (layout.map CheckedSchedule.machineRoute) contract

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
  if let some ⟨_, .behavioral _ _ (.conditional proof _ _)⟩ := layout then
    return ⟨proof.before w hw d (n+8)⟩
  let some same := scheduleBefore? ps l r n layout (.admitted hw)
    | throw "unsupported machine schedule"
  return same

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
  if let some ⟨checked⟩ := layout.checkedFor? then
    return ⟨completed.transfer (checked.before w completed.1 d referenceFuel)⟩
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

/-- Use the accepted links and placement at the graph's final display.
Return the same links for observations on the retained callbacks. -/
def GraphState.checkSavedStartup (state : GraphState)
    (hw : HostPromise.Worlds state.promises w) (strength : state.layout.strength = .allOutcomes) :
    Except String (CheckedProbePair state.installed state.layout.installed ×
      PLift (MatchedStartup state.promises state.installed state.layout.installed state.startupDisplay)) := do
  let original ← state.originalLink
  let pair : CheckedProbePair state.installed state.layout.installed := ⟨original.link, ← state.layout.link⟩
  match run : Machine.runProgram w state.startupDisplay referenceFuel state.installed with
  | .ok () final =>
    have completed : StartupCompletes state.promises state.installed state.startupDisplay w referenceFuel :=
      ⟨hw, final, run⟩
    return (pair, ← checkStartup completed ⟨pair, state.layout.proof⟩ strength)
  | _ => throw "machine startup did not complete normally"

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
