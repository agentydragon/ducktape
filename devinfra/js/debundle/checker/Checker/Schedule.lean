module

import Checker.DenseDecision
import Checker.JointDecision
import Checker.LinkedExchange
import Checker.Machine.Batch
import Checker.Machine.Exchange
import Checker.Exchange.Transfer
public import Checker.Machine.Schedule
public import Checker.Ordered.Placement
import Checker.RotationObservation
public import Checker.Schedule.Evidence
import Checker.Machine.ClosedExpression
import Checker.Schedule.Prepare
import Checker.Schedule.Capture
import EsmSplit.CoreJS.LinkedScheduleDifference
public import EsmSplit.CoreJS.Host.HostPromise
public import EsmSplit.CoreJS.Modules.LinkWorld
public import Checker.JointPlacementMachine
public import Checker.Machine.ExchangePlan
public import EsmSplit.CoreJS.Footprint.Reachability
import EsmSplit.CoreJS.WindowEnvelope
import EsmSplit.CoreJS.LocalPivotShape
import EsmSplit.CoreJS.PivotInputs
import EsmSplit.CoreJS.OrdinaryEnumAdmission
import EsmSplit.CoreJS.RunAhead
import EsmSplit.CoreJS.Equivalence.StateMatch

public section


/-! Compare two fixed schedules of the same statement occurrences.
Operation laws and frame proofs compose on the submitted linked rows.
The caller saves either the resulting machine family or an observation
at its proved strength, together with its effective world domain. -/

namespace Debundle.Checker

open CoreJS
open CoreJS.LinkedBehavior

/-- Keep the interpretation with the verdict. Machine placements retain just
the admitted checkpoint proof, independent of the startup route. -/
inductive BehaviorEvidence (ps : List HostPromise) (a b : Program) : Strength → Type where
  | initial (same : a = b) : BehaviorEvidence ps a b .allOutcomes
  | machine {level : Strength} (checked : MachineFamily.CheckedFor (HostPromise.Worlds ps) a b) :
      BehaviorEvidence ps a b level
  | observation {level : Strength}
      (same : Machine.Suspending.Equivalent level (HostPromise.Worlds ps) a b) : BehaviorEvidence ps a b level

def ExchangePlan.evidence {ps : List HostPromise} {a b : Program} (plan : ExchangePlan ps a b) :
    BehaviorEvidence ps a b plan.strength :=
  match plan with
  | .machine checked => .machine ⟨checked.sameExports, fun w _ => checked.before w⟩
  | .conditional checked .. => .machine checked
  | .observation _ same .. => .observation same

inductive MoveProof (promises : List HostPromise) (source candidate : Program) where
  | ordered (saved : OrderedPlacement source candidate)
  | certified (family : MachineFamily.Checked source candidate)
  | initial (same : source = candidate)
  | behavioral (plan : ExchangePlan promises source candidate)

/-- Both probe links and the decision about their order survive layout
checking. Only standalone transfers start without a layout. -/
structure CheckedSchedule (ps : List HostPromise) (p q : Program) where
  pair : CheckedProbePair p q
  proof : MoveProof ps p q

variable {ps : List HostPromise} {a b : Program} {allow : Bool}

@[expose]
def MoveProof.strength : MoveProof ps a b → Strength
  | .ordered _ | .certified _ | .initial _ => .allOutcomes
  | .behavioral plan => plan.strength

/-- Only a check that permits exchanges can return a weaker schedule result.
Both arms certify the entry's live export cells. -/
inductive Checked (promises : List HostPromise) (source candidate : Program) (allowInitializerSwap : Bool) where
  | ordered (saved : OrderedPlacement source candidate)
  | exchanged (allowed : allowInitializerSwap = true) (allOutcomesFailure : Option (Thunk AllOutcomesFailure))
      (plan : ExchangePlan promises source candidate)

def Checked.proof : Checked ps a b allow → MoveProof ps a b
  | .ordered saved => .ordered saved
  | .exchanged _ _ plan => .behavioral plan

theorem Checked.ordered_strength (saved : OrderedPlacement a b) :
    (Checked.ordered saved : Checked ps a b allow).proof.strength = .allOutcomes := by
  simp [Checked.proof, MoveProof.strength]

def Checked.allOutcomesFailure : Checked ps a b allow → Option (Thunk AllOutcomesFailure)
  | .ordered _ => none
  | .exchanged _ failure _ => failure

theorem Checked.exports (checked : Checked ps a b allow) : SameExports a b := by
  cases checked with
  | ordered saved => exact saved.links.sameExports
  | exchanged _ _ plan => exact plan.exports

def Checked.placement (checked : Checked ps a b false) : OrderedPlacement a b :=
  match checked with
  | .ordered saved => saved
  | .exchanged allowed .. => nomatch allowed

theorem Checked.orderedLinks (checked : Checked ps a b false) : HoistedFunctionLink.OrderedLinks a b :=
  checked.placement.links

/-- Publish the very family checked on this cut. Its export boundary and
all-budget checkpoint justify the exact level. -/
def Checked.ofMachinePlacement (swap : allow = true) {work : MachineFamily.Prepared a b}
    (placed : JointPlacement.Saved (fun _ => True) work) : Checked ps a b allow :=
  let family := placed.checked.unconditional
  .exchanged swap none (.machine family)

/-- Keep the admitted-world family with its original proof domain when
the exchange uses a host promise. -/
def Checked.ofAdmittedPlacement (swap : allow = true) {work : MachineFamily.Prepared a b}
    (placed : JointPlacement.Saved (HostPromise.Worlds ps) work)
    (steps : SuspendExchange.PrefixPlan) : Checked ps a b allow :=
  let family := placed.checked
  .exchanged swap none (.conditional family work steps)

/-- A refused boundary keeps its original diagnostic for the exact rule.
Force the check at most once across the decision and its report. -/
private abbrev LinkCheck {p q : Program} (pair : CheckedProbePair p q) :=
  Thunk (Except ExactProjectedSwap.ExchangeRefusal (PLift (MachineFamily.Boundary pair)))

private def linkCheck {p q : Program} (pair : CheckedProbePair p q) (rows : OrderedMachine.ScheduleRows pair) :
    LinkCheck pair := Thunk.mk fun _ => do
  let ⟨empty, _, exported⟩ ← checkLinkBoundary pair rows
  return ⟨exported, empty⟩

/-- A schedule refusal preserves the checker's diagnostic evidence for the CLI. -/
structure MoveRefusal where
  reason : String
  units : List Nat := []
  scheduleFailure : Option ScheduleFailure := none

def MoveRefusal.ofReason (reason : String) : MoveRefusal := { reason }

/-- The first advancing unit and the first outstanding source unit it crosses
for which neither is a possible pivot (`runsAhead`, or an expression whose
value the checker derives without reading a cell). The pivot
proof can also move all crossed units in the reverse direction. This syntactic
test only explains a refusal; it never prevents a proof attempt. -/
private def throwingAdvance? (promises : List HostPromise) (ready : State World.probe)
    (source candidate : List LinkedUnit) : Option (Nat × Option Nat) := Id.run do
  let ahead := fun u => runsAhead promises u || MachineClosedExpression.declares promises ready u
  let position : Std.HashMap Nat Nat := source.zipIdx.foldl (fun m (u, i) => m.insert u.id i) {}
  let units := source.toArray
  let mut seen : Std.HashSet Nat := {}
  -- Every source unit before `done` has already run in the candidate.
  let mut done := 0
  -- Below this cursor, every outstanding source unit is a possible reverse
  -- pivot. Extend the checked prefix only when a forward pivot fails.
  let mut reverse := 0
  for u in candidate do
    let i := position.getD u.id 0
    if done < i && !ahead u then
      reverse := max reverse done
      while reverse < i do
        let earlier := units[reverse]?
        unless seen.contains reverse || earlier.any ahead do
          return some (u.id, earlier.map (·.id))
        reverse := reverse + 1
    seen := seen.insert i
    while seen.contains done do
      done := done + 1
  return none

/-- Explain the first displaced declaration on the authored rows. A
diagnostic never provides evidence for accepting an exchange. -/
private def pivotFailure (ps : List HostPromise) (ready : State World.probe) (incoming : Thunk (Option (IncomingRegions ready)))
    (before after : List LinkedUnit) : StructuralRefusal := Id.run do
  let fallback := StructuralRefusal.unclassified "no machine proof for the requested change in initialization order"
  let k := (before.zip after).takeWhile (fun (x,y) => x.id == y.id) |>.length
  let some target := after[k]? | return fallback
  let some move := PreparedUnit.selectPivot? (PreparedUnit.ofUnits (before.drop k)) target.id none |
    return .unclassified s!"unit {target.id} is missing from the remaining linked schedule"
  let pivot := move.pivot.unit
  let pre := PreparedUnit.ofUnits (before.take k)
  if (localPivotShape? ps pivot).isNone && !ownedAllocDecl pivot && !MachineClosedExpression.declares ps ready pivot then
    return .coded (.nonLocalAllocation pivot.id) s!"unit {pivot.id} is not a local allocating declaration"
  unless (foreignReads pivot).all (cellReady ready (before.take k)) do
    return .unclassified s!"unit {pivot.id} may read a binding before its initialization (TDZ)"
  unless keysReady ready (before.take k) pivot do
    return .unclassified s!"unit {pivot.id} reads a computed key that may not hold a primitive"
  match checkPivot ready incoming pre move.crossed pivot with
  | .error why =>
    if why.reasonCode.isSome then return why
    if let .error exposed := windowEnvelope ready pre move.crossed pivot (fun _ => false) then
      return exposed
  | .ok _ => pure ()
  for read in foreignReadBindings pivot do
    let r := read.addr.region
    let subject := ProtectedRegion.readBinding pivot.id read
    let binding := s!"the binding of unit {r-1} that unit {pivot.id} reads"
    if let some (u,access) := firstMovedRegionAccess? r [] move.crossed then
      return .region ⟨subject,.windowScope u access⟩ s!"crossed unit {u.id} may write {binding}"
    if let some (u,access) := firstMovedRegionAccess? r (pre.filter (·.unit.id+1 != r)) [] then
      return .region ⟨subject,.windowScope u access⟩ s!"unit {u.id} may let crossed code write {binding}"
  -- A closure and its captured declaration can advance together.
  -- The first row may be private while the later one is not.
  for u in (after.drop (k+1)).takeWhile (fun u => !move.crossed.any (·.unit.id == u.id)) do
    if let some next := PreparedUnit.selectPivot? move.suffix u.id none then
      let crossed := move.crossed ++ next.crossed
      if let some (offender,access) := firstMovedRegionAccess? (u.id+1) (pre ++ [move.pivot]) crossed then
        return .region ⟨movedRegionSubject u,.windowScope offender access⟩
          (movedRegionAccessReason u.id (some offender))
  return .unclassified s!"unit {pivot.id} may not complete ahead of crossed units: {fallback.reason}"

private def exactRule (promises : List HostPromise) {source candidate : Program}
    (pair : CheckedProbePair source candidate) (rows : OrderedMachine.ScheduleRows pair)
    (allowInitializerSwap : Bool)
    (prepared : Schedule.Preparation pair)
    (cuts : Thunk (Option (Compose.Cuts promises prepared.work.get.pair.before.ready
      prepared.work.get.left prepared.work.get.right)))
    (boundary : LinkCheck prepared.work.get.pair) :
    Except ExactProjectedSwap.ExchangeRefusal (Checked promises source candidate allowInitializerSwap) := do
  let work := prepared.work.get
  let some ⟨ready⟩ := prepared.initial.get |
    throw ({ reason := "hoisted link states differ" } : ExactProjectedSwap.ExchangeRefusal)
  if swap : allowInitializerSwap = true ∧ !work.sameOrder then
    match ← JointDecision.exact? promises prepared cuts boundary with
    | .inl placed => return .ofMachinePlacement swap.1 placed
    | .inr placed => return .ofAdmittedPlacement swap.1 placed ⟨prepared.compact⟩
  return .ordered (← checkOrderedPlacement pair rows ready (!allowInitializerSwap))

/-- Require the full linked family for an exact verdict. When it fails, try
the observable comparison and keep the failed obligation for diagnostics.
Observing an exit never creates a machine certificate or an all-budget claim. -/
private def checkUnder (promises : List HostPromise) {source candidate : Program}
    (pair : CheckedProbePair source candidate) (rows : OrderedMachine.ScheduleRows pair) (allowInitializerSwap := false)
    (incoming : Thunk (Option (IncomingRegions pair.before.ready)) :=
      Thunk.mk fun _ => IncomingRegions.prepare? pair.before.ready) :
    Except MoveRefusal (Checked promises source candidate allowInitializerSwap) := do
  let before := rows.before.full
  let after := rows.after.full
  let prepared := Schedule.prepare pair rows
  let initial := prepared.initial
  let work := prepared.work
  let compact := prepared.compact
  let changed := prepared.changed
  let boundary := Thunk.mk fun _ => (linkCheck work.get.pair work.get.rows).get
  let cuts := Thunk.mk fun _ => Compose.scanPair promises work.get.pair.before.ready
    work.get.left work.get.right (promises.contains .nativeArrayIteration) prepared.inventory.get
  let attempt := exactRule promises pair rows allowInitializerSwap prepared cuts boundary
  match attempt with
  | .ok checked => return checked
  | .error failed => do
    -- Even an unreachable suffix belongs to the submitted permutation.
    -- A terminal observation cannot waive scope or inventory checks.
    let mut refusal := failed
    let mut stopped := none
    if allowed : allowInitializerSwap = true then
      if initial.get.isSome && prepared.inventory.get.isSome && changed.get.isNone then
        if let (.ok saved, some cuts) := (boundary.get, cuts.get) then
          match HostRotation.batch? work.get promises cuts with
          | .ok ⟨same⟩ =>
            let firstFailure := Thunk.mk fun _ =>
              AllOutcomesFailure.ofExchange failed (locateScheduleUnit source candidate before after)
                (Thunk.mk fun _ => compact.get.map ExchangeScript.Plan.length)
            return .exchanged allowed (some firstFailure)
              (.observation saved.down.exported same work.get ⟨compact⟩)
          | .error stuck =>
            -- This comparison can pass pairs that stop the exact one.
            -- Report the pair neither could pass.
            if stuck.exchange.isSome then
              refusal := stuck
              stopped := stuck.exchange
    -- Every proof has failed. The rest explains why.
    let exact := refusal.reason
    -- Names the units in each refusal's schedules (a diagnostic suffix only).
    let located (ids : List Nat) (why obligation exactExchange : String)
        (obligationCode : Option StructuralRefusalCode := none)
        (regionWitness : Option RegionWitness := none)
        (scheduleDifference : Option LinkedScheduleDifference := none)
        (crossed : Option Nat := none) : MoveRefusal :=
      -- Locate the crossed unit without attributing the refusal to its operation.
      let (reason, failure) := explainScheduleFailure source candidate before after (ids ++ crossed.toList)
        why obligation exactExchange obligationCode regionWitness scheduleDifference
      { reason, units := ids.eraseDups, scheduleFailure := some {failure with bindingConflict := refusal.bindingConflict} }
    let .isTrue allowed := (inferInstance : Decidable (allowInitializerSwap = true)) |
      throw (located refusal.units exact exact failed.reason (scheduleDifference := refusal.scheduleDifference))
    let missing (id : Nat) := ((before.find? (·.id == id)).bind fun u =>
      (OrdinaryEnum.site? u).map fun ⟨site, _⟩ => site.missingPromises promises).getD []
    let mayThrow (id : Nat) (crossed : Option Nat) :=
      s!"unit {id} may throw ahead of units it follows in the source" ++
        (crossed.map fun earlier => s!", including unit {earlier}").getD ""
    if refusal.bindingConflict.isNone then
      if let some conflict := refusal.exchange.bind fun e =>
          Schedule.hostOrderConflict? promises before after e.pair.1 e.pair.2 then
        let (a, first) := conflict.earlier
        let (b, second) := conflict.later
        let obligation := s!"{mayThrow b (some a)}; unit {a} reads the global `{first}` and unit {b} reads the global `{second}`, so the page can observe their order"
        throw (located [a, b] s!"move changes executable source order: cannot exchange units {a} and {b}; {obligation}" obligation failed.reason
          (some (.initializerMayThrowAhead b (missing b))) (crossed := some a))
    if let some (id, first) := throwingAdvance? promises pair.before.ready before after then
      -- Only blame a possible throw for the pair that stopped the proof.
      let blocked := stopped.map (·.pair)
      let some crossed := (match blocked with
          | none => some first
          | some (earlier, later) => if id == later then some (some earlier) else none)
        | throw (located refusal.units exact exact failed.reason)
      let obligation := mayThrow id crossed
      throw (located (refusal.units ++ [id]) s!"{exact}; {obligation}" obligation failed.reason
        (some (.initializerMayThrowAhead id (missing id))) (crossed := crossed))
    if !work.get.sameOrder && changed.get.isSome then
      throw (located refusal.units exact exact failed.reason)
    if !exportsMatchFrom pair.before pair.after then
      if let .ok a := EntryExports.resolve source.entry pair.before.linked then
        if let .ok b := EntryExports.resolve candidate.entry pair.after.linked then
          let why := EntryExports.mismatch a b
          throw (located refusal.units s!"{exact}; {why}" why failed.reason)
    if refusal.bindingConflict.isSome then
      throw (located refusal.units exact exact failed.reason)
    let pivot := pivotFailure promises pair.before.ready incoming before after
    throw (located refusal.units s!"{exact}; {pivot.reason}" pivot.reason failed.reason
      (StructuralRefusal.reasonCode pivot) (StructuralRefusal.regionWitness? pivot)
      (StructuralRefusal.linkedScheduleDifference? pivot))

/-- Report the failed obligation first. A displaced read elsewhere in the
schedule did not cause it, so name a method only if the failed exchange
involves one of its readers. -/
private def MoveRefusal.nameCapture (conflicts : List Schedule.CaptureConflict) (refusal : MoveRefusal) :
    MoveRefusal :=
  let named := conflicts.findSome? fun conflict =>
    (refusal.units.find? conflict.readers.contains).map (conflict.method, ·)
  match named with
  | none => refusal
  | some (method, reader) =>
    { refusal with reason := s!"{refusal.reason}; unit {reader} reads {method.binding.name}.{method.property.key}, so the move also needs proof that crossed code cannot replace it" }

/-- A capture crossing a possible write cannot use the startup identity as
evidence. Other proofs of the same schedules remain available, e.g. when the
crossed unit only initializes a fresh object. Keep independent deployment
contracts (such as absence of an own prototype key). -/
def checkMoveNaming (promises : List HostPromise) {source candidate : Program}
    (pair : CheckedProbePair source candidate) (allowInitializerSwap := false)
    (incoming : Thunk (Option (IncomingRegions pair.before.ready)) :=
      Thunk.mk fun _ => IncomingRegions.prepare? pair.before.ready)
    (rows : OrderedMachine.ScheduleRows pair := OrderedMachine.scheduleRows pair) :
    Except MoveRefusal (Checked promises source candidate allowInitializerSwap) := do
  -- withoutReads on [] is the identity. Only a refusal needs the diagnostic.
  if promises.isEmpty then
    return ← (checkUnder promises pair rows allowInitializerSwap incoming).mapError fun refusal =>
      refusal.nameCapture (Schedule.captureConflicts promises rows.before.full rows.after.full)
  let conflicts := Schedule.captureConflicts promises rows.before.full rows.after.full
  if conflicts.isEmpty then return ← checkUnder promises pair rows allowInitializerSwap incoming
  let ⟨effective, valid⟩ := HostPromise.withoutReads (conflicts.map (·.read)) promises
  let checked ← (checkUnder effective pair rows allowInitializerSwap incoming).mapError (·.nameCapture conflicts)
  match checked with
  | .ordered saved => return .ordered saved
  | .exchanged allowed failure plan =>
    return .exchanged allowed failure
        (plan.mono valid)

def checkLinkedMove (promises : List HostPromise) {source candidate : Program}
    (pair : CheckedProbePair source candidate) (allowInitializerSwap := false) :
    Except String (Checked promises source candidate allowInitializerSwap) :=
  (checkMoveNaming promises pair allowInitializerSwap).mapError (·.reason)

/-- Clients requiring an unconditional checkpoint use the same move
judgment. Neither an observation nor a script is a machine family. -/
def MachineFamily.require {p q} (pair : CheckedProbePair p q) : Except String (MachineFamily.Checked p q) := do
  let .exchanged _ none (.machine family) ← checkLinkedMove [] pair true
    | throw "expected an unconditional exchange"
  return family

def MachineFamily.check (p q : Program) : Except String (MachineFamily.Checked p q) := do
  MachineFamily.require (← checkProbePair p q)

def checkMoveSchedule (promises : List HostPromise) (source candidate : Program)
    (allowInitializerSwap := false) :
    Except MoveRefusal (Checked promises source candidate allowInitializerSwap) := do
  let pair ← (checkProbePair source candidate).mapError MoveRefusal.ofReason
  checkMoveNaming promises pair allowInitializerSwap

/-- Success without exchanges certifies the two input programs themselves,
without a reference execution or any host premise. -/
theorem checkMoveSchedule_ordered (promises : List HostPromise) (source candidate : Program)
    (accepted : (checkMoveSchedule promises source candidate).isOk = true) :
    HoistedFunctionLink.OrderedLinks source candidate := by
  cases h : checkMoveSchedule promises source candidate with
  | ok checked => exact checked.orderedLinks
  | error reason => simp [h, Except.isOk, Except.toBool] at accepted

end Debundle.Checker
