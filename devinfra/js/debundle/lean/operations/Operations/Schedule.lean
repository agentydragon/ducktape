module

public import Operations.DenseDecision
public import Operations.JointDecision
public import Operations.LinkedExchange
public import Operations.LinkedPivotPlacement
public import Operations.Machine.LiteralScript
public import Operations.Machine.Batch
public import Operations.Machine.Capture
public import Operations.Machine.Exchange
public import Operations.Exchange.Transfer
public import Operations.Machine.RegExp
public import Operations.Machine.Schedule
public import Operations.SeedReadPivot
public import Operations.Ordered.Placement
public import Operations.PrivateThrowAudit
public import Operations.Projected.Stop
public import Operations.RotationObservation
public import Operations.WeakMapMachine
public import Operations.Schedule.Evidence
public import EsmSplit.CoreJS.LinkedScheduleDifference
public import EsmSplit.CoreJS.Host.HostPromise
public import EsmSplit.CoreJS.Modules.LinkWorld
public import EsmSplit.CoreJS.WindowEnvelope
public import EsmSplit.CoreJS.LocalPivotShape
public import EsmSplit.CoreJS.PivotInputs
public import EsmSplit.CoreJS.OrdinaryEnumAdmission
public import EsmSplit.CoreJS.RunAhead
public import EsmSplit.CoreJS.Equivalence.StateMatch

public section

/-! Compare linked schedules modulo inert declaration rows and an optional
sequence of checked initializer exchanges. The linker does not call the host.
An exchange the exact rule cannot prove falls back to the linked pivot rule,
which runs a local allocating declaration ahead of units isolated from its
region. It preserves normal completions and uncaught throws, and may also
relate effects at a model stop. -/

namespace EsmSplit.Approaches.Operations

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

theorem restrictFamily {worlds : World → Prop} {ps : List HostPromise} {a b : Program}
    (checked : MachineFamily.CheckedFor worlds a b) (admit : ∀ w, HostPromise.Worlds ps w → worlds w) :
    MachineFamily.CheckedFor (HostPromise.Worlds ps) a b :=
  ⟨checked.sameExports, fun w hw => checked.before w (admit w hw)⟩

def BehaviorEvidence.mono {ps qs : List HostPromise} {level : Strength} {a b : Program}
    (evidence : BehaviorEvidence ps a b level) (admit : ∀ w, HostPromise.Worlds qs w → HostPromise.Worlds ps w) :
    BehaviorEvidence qs a b level :=
  match evidence with
  | .initial same => .initial same
  | .machine checked => .machine (restrictFamily checked admit)
  | .observation same => .observation (same.mono admit)

/-- The first row selects the observation rule. The script alone cannot
supply a proof; every branch inspects the installed schedules. -/
def stoppedPreview? {p q} (pair : CheckedProbePair p q) (ps : List HostPromise)
    (steps : Thunk (Option (List Nat)) := Thunk.mk fun _ => none) :
    Option (PLift (Machine.Suspending.Equivalent .upToStop (HostPromise.Worlds ps) p q)) := do
  match unitsOf pair.before.linked with
  | (_, .decl _ _ (.new ..), _) :: _ | (_, .decl _ _ (.obj _), _) :: _ =>
    if host : ps = [.ecmascript] then
      let ⟨same⟩ ← WeakMapMachine.check pair
      return ⟨by rw [host]; exact same⟩
    else none
  | (_, .throw _, _) :: _ =>
    if let some ⟨checked⟩ := PrivateThrow.entry? pair steps.get then
      return ⟨checked.equivalent ps⟩
    PrivateThrow.prefix? pair ps steps.get
  | (_, .expr (.call ..), _) :: _ =>
    HostRotation.observation? (MachineFamily.prepare pair (OrderedMachine.scheduleRows pair)) ps
  | _ => ProjectedStop.check? pair ps

/-- The stop proof alone can ignore an unreachable tail. For a move,
also check that swapping the first two rows produces the actual target,
including its captures. The three-row host rotation checks its own cut. -/
private def observedExchange? {p q} (work : MachineFamily.Prepared p q) (ps : List HostPromise)
    (steps : Thunk (Option (List Nat))) :
    Option (PLift (Machine.Suspending.Equivalent .upToStop (HostPromise.Worlds ps) p q)) := do
  if let some hit := HostRotation.captured? work ps then return hit
  if let some hit := HostRotation.method? work ps then return hit
  if let some hit := HostRotation.argumentWindow? work ps then return hit
  if let some hit := HostRotation.enumWindow? work ps then return hit
  if let some hit := HostRotation.window? work ps then return hit
  if let some hit := HostRotation.group? work ps then return hit
  if let some hit := HostRotation.computed? work ps then return hit
  if let some hit := HostRotation.pathLiteral? work ps then return hit
  match work.left with
  | (_, .expr (.call ..), _) :: _ :: _ :: _ => HostRotation.observation? work ps
  | [(_, .decl .var _ (.get ..), _),(_, .decl .const _ (.obj _), _)] =>
    HostRotation.observation? work ps
  | [a,b] =>
    guard (steps.get == some [0])
    match a.stmt, b.stmt with
    | .throw _, _ | .expr (.prim (.unresolvedImport ..) []), _
    | .decl _ _ (.new ..), _ | .decl _ _ (.obj _), .decl _ _ (.new ..) =>
      let ⟨_⟩ ← (MachineExchange.checkOrdered [b,a] work.right).toOption
      let ⟨_⟩ ← work.suffix.get.toOption
      stoppedPreview? work.pair ps steps
    | _, _ => none
  | _ => none

def scriptObservation? {ps : List HostPromise} {p q : Program}
    (level : Strength) (pair : CheckedProbePair p q) (plan : ExchangePlan ps p q) :
    Option (PLift (Machine.Suspending.Equivalent level (HostPromise.Worlds ps) p q)) := do
  let .script _ steps := plan | none
  match h : level with
  | .allOutcomes => none
  | .endings =>
    let ⟨checked⟩ ← PrivateThrow.entry? pair steps.materialize
    return ⟨by rw [h]; exact (checked.endings ps).2⟩
  | .upToStop =>
    let ⟨same⟩ ← stoppedPreview? pair ps (Thunk.mk fun _ => steps.materialize)
    return ⟨by rw [h]; exact same⟩

structure ExchangeResult (ps : List HostPromise) (a b : Program) where
  strength : Strength
  exports : SameExports a b
  evidence : BehaviorEvidence ps a b strength

/-- The record recognizer supplies the actual saved cut and the comparison
of its original rows. These are erased; only the selection is observable. -/
inductive CheckedRecord (ps : List HostPromise) (a b : Program) : Prop where
  | found {effective : List HostPromise} {work : MachineFamily.Prepared a b}
      (saved : JointPlacement.Saved (HostPromise.Worlds effective) work)
      (rows : RecordRotation.Comparison effective work.pair.before.ready work.left work.right)
      (admit : ∀ w, HostPromise.Worlds ps w → HostPromise.Worlds effective w)

inductive RetainedAppend (a b : Program) : Prop where
  | found {work : MachineFamily.Prepared a b} (saved : JointPlacement.Saved (fun _ => True) work)
      (rows : MachineStringAppendPlacement.Comparison work.pair.before.ready work.left work.right)

inductive ExchangeChoice (ps : List HostPromise) (a b : Program) where
  | ordinary (result : ExchangeResult ps a b)
  | record (hit : CheckedRecord ps a b)
  | recordScalar (hit : ∃ work : MachineFamily.Prepared a b, ∃ _ : JointPlacement.Saved (fun _ => True) work,
      RecordScalar.Witness work.pair.before.ready work.left work.right)
  | retained (hit : RetainedAppend a b)
  | seed (hit : ∃ pair : CheckedProbePair a b, SeedReadPivot.Checked pair)

def ExchangeChoice.result : ExchangeChoice ps a b → ExchangeResult ps a b
  | .recordScalar hit => ⟨.allOutcomes, by obtain ⟨_, saved, _⟩ := hit; exact saved.boundary.exported,
      .machine (by obtain ⟨_, saved, _⟩ := hit; exact restrictFamily saved.checked (fun _ _ => trivial))⟩
  | .ordinary checked => checked
  | .seed hit => ⟨.upToStop, by obtain ⟨_, h⟩ := hit; exact h.exports,
      .machine (by obtain ⟨_, h⟩ := hit; exact ⟨h.exports, fun w _ => h.machine.before w⟩)⟩
  | .retained hit => ⟨.allOutcomes, by cases hit with | found saved _ => exact saved.boundary.exported,
      .machine (by cases hit with | found saved _ => exact restrictFamily saved.checked (fun _ _ => trivial))⟩
  | .record hit => ⟨.allOutcomes, by cases hit with | found saved _ _ => exact saved.boundary.exported,
      .machine (by cases hit with | found saved _ admit => exact restrictFamily saved.checked admit)⟩

/-- Expose the observation level certified by the chosen rule. -/
abbrev ExchangeChoice.strength (choice : ExchangeChoice ps a b) := choice.result.strength

def ExchangeChoice.mono (choice : ExchangeChoice ps a b)
    (admit : ∀ w, HostPromise.Worlds qs w → HostPromise.Worlds ps w) : ExchangeChoice qs a b :=
  match choice with
  | .recordScalar hit => .recordScalar hit
  | .seed hit => .seed hit
  | .retained hit => .retained hit
  | .ordinary checked => .ordinary ⟨checked.strength, checked.exports, checked.evidence.mono admit⟩
  | .record hit => .record (by
      cases hit with
      | found saved rows accepted => exact .found saved rows (fun w hw => accepted w (admit w hw)))

inductive MoveProof (promises : List HostPromise) (source candidate : Program) where
  | ordered (saved : OrderedPlacement source candidate)
  | certified (family : MachineFamily.Checked source candidate)
  | behavioral (strength : Strength) (evidence : BehaviorEvidence promises source candidate strength)
      (plan : ExchangePlan promises source candidate)

/-- Both probe links and the decision about their order survive layout
checking. Only standalone transfers start without a layout. -/
structure CheckedSchedule (ps : List HostPromise) (p q : Program) where
  pair : CheckedProbePair p q
  proof : MoveProof ps p q

variable {ps : List HostPromise} {a b : Program} {allow : Bool}

@[expose]
def MoveProof.strength : MoveProof ps a b → Strength
  | .ordered _ | .certified _ => .allOutcomes
  | .behavioral level .. => level

/-- Only a check that permits exchanges can return a weaker schedule result.
Both arms certify the entry's live export cells. -/
inductive Checked (promises : List HostPromise) (source candidate : Program) (allowInitializerSwap : Bool) where
  | ordered (saved : OrderedPlacement source candidate)
  | exchanged (allowed : allowInitializerSwap = true) (choice : ExchangeChoice promises source candidate)
      (allOutcomesFailure : Option (Thunk AllOutcomesFailure))
      (plan : ExchangePlan promises source candidate)

def Checked.proof : Checked ps a b allow → MoveProof ps a b
  | .ordered saved => .ordered saved
  | .exchanged _ choice _ plan => .behavioral choice.result.strength choice.result.evidence plan

theorem Checked.ordered_strength (saved : OrderedPlacement a b) :
    (Checked.ordered saved : Checked ps a b allow).proof.strength = .allOutcomes := by
  simp [Checked.proof, MoveProof.strength]

def Checked.allOutcomesFailure : Checked ps a b allow → Option (Thunk AllOutcomesFailure)
  | .ordered _ => none
  | .exchanged _ _ failure _ => failure

theorem Checked.exports (checked : Checked ps a b allow) : SameExports a b := by
  cases checked with
  | ordered saved => exact saved.links.sameExports
  | exchanged _ choice _ _ => exact choice.result.exports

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
  .exchanged swap (.ordinary ⟨.allOutcomes, family.sameExports, .machine (restrictFamily placed.checked (fun _ _ => trivial))⟩)
    none (.machine family)

/-- Keep the admitted-world family with its original proof domain when
the exchange uses a host promise. -/
def Checked.ofAdmittedPlacement (swap : allow = true) {work : MachineFamily.Prepared a b}
    (placed : JointPlacement.Saved (HostPromise.Worlds ps) work)
    (steps : SuspendExchange.PrefixPlan) : Checked ps a b allow :=
  let family := placed.checked
  .exchanged swap (.ordinary ⟨.allOutcomes, family.sameExports, .machine family⟩)
    none (.conditional family work steps)

/-- Inspect the first supplied crossing before choosing a script proof.
Discarded literal/scalar and read/allocation insertions have disjoint pivot
shapes. Keep the result with the layout; consumers never search a script. -/
private def insertionFor? (ready : State World.probe) (us vs : List LinkedUnit) (steps : List Nat) :
    Option (PLift (MachineFamily.PrefixRuns (fun _ => True) ready us vs)) := do
  let i :: _ := steps | none
  let earlier ← us[i]?
  let later ← us[i+1]?
  match earlier.stmt, later.stmt with
  | .expr _, .decl _ _ e =>
    if e.literalValue?.isSome || (e matches .var _) then
      MachineLiteralScript.preparedLeft? ready us vs (some steps)
    else LinkedPivotPlacement.compare? ready us vs (some steps)
  | .decl .const _ _, .expr _ =>
    let ⟨rev⟩ ← MachineLiteralScript.preparedLeft? ready vs us (some steps.reverse)
    return ⟨fun w hw d n => (rev w hw d n).symm⟩
  | .decl .const .., .decl .const _ (.call (.var f) []) =>
    let callee ← SharedPrefix.returnCallee? ready later.env f
    guard callee.body.literalValue?.isSome
    let ⟨same⟩ ← MachinePrefix.compare? ready us vs false
    return ⟨fun w _ d n => same w d (n+2)⟩
  | .decl .., .decl _ _ (.get ..) | .decl _ _ (.get ..), .decl .. =>
    let ⟨same⟩ ← MachinePrefix.compare? ready us vs false
    return ⟨fun w _ d n => same w d (n+2)⟩
  | _, _ => none

/-- Both placement rules have resolved public cells. Exact exchanges also
checked emptiness; a linked pivot still needs that check at zero ticks.
Neither a missing boundary nor a failed machine proof invalidates the
evaluator guarantee: keep the prepared script for bounded transfer. -/
private def planFor (ps : List HostPromise) (work : MachineFamily.Prepared p q)
    (script : Thunk (Option (List Nat)))
    (saved : Option (PLift (MachineFamily.Boundary work.pair))) : ExchangePlan ps p q := Id.run do
  if let some boundary := saved then
    let result : Except String (ExchangePlan ps p q) :=
      MachineFamily.checkWithFor work (saved := some boundary) fun us vs lift => do
        if let .ok ⟨runs⟩ := MachineFamily.comparePrefix work ps us vs then
          return .machine (lift (fun _ => True) (fun w _ => runs w)).unconditional
        let positions := script.get
        let insertion := positions.bind List.head? |>.any fun i =>
          (us[i]?).any (fun u => u.stmt matches .expr _) ||
          (us[i+1]?).any (fun u => u.stmt matches .expr _)
        if insertion then
          if let some ⟨runs⟩ := positions.bind (insertionFor? work.pair.before.ready us vs) then
            return .machine (lift (fun _ => True) runs).unconditional
        let some ⟨runs⟩ := MachineCapture.compare? ps work.pair.before.ready us vs <|>
            (MachineRegExp.compare? ps work.pair.before.ready us vs).map (fun ⟨all⟩ =>
              ⟨fun w hw d n => all w hw d (n+2)⟩)
          | throw "unsupported conditional prefix"
        return .conditional (lift (HostPromise.Worlds ps) runs) work (.generated script)
    if let .ok checked := result then return checked
  return .script work (.generated script)

/-- Check that both actual links start with the same captured hoisted
functions and export cells. Once those are installed, only the non-inert
schedule needs to be compared. The initializer rule checks every adjacent
exchange against the actual linked prefix. -/
private def checkExactExchange (promises : List HostPromise) {source candidate : Program}
    (work : MachineFamily.Prepared source candidate) (compact : Thunk (Option ExchangeScript.Plan))
    (plan : Thunk (Option (List Nat)))
    {allowInitializerSwap : Bool} (swap : allowInitializerSwap = true) :
    Except ExactProjectedSwap.ExchangeRefusal (Checked promises source candidate allowInitializerSwap) := do
  let pair := work.pair
  let rows := work.rows
  let boundary := Thunk.mk fun _ => checkLinkBoundary pair rows
  let savedBoundary : Thunk (Option (PLift (MachineFamily.Boundary pair))) := Thunk.mk fun _ => do
    let ⟨empty, _, exported⟩ ← boundary.get.toOption
    return ⟨exported, empty⟩
  if let some saved := ConstantCallPlacement.check? work savedBoundary then
    return .ofMachinePlacement swap saved
  if let some placed := JointDecision.capture? promises work compact savedBoundary then
    return .ofAdmittedPlacement swap placed (.generated plan)
  if let some placed := JointDecision.forwarded? work savedBoundary then
    return .ofMachinePlacement swap placed
  if let some placed := JointDecision.lexical? work savedBoundary then
    return .ofMachinePlacement swap placed
  if let some ⟨rows⟩ := ArithmeticPlacement.check? pair.before.ready work.left work.right then
    if let some saved := JointPlacement.finishMachineFor (fun _ => True) work savedBoundary
        (fun w _ d n => rows.machine w d (n+2)) then
      return .ofMachinePlacement swap saved
  if let some placed := JointDecision.regexp? promises work (Thunk.mk fun _ => compact.get.map (·.take 3)) savedBoundary then
    return .ofAdmittedPlacement swap placed (.generated plan)
  if let some placed := JointDecision.append? work plan savedBoundary then
    return .ofMachinePlacement swap placed
  -- Carry the checked machine evidence with the rotation through publication.
  if let some (saved, ⟨comparison⟩) := RecordRotation.check? promises work savedBoundary then
    let shape := compact.get.map (·.take 4)
    if shape == some [1,2,3] || shape == some [3,2,1] then
      return .exchanged swap (.record (.found saved comparison (fun _ hw => hw))) none
        (.conditional saved.checked work (.generated plan))
  if let some rows := MachineStringAppendPlacement.checkRetained? pair.before.ready work.left work.right plan then
    if let some saved := JointPlacement.finishMachineFor (fun _ => True) work savedBoundary
        (fun w _ d n => rows.machine w d (n+2)) then
      return .exchanged swap (.retained (.found saved rows)) none (.machine saved.checked.unconditional)
  let singleton := compact.get.bind fun steps =>
    if steps.length == 1 then some (steps.take 1) else none
  if let some (saved, ⟨rows⟩) := RecordScalar.check? work singleton savedBoundary then
    return .exchanged swap (.recordScalar ⟨work, saved, rows⟩) none
      (.machine saved.checked.unconditional)
  if let some placed := JointDecision.aggregates? work compact savedBoundary then
    return .ofMachinePlacement swap placed
  if let some ⟨order⟩ := MachineExchange.segment? work.left work.right then
    if let some saved := JointPlacement.finishMachineFor (fun _ => True) work savedBoundary
        (fun w _ d n => congrFun (order.machine w n) (linkState w d pair.before.ready)) then
      return .ofMachinePlacement swap saved
  -- Replay linked crossings at the reached machine states. The script
  -- checks the final units and captures, and the lift restores the full
  -- schedules, including the zero- and one-tick cases.
  let ⟨runs⟩ ← MachineExchange.checkStepsFor
    (LinkedExchange.step? pair.before.ready) work.left work.right plan.get
  let _ ← boundary.get
  let some saved := JointPlacement.finishMachineFor (fun _ => True) work savedBoundary
      (fun w _ d n => runs w n (linkState w d pair.before.ready) ⟨d,rfl⟩) |
    throw ("cannot restore the checked machine exchange to both linked schedules" :
      ExactProjectedSwap.ExchangeRefusal)
  return .ofMachinePlacement swap saved

/-- A schedule refusal preserves the checker's diagnostic evidence for the CLI. -/
structure MoveRefusal where
  reason : String
  units : List Nat := []
  scheduleFailure : Option ScheduleFailure := none

def MoveRefusal.ofReason (reason : String) : MoveRefusal := { reason }

/-- The first advancing unit and the first outstanding source unit it crosses
for which neither is a possible pivot (`runsAhead`). The pivot
proof can also move all crossed units in the reverse direction. This filter
only nominates pivots. The linked checker verifies their frames and completions. -/
private def throwingAdvance? (promises : List HostPromise) (source candidate : List LinkedUnit) :
    Option (Nat × Option Nat) := Id.run do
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
    if done < i && !runsAhead promises u then
      reverse := max reverse done
      while reverse < i do
        let earlier := units[reverse]?
        unless seen.contains reverse || earlier.any (runsAhead promises) do
          return some (u.id, earlier.map (·.id))
        reverse := reverse + 1
    seen := seen.insert i
    while seen.contains done do
      done := done + 1
  return none

/-- A declaration that captures the writable method via the stable-read rule.
Match linked syntax, where a shadowed Object is a lexical read, not a globalRef. -/
private def capturesDefiner : CoreJS.Stmt → Bool
  | .decl _ _ (.get (.prim (.globalRef name) []) (.str key)) =>
    let method := StableIntrinsic.objectDefineProperty
    name == method.binding.name && key == (method.property.key : JSString)
  | _ => false

/-- An inert unit, literal initializer or closure creation cannot replace a
realm method or invoke a setter. Do not extend this to arbitrary computed
keys or property reads: their coercions and getters can run supplied code. -/
private def transparentToCapture (stmt : CoreJS.Stmt) : Bool :=
  stmt.inert || match stmt with
    | .decl _ _ e => e.isLiteral || (e matches .func _)
    | _ => false

/-- Record the preceding capture for each potentially effectful unit, including
captures themselves. An exchange inside one interval is left to the normal
checker. Crossing a capture in either direction changes at least one pair. -/
private def captureIntervals (units : List LinkedUnit) : List (Nat × Option Nat) := Id.run do
  let mut previous := none
  let mut result := []
  for u in units do
    unless transparentToCapture u.stmt do
      result := (u.id, previous) :: result
      if capturesDefiner u.stmt then previous := some u.id
  return result

private def captureConflict? (source candidate : List LinkedUnit) : Option Nat := Id.run do
  unless source.any (fun u => capturesDefiner u.stmt) do return none
  let intervals := Std.HashMap.ofList (captureIntervals source)
  for (id, previous) in captureIntervals candidate do
    unless intervals[id]? == some previous do
      return some id
  return none

/-- Explain the first displaced declaration on the authored rows. A
diagnostic never provides evidence for accepting an exchange. -/
private def pivotFailure (ps : List HostPromise) {w} (ready : State w) (incoming : Thunk (Option (IncomingRegions ready)))
    (before after : List LinkedUnit) : StructuralRefusal := Id.run do
  let fallback := StructuralRefusal.unclassified "no machine proof for the requested change in initialization order"
  let k := (before.zip after).takeWhile (fun (x,y) => x.id == y.id) |>.length
  let some target := after[k]? | return fallback
  let some move := PreparedUnit.selectPivot? (PreparedUnit.ofUnits (before.drop k)) target.id none |
    return .unclassified s!"unit {target.id} is missing from the remaining linked schedule"
  let pivot := move.pivot.unit
  let pre := PreparedUnit.ofUnits (before.take k)
  if (localPivotShape? ps pivot).isNone && !ownedAllocDecl pivot then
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

/-- Compare dense spreads on the linked declarations at their reached stores. -/
private def checkDenseWork? (promises : List HostPromise) {p q : Program}
    (work : MachineFamily.Prepared p q) (plan : Thunk (Option (List Nat))) :
    Option (MachineFamily.Checked p q) := do
  let pair := work.pair
  let rows := work.rows
  guard (promises.contains .nativeArrayIteration)
  guard (rows.before.full.all (fun u => u.stmt matches .decl .const .. | .expr (.arr _)) &&
    rows.before.full.any (fun u => match u.stmt with
      | .decl _ _ e => PrefixProjection.variableSpread e
      | _ => false))
  let _ ← work.initial
  let ⟨empty, _, exported⟩ ← (checkLinkBoundary pair rows).toOption
  let boundary : MachineFamily.Boundary pair := ⟨exported, empty⟩
  let (machine, _) ← DenseDecision.joint? promises work plan.get boundary
  return machine

def checkDensePlacement? (promises : List HostPromise) {p q : Program} (pair : CheckedProbePair p q)
    (rows : OrderedMachine.ScheduleRows pair)
    (initial : Option (PLift (pair.before.ready = pair.after.ready)))
    (plan : Thunk (Option (List Nat))) :
    Option (MachineFamily.Checked p q) :=
  checkDenseWork? promises (MachineFamily.prepare pair rows initial) plan

/-- A discarded string or number rules out both dense paths for every script. -/
theorem checkDensePlacement_discarded_scalar (ps : List HostPromise) {p q : Program}
    (pair : CheckedProbePair p q) (rows : OrderedMachine.ScheduleRows pair)
    (initial : Option (PLift (pair.before.ready = pair.after.ready))) (plan : Thunk (Option (List Nat)))
    {id env e} (member : (id, Stmt.expr e, env) ∈ rows.before.full)
    (scalar : (e matches .str _ | .num _) = true) :
    checkDensePlacement? ps pair rows initial plan = none := by
  have reject : rows.before.full.all (fun u => u.stmt matches .decl .const .. | .expr (.arr _)) = false := by
    cases h : rows.before.full.all (fun u => u.stmt matches .decl .const .. | .expr (.arr _)) with
    | false => rfl
    | true =>
      have ok := List.all_eq_true.mp h _ member
      cases e <;> first | contradiction | cases ok
  cases offered : ps.contains .nativeArrayIteration <;>
    simp [checkDensePlacement?, checkDenseWork?, MachineFamily.prepare, reject, guard]

/-- Prove the move by exact adjacent exchanges when possible. Otherwise run
allocation-only declarations ahead of crossed units by the linked pivot rule:
each moved initializer writes only its own region, the linked heap holds no
pointer into that region, and no crossed unit captures a cell there. So a
crossed unit cannot read the declared binding (TDZ), observe its objects, or
call code that does. A binding the initializer reads in another region gets
the same protection, except from that region's own local declaration, so no
crossed unit writes it. A refusal lists the linked unit ids it names.

The result holds in every world that satisfies `promises`
(`HostPromise.Worlds`); with none, in every world. Exact exchange can project
a stable intrinsic read to its value at the same fuel cost. The pivot rule
can use the same read to prove an initializer completes without effects.
Exact exchanges give equal runs (`.allOutcomes`); the
pivot rule gives equal endings and equal effects up to a stop (`.upToStop`),
or equal endings only (`.endings`) when the schedule rotates a local group. -/
private def checkUnder (promises : List HostPromise) {source candidate : Program}
    (pair : CheckedProbePair source candidate) (rows : OrderedMachine.ScheduleRows pair) (allowInitializerSwap := false)
    (incoming : Thunk (Option (IncomingRegions pair.before.ready)) :=
      Thunk.mk fun _ => IncomingRegions.prepare? pair.before.ready) :
    Except MoveRefusal (Checked promises source candidate allowInitializerSwap) := do
  let before := rows.before.full
  let after := rows.after.full
  -- Both checks compare the two linked heaps, whose closures carry their whole
  -- function bodies: compare them once.
  let initial := Thunk.mk fun _ => StateMatch.probe pair.before.ready pair.after.ready
  -- When exchanges are allowed, one scan selects the route and finds
  -- the cut. Ordered moves never force the suffix or exchange script.
  let work := Thunk.mk fun _ => MachineFamily.prepare pair rows initial.get
  -- A checked suffix contributes no positions (Prepared.window_script).
  -- Otherwise replay and diagnostics need the actual full schedules.
  let compact := Thunk.mk fun _ =>
    if work.get.suffix.get.isOk then ExchangeScript.planFor work.get.left work.get.right
    else ExchangeScript.planFor rows.before.units rows.after.units
  -- List-based fallbacks share a single expansion if one actually asks.
  let plan := Thunk.mk fun _ => compact.get.map ExchangeScript.Plan.toList
  -- A projected exchange can hide a redirected receiver. Only the dense
  -- proof compares the two actual spread operands independently.
  let changed := Thunk.mk fun _ =>
    let unmatched := unmatchedUnitIds work.get.left work.get.right
    work.get.right.find? (fun u => unmatched.contains u.id)
  let attempt : Except ExactProjectedSwap.ExchangeRefusal (Checked promises source candidate allowInitializerSwap) := do
    let some ⟨ready⟩ := initial.get |
      throw ({ reason := "hoisted link states differ" } : ExactProjectedSwap.ExchangeRefusal)
    if swap : allowInitializerSwap = true ∧ !work.get.sameOrder then
      if let some row := changed.get then
        throw { reason := s!"unit {row.id} changed its statement or captured bindings", units := [row.id] }
      return ← checkExactExchange promises work.get compact plan swap.1
    return .ordered (← checkOrderedPlacement pair rows ready (!allowInitializerSwap))
  match attempt with
  | .ok checked => return checked
  | .error refusal => do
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
      { reason, units := ids.eraseDups, scheduleFailure := some failure }
    let .isTrue allowed := (inferInstance : Decidable (allowInitializerSwap = true)) |
      throw (located refusal.units exact exact exact (scheduleDifference := refusal.scheduleDifference))
    if let some (id, crossed) := throwingAdvance? promises before after then
      let missing := ((before.find? (·.id == id)).bind fun u =>
        (OrdinaryEnum.site? u).map fun ⟨site, _⟩ => site.missingPromises promises).getD []
      let obligation := s!"unit {id} may throw ahead of units it follows in the source" ++
        (crossed.map fun earlier => s!", including unit {earlier}").getD ""
      throw (located (refusal.units ++ [id]) s!"{exact}; {obligation}" obligation exact
        (some (.initializerMayThrowAhead id missing)) (crossed := crossed))
    if let some machine := checkDenseWork? promises work.get plan then
      return .exchanged allowed (.ordinary ⟨.allOutcomes, machine.sameExports,
        .machine ⟨machine.sameExports, fun w _ => machine.before w⟩⟩) none (.machine machine)
    if !work.get.sameOrder && changed.get.isSome then
      throw (located refusal.units exact exact exact)
    let firstFailure : Thunk AllOutcomesFailure := Thunk.mk fun _ =>
      AllOutcomesFailure.ofExchange refusal (locateScheduleUnit source candidate before after)
        (Thunk.mk fun _ => compact.get.map ExchangeScript.Plan.length)
    if initial.get.isSome then
      if let some ⟨hit⟩ := SeedReadPivot.check? work.get plan.get incoming then
        return .exchanged allowed (.seed ⟨_, hit⟩) (some firstFailure) (.machine hit.machine)
      -- Keep the published pivot level and the original exchange refusal.
      -- A checked insertion also transfers every startup checkpoint.
      if let some ⟨runs⟩ := plan.get.bind (insertionFor? pair.before.ready work.get.left work.get.right) then
        if let .ok ⟨lift⟩ := MachineFamily.checkedLift work.get none then
          let family := lift.lift (HostPromise.Worlds promises) (fun w _ => runs w trivial)
          return .exchanged allowed (.ordinary ⟨.upToStop, family.sameExports, .machine family⟩)
            (some firstFailure) (.conditional family work.get (.generated plan))
      if let some ⟨same⟩ := observedExchange? work.get promises plan then
        if let .ok ⟨_, _, exported⟩ := checkLinkBoundary pair rows then
          return .exchanged allowed (.ordinary ⟨.upToStop, exported, .observation same⟩)
            (some firstFailure) (.script work.get (.generated plan))
    if let .ok ⟨empty,_,exports⟩ := checkLinkBoundary pair rows then
      let boundary : PLift (MachineFamily.Boundary pair) := ⟨exports,empty⟩
      let route := planFor promises work.get plan (some boundary)
      if let some checked := route.checkedFor? pair then
        return .exchanged allowed (.ordinary ⟨.allOutcomes,exports,.machine checked.down⟩) none route
      if let some ⟨same⟩ := HostRotation.batch? work.get promises incoming then
        return .exchanged allowed (.ordinary ⟨.upToStop,exports,.observation same⟩)
          (some firstFailure) (.script work.get (.generated plan))
      if let some checked := scriptObservation? .endings pair route then
        return .exchanged allowed (.ordinary ⟨.endings,exports,.observation checked.down⟩)
          (some firstFailure) route
    if !exportsMatchFrom pair.before pair.after then
      if let .ok a := EntryExports.resolve source.entry pair.before.linked then
        if let .ok b := EntryExports.resolve candidate.entry pair.after.linked then
          let why := EntryExports.mismatch a b
          throw (located refusal.units s!"{exact}; {why}" why exact)
    let pivot := pivotFailure promises pair.before.ready incoming before after
    throw (located refusal.units s!"{exact}; {pivot.reason}" pivot.reason exact
      (StructuralRefusal.reasonCode pivot) (StructuralRefusal.regionWitness? pivot)
      (StructuralRefusal.linkedScheduleDifference? pivot))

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
  let some id := captureConflict? rows.before.full rows.after.full |
    return ← checkUnder promises pair rows allowInitializerSwap incoming
  let keep := fun (p : HostPromise) => !(p matches .observations .. | .intrinsic .. | .unreplacedBinding ..)
  let checked ← (checkUnder (promises.filter keep) pair rows allowInitializerSwap incoming).mapError fun refusal =>
    { refusal with reason := s!"cannot justify the Object.defineProperty capture across unit {id} without stable host reads: {refusal.reason}" }
  match checked with
  | .ordered saved => return .ordered saved
  | .exchanged allowed result failure plan =>
    return .exchanged allowed (result.mono (fun _ hw p hp => hw p (List.mem_filter.mp hp).1)) failure
        (plan.mono (fun _ hw p hp => hw p (List.mem_filter.mp hp).1))

def checkLinkedMove (promises : List HostPromise) {source candidate : Program}
    (pair : CheckedProbePair source candidate) (allowInitializerSwap := false) :
    Except String (Checked promises source candidate allowInitializerSwap) :=
  (checkMoveNaming promises pair allowInitializerSwap).mapError (·.reason)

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

end EsmSplit.Approaches.Operations
