module

public import Operations.Exchange.Transfer
public import Operations.Graph.Trace

@[expose] public section

namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.LinkedBehavior OrderedMachine

variable {w : World} {p q : Program} {d : Display} {ps : List HostPromise}

/-- Keep the behavioral proof at publication. Only the saved machine route
is consumed when checking equality before the job drain. -/
def CheckedSchedule.machineRoute (layout : CheckedSchedule ps p q) : MachineRoute p q :=
  match layout.proof with
  | .ordered saved => .ordered layout.pair saved
  | .certified family => .certified family
  | .behavioral _ _ plan => plan.machineRoute

/-- Reuse a saved schedule at every fuel in admitted worlds. A script
only checks a particular bound and cannot supply this certificate. -/
def CheckedSchedule.checkedFor? (layout : CheckedSchedule ps p q) :
    Option (PLift (MachineFamily.CheckedFor (HostPromise.Worlds ps) p q)) :=
  match layout.proof with
  | .ordered saved => MachineFamily.orderedFor? ps layout.pair saved
  | .certified family => some ⟨family.sameExports, fun w _ => family.before w⟩
  | .behavioral _ _ plan => plan.checkedFor? layout.pair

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
    (n : Nat) (layout : Option (CheckedSchedule ps p q) := none)
    (probe : Option (CheckedProbePair p q) := none) :
    Except String (PLift (beforeJobs w d (n+8) p = beforeJobs w d (n+8) q)) := do
  if let some ⟨_, .behavioral _ _ (.conditional proof _ _)⟩ := layout then
    return ⟨proof.before w hw d (n+8)⟩
  let result := match layout, probe with
    | none, some pair => MachineRoute.before? ps l r n (some (.linked pair)) (.admitted hw)
    | _, _ => scheduleBefore? ps l r n layout (.admitted hw)
  let some same := result
    | throw "unsupported machine schedule"
  return same

/-- The schedule establishes equality before the FIFO drain. Callers can
derive full run equality with `MachineCheckpoint.transfer`. -/
def checkMachineTransfer (hw : HostPromise.Worlds ps w)
    (l : CheckedLink p w d) (r : CheckedLink q w d) (n : Nat)
    (layout : Option (CheckedSchedule ps p q) := none)
    (probe : Option (CheckedProbePair p q) := none) :
    Except String (PLift (beforeJobs w d (n+8) p = beforeJobs w d (n+8) q)) :=
  (checkBeforeJobs hw l r n layout probe).mapError ("cannot transfer startup: " ++ ·)

/-- The strict CLI consumes admission and completion in this run's world
before examining the layout strength. Coverage is reported separately. -/
def ReferenceRun.strictSource (run : ReferenceRun ps p d w referenceFuel) (strength : Strength) :
    Except String (PLift (StartupCompletes ps p d w referenceFuel ∧ strength = .allOutcomes)) := do
  let ⟨completed⟩ ← run.certificate
  if exactLevel : strength = .allOutcomes then return ⟨completed, exactLevel⟩
  throw s!"startup requires all-outcomes equivalence; the final layout proves {strength.label}"

theorem ReferenceRun.strictSource_iff (run : ReferenceRun ps p d w referenceFuel) (strength : Strength) :
    (run.strictSource strength).isOk ↔ run.certificate.isOk ∧ strength = .allOutcomes := by
  cases cert : run.certificate <;> cases strength <;> simp [strictSource, cert, Except.isOk, Except.toBool, bind, Except.bind, pure, Except.pure, throw, MonadExceptOf.throw]

/-- One decision for the two consumers of the same installed schedule. The
bounded startup can succeed even when the saved family is absent. -/
structure StartupDecision (ps : List HostPromise) (p q : Program) (d : Display) (w : World) where
  atReference : Except String (PLift (StartupAt ps p q d w referenceFuel))
  publicationFamily : atReference.isOk = true →
    Except String (PLift (MachineFamily.CheckedFor (HostPromise.Worlds ps) p q))

def CheckedSchedule.prepareStartup (layout : CheckedSchedule ps p q)
    (completed : StartupCompletes ps p d w referenceFuel)
    (_level : layout.proof.strength = .allOutcomes) : StartupDecision ps p q d w :=
  match layout.proof with
  | .ordered saved =>
    ⟨completed.orderedAtReference layout.pair saved.machine, fun accepted => do
      have present : saved.machine.isSome = true := by
        cases h : saved.machine <;> simp_all [StartupCompletes.orderedAtReference, Except.isOk,
          Except.toBool, bind, pure, Except.pure, throw]
      let some ⟨family⟩ := MachineFamily.orderedFromWitness? ps layout.pair saved present
        | throw "cannot publish ordered layout: first machine tick not certified"
      return ⟨family⟩⟩
  | .certified family =>
    ⟨.ok ⟨completed.transfer (family.before w d referenceFuel)⟩,
      fun _ => .ok ⟨family.sameExports, fun w _ => family.before w⟩⟩
  | .behavioral _ _ plan =>
    match plan.checkedFor? layout.pair with
    | some ⟨family⟩ =>
      ⟨.ok ⟨completed.transfer (family.before w completed.1 d referenceFuel)⟩, fun _ => .ok ⟨family⟩⟩
    | none =>
      ⟨(do
          let l := layout.pair.before.forWorld w d
          let r := layout.pair.after.forWorld w d
          let ⟨same⟩ ← checkMachineTransfer completed.1 l r (referenceFuel - 8) (some layout)
          return ⟨completed.transfer same⟩), fun _ =>
        .error "cannot publish behavioral layout: machine agreement not certified at every fuel"⟩

def checkStartupAt (completed : StartupCompletes ps p d w referenceFuel)
    (layout : CheckedSchedule ps p q) (level : layout.proof.strength = .allOutcomes) :=
  (layout.prepareStartup completed level).atReference

theorem checkStartupAt_ordered_iff (completed : StartupCompletes ps p d w referenceFuel)
    (pair : CheckedProbePair p q) (saved : OrderedPlacement p q) :
    (checkStartupAt completed ⟨pair, .ordered saved⟩ rfl).isOk ↔ saved.machine.isSome := by
  cases h : saved.machine <;> simp [checkStartupAt, CheckedSchedule.prepareStartup,
    StartupCompletes.orderedAtReference, h, Except.isOk, Except.toBool, pure, Except.pure, throw]

theorem publicationFamily_ordered_iff (completed : StartupCompletes ps p d w referenceFuel)
    (pair : CheckedProbePair p q) (saved : OrderedPlacement p q)
    (accepted : (checkStartupAt completed ⟨pair, .ordered saved⟩ rfl).isOk = true) :
    ((CheckedSchedule.prepareStartup ⟨pair, .ordered saved⟩ completed rfl).publicationFamily accepted).isOk
      ↔ linkedStart pair = true := by
  cases h : linkedStart pair <;>
    simp [CheckedSchedule.prepareStartup, MachineFamily.orderedFromWitness?, h, Except.isOk, Except.toBool, pure, Except.pure, throw]

/-- A successful reference transfer cannot upgrade a bounded exchange
script to a publication proof. The saved evidence must cover all budgets. -/
theorem publicationFamily_behavioral_iff (completed : StartupCompletes ps p d w referenceFuel)
    (pair : CheckedProbePair p q) (evidence : BehaviorEvidence ps p q .allOutcomes)
    (plan : ExchangePlan ps p q)
    (accepted : (checkStartupAt completed ⟨pair, .behavioral .allOutcomes evidence plan⟩ rfl).isOk = true) :
    ((CheckedSchedule.prepareStartup ⟨pair, .behavioral .allOutcomes evidence plan⟩ completed rfl).publicationFamily
      accepted).isOk ↔ (plan.checkedFor? pair).isSome := by
  cases h : plan.checkedFor? pair <;>
    simp [CheckedSchedule.prepareStartup, h, Except.isOk, Except.toBool]

/-- A strict publication also requires an exact placement and a
completed reference run in the admitted world. -/
def checkStartup
    (completed : StartupCompletes ps p d w referenceFuel)
    (layout : CheckedSchedule ps p q)
    (exactLevel : layout.proof.strength = .allOutcomes) :
    Except String (PLift (MatchedStartup ps p q d)) := do
  let ⟨startup⟩ ← checkStartupAt completed layout exactLevel
  return ⟨⟨w, referenceFuel, startup⟩⟩

/-- Run the source from the checked link. Only a normal return reaches
the FIFO drain, and the drain itself must also complete normally. -/
def checkLinkedStartup (hw : HostPromise.Worlds ps w) (source : CheckedLink p w d) :
    Except String (PLift (StartupCompletes ps p d w referenceFuel)) := do
  let evaluated := Machine.runUnits referenceFuel (unitsOf source.linked) source.ready
  match run : evaluated.bindM (fun _ => Machine.drainJobs referenceFuel referenceFuel) with
  | .ok () final =>
    return ⟨hw, final, by
      rw [MachineCheckpoint.finish]
      simpa only [beforeJobs, M.bind_apply, source.equation, evaluated] using run⟩
  | _ => throw "machine startup did not complete normally"

/-- Use the accepted links and placement at the graph's final display.
Return the same links for observations on the retained callbacks. -/
def GraphState.checkSavedStartup (state : GraphState)
    (hw : HostPromise.Worlds state.promises w) (strength : state.layout.strength = .allOutcomes) :
    Except String (CheckedProbePair state.installed state.layout.installed ×
      PLift (MatchedStartup state.promises state.installed state.layout.installed state.startupDisplay)) := do
  let original ← state.originalLink
  let pair : CheckedProbePair state.installed state.layout.installed := ⟨original.link, ← state.layout.link⟩
  let ⟨completed⟩ ← checkLinkedStartup hw (pair.before.forWorld w state.startupDisplay)
  return (pair, ← checkStartup completed ⟨pair, state.layout.proof⟩ strength)

/-- Check a supplied admitted world, including the jobs it schedules. -/
def checkWorldStartup (p q : Program) (d : Display)
    (hw : HostPromise.Worlds ps w) :
    Except String (PLift (MatchedStartup ps p q d)) := do
  let pair : CheckedProbePair p q := ⟨← checkLink p, ← checkLink q⟩
  let l := pair.before.forWorld w d
  let r := pair.after.forWorld w d
  let ⟨same⟩ ← checkMachineTransfer hw l r (referenceFuel - 8) (probe := some pair)
  let ⟨completed⟩ ← checkLinkedStartup hw l
  return ⟨⟨w, referenceFuel, completed.transfer same⟩⟩

end EsmSplit.Approaches.Operations

end
