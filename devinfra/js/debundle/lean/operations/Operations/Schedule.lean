module

public import Operations.OrderedExecution
public import Operations.ScheduleEvidence
public import Operations.StableRead
public import EsmSplit.CoreJS.ExactProjectedSwap
public import EsmSplit.CoreJS.HostPromise
public import EsmSplit.CoreJS.HoistedFunctionLink
public import EsmSplit.CoreJS.LinkWorld
public import EsmSplit.CoreJS.LinkedPivotCertificate
public import EsmSplit.CoreJS.LinkedPivotCheck
public import EsmSplit.CoreJS.OrdinaryEnumMove
public import EsmSplit.CoreJS.RunAhead
public import EsmSplit.CoreJS.StateMatch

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

private theorem runUnits_zero {w : World} (units : List LinkedUnit) (s : State w) :
    runUnits 0 units s = if units.isEmpty then .ok () s else .fuel := by
  cases units with
  | nil => rfl
  | cons u us => obtain ⟨id, stmt, env⟩ := u; rfl

/-- A move retains its strongest proof. Ordered links imply equal runs for
every world, including worlds outside the host promises. -/
inductive MoveProof (promises : List HostPromise) (source candidate : Program) where
  | ordered (links : HoistedFunctionLink.OrderedLinks source candidate)
  | behavioral (strength : Strength) (holds : strength.Holds (HostPromise.Worlds promises) source candidate)
      (plan : Option (List Nat))

/-- Both probe links and the decision about their order survive layout
checking. Only standalone transfers start without a layout. -/
structure CheckedSchedule (ps : List HostPromise) (p q : Program) where
  pair : CheckedProbePair p q
  proof : MoveProof ps p q

/-- Specialize only a final layout. The checked pair fixes the linked
scopes for every world and display. A structural order proof alone does
not establish that the machine respects a changed scope. -/
def CheckedSchedule.ordered? {ps p q} (schedule : CheckedSchedule ps p q) :
    Option (PLift (OrderedMachine.Evidence p q)) :=
  match schedule.proof with
  | .ordered links => OrderedMachine.certify links schedule.pair.before schedule.pair.after
  | .behavioral .. => none

variable {ps : List HostPromise} {a b : Program} {allow : Bool}

def MoveProof.strength : MoveProof ps a b → Strength
  | .ordered _ => .allOutcomes
  | .behavioral level .. => level

theorem MoveProof.holds (proof : MoveProof ps a b) :
    proof.strength.Holds (HostPromise.Worlds ps) a b := by
  cases proof with
  | ordered links => exact fun w _ => links.equalRuns w
  | behavioral _ holds _ => exact holds

/-- Only a check that permits exchanges can return a weaker schedule result.
Both arms certify the entry's live export cells. -/
inductive Checked (promises : List HostPromise) (source candidate : Program) (allowInitializerSwap : Bool) where
  | ordered (links : HoistedFunctionLink.OrderedLinks source candidate)
  | exchanged (allowed : allowInitializerSwap = true) (result : ScheduleResult promises source candidate)
      (allOutcomesFailure : Option (Thunk AllOutcomesFailure))
      (plan : Option (List Nat))

def Checked.proof : Checked ps a b allow → MoveProof ps a b
  | .ordered links => .ordered links
  | .exchanged _ result _ plan => .behavioral result.strength result.holds plan

theorem Checked.ordered_strength (links : HoistedFunctionLink.OrderedLinks a b) :
    (Checked.ordered links : Checked ps a b allow).proof.strength = .allOutcomes := by
  simp [Checked.proof, MoveProof.strength]

def Checked.allOutcomesFailure : Checked ps a b allow → Option (Thunk AllOutcomesFailure)
  | .ordered _ => none
  | .exchanged _ _ failure _ => failure

theorem Checked.exports (checked : Checked ps a b allow) : SameExports a b := by
  cases checked with
  | ordered links => exact links.sameExports
  | exchanged _ result _ _ => exact result.exports

/-- A live entry cell read after synchronous startup. A throw leaves its
writes visible, and reading a still uninitialized export can itself throw. -/
@[expose]
def StartupRead (p : Program) {w : World} (display : Display) (fuel : Nat)
    (name : Name) (cell : Addr) (ending : Except Val Unit) (reading : Res w Val) : Prop :=
  (∃ cells, exports w p = some cells ∧ (name, cell) ∈ cells) ∧
    ∃ final, (match ending with
      | .ok () => runProgram w display fuel p = .ok () final
      | .error v => runProgram w display fuel p = .throw v final) ∧ readCell cell final = reading

/-- Exact exchanges as well as ordered moves preserve both the live cell
identity and the result of reading it after either ending. -/
theorem Checked.startupRead (checked : Checked ps a b allow) (exactRun : checked.proof.strength = .allOutcomes)
    {w : World} (admitted : HostPromise.Worlds ps w) (display : Display) (fuel : Nat)
    (name : Name) (cell : Addr) (ending : Except Val Unit) (reading : Res w Val) :
    StartupRead a display fuel name cell ending reading ↔ StartupRead b display fuel name cell ending reading := by
  have runs : Strength.Holds .allOutcomes (HostPromise.Worlds ps) a b := exactRun ▸ checked.proof.holds
  obtain ⟨left, right, source, target, perm⟩ := checked.exports w
  cases ending <;> simp [StartupRead, source, target, perm.mem_iff, runs w admitted display fuel]

theorem Checked.orderedLinks (checked : Checked ps a b false) : HoistedFunctionLink.OrderedLinks a b := by
  cases checked with
  | ordered links => exact links
  | exchanged allowed => contradiction

/-- Check that both actual links start with the same captured hoisted
functions and export cells. Once those are installed, only the non-inert
schedule needs to be compared. The initializer rule checks every adjacent
exchange against the actual linked prefix. -/
private def checkExactMove (promises : List HostPromise) {source candidate : Program} (pair : CheckedProbePair source candidate)
    (initial : Option (PLift (pair.before.ready = pair.after.ready)))
    (plan : Thunk (Option (List Nat)))
    (allowInitializerSwap : Bool) :
    Except ExactProjectedSwap.ExchangeRefusal (Checked promises source candidate allowInitializerSwap) := do
  let some ⟨ready⟩ := initial |
    throw ({ reason := "hoisted link states differ" } : ExactProjectedSwap.ExchangeRefusal)
  let a := unitsOf pair.before.linked
  let b := unitsOf pair.after.linked
  let first := a.filter fun u => !u.stmt.inert
  let second := b.filter fun u => !u.stmt.inert
  -- Equal IDs give the empty exchange script. Keep the capture proof that
  -- replay would otherwise specialize to equality of evaluator runs.
  let order : Sum (PLift (SameUnits first second)) (PLift (allowInitializerSwap = true ∧
      ∀ w, HostPromise.Worlds promises w → ∀ display n,
      runUnits n first (linkState w display pair.before.ready) =
        runUnits n second (linkState w display pair.before.ready))) ←
    if swap : allowInitializerSwap = true ∧ !(first.isEqv second fun u v => u.id == v.id) then
      let ⟨runs⟩ ← StableRead.check promises pair.before.ready first second plan.get
      pure (.inr ⟨swap.1, runs⟩)
    else
      let some ⟨same⟩ := sameUnits? first second | do
        -- With exchanges enabled, the pivot fallback diagnoses its own final
        -- comparison. A strict check stops here, on the executable units.
        let difference := if allowInitializerSwap then none else firstLinkedScheduleDifference first second
        let reason := "move changes executable source order or captures"
        throw ({ reason := (difference.map fun d => s!"{reason} ({d.reason})").getD reason
                 scheduleDifference := difference } : ExactProjectedSwap.ExchangeRefusal)
      pure (.inl ⟨same⟩)
  let .isTrue empty := (inferInstance : Decidable (a.isEmpty = b.isEmpty)) |
    throw ({ reason := "one linked schedule is empty" } : ExactProjectedSwap.ExchangeRefusal)
  let .isTrue root := (inferInstance : Decidable (pair.before.ready.region = 0)) |
    throw ({ reason := "hoisted linker did not leave the root allocation region" } : ExactProjectedSwap.ExchangeRefusal)
  if exports : exportsMatchFrom pair.before pair.after = true then
    have exported := pair.sameExports exports
    match order with
    | .inl ⟨same⟩ => return .ordered (.checked pair ready root empty same exported)
    | .inr ⟨allowed, runs⟩ =>
      return .exchanged allowed ⟨.allOutcomes, exported, by
        intro w hw display fuel
        let before := pair.before.forWorld w display
        let after := pair.after.forWorld w display
        have readyFor : before.ready = after.ready := congrArg (linkState w display) ready
        have rootFor : before.ready.region = 0 := root
        rw [run_after_link fuel before, run_after_link fuel after, ← readyFor]
        change runUnits fuel a before.ready = runUnits fuel b before.ready
        cases fuel with
        | zero => rw [runUnits_zero, runUnits_zero, empty]
        | succ fuel =>
          rw [HoistedFunctionLink.runUnits_filter_inert fuel a before.ready rootFor,
            HoistedFunctionLink.runUnits_filter_inert fuel b before.ready rootFor]
          exact runs w hw display (fuel + 1)⟩ none plan.get
  else
    throw ({ reason := "entry exports do not resolve to the same live cells" } : ExactProjectedSwap.ExchangeRefusal)

/-- The retained-request attempt has its own linked positions. Keep these
separate from the first failure used for request attribution and recovery. -/
structure RetainedFailure where
  reason : String
  scheduleFailure : Option ScheduleFailure
  implicated : Option (List Nat) := none
  planning : Bool := false
  importList : Bool := false

/-- A schedule refusal preserves the checker's diagnostic evidence for the CLI. -/
structure MoveRefusal where
  reason : String
  units : List Nat := []
  scheduleFailure : Option ScheduleFailure := none
  retainedFailure : Option RetainedFailure := none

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
    (pair : CheckedProbePair source candidate) (allowInitializerSwap := false)
    (incoming : Thunk (Option (IncomingRegions pair.before.ready)) :=
      Thunk.mk fun _ => IncomingRegions.prepare? pair.before.ready) :
    Except MoveRefusal (Checked promises source candidate allowInitializerSwap) := do
  let before := unitsOf pair.before.linked
  let after := unitsOf pair.after.linked
  -- Both checks compare the two linked heaps, whose closures carry their whole
  -- function bodies: compare them once.
  let initial := Thunk.mk fun _ => StateMatch.probe pair.before.ready pair.after.ready
  -- Do not plan exchanges for ordered moves. The exact proof, any
  -- diagnostic and the machine all use the same active-unit positions.
  let plan := Thunk.mk fun _ => ExactProjectedSwap.scriptFor
    (before.filter fun u => !u.stmt.inert) (after.filter fun u => !u.stmt.inert)
  match checkExactMove promises pair initial.get plan allowInitializerSwap with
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
    match checkLinkedSchedules promises pair.before pair.after {} (incoming := incoming)
        (initial := initial) with
    | .ok ⟨strength, exports, holds⟩ =>
      let allOutcomesFailure : Option (Thunk AllOutcomesFailure) := match strength with
        | .allOutcomes => none
        | .upToStop | .endings => some (Thunk.mk fun _ =>
          let locate := locateScheduleUnit source candidate before after
          { reason := exact
            namedUnits := refusal.units.eraseDups.map locate
            exchangeInventory := Thunk.mk fun _ => do
              guard (!refusal.units.isEmpty)
              let (checked, refusals) ← ExactProjectedSwap.diagnoseExchanges pair.before.ready
                (before.filter fun u => !u.stmt.inert) (← plan.get)
              let ids := refusals.toList.flatMap fun (earlier, later) => [earlier, later]
              return { checked, refusals, units := ids.eraseDups.map locate } })
      return .exchanged allowed ⟨strength, exports, holds⟩ allOutcomesFailure plan.get
    | .error pivot => throw (located refusal.units s!"{exact}; {pivot.reason}" pivot.reason exact
        (StructuralRefusal.reasonCode pivot) (StructuralRefusal.regionWitness? pivot)
        (StructuralRefusal.linkedScheduleDifference? pivot))

/-- A capture crossing a possible write cannot use the startup identity as
evidence. Other proofs of the same schedules remain available, e.g. when the
crossed unit only initializes a fresh object. Keep independent deployment
contracts (such as absence of an own prototype key). -/
def checkMoveNaming (promises : List HostPromise) {source candidate : Program}
    (pair : CheckedProbePair source candidate) (allowInitializerSwap := false)
    (incoming : Thunk (Option (IncomingRegions pair.before.ready)) :=
      Thunk.mk fun _ => IncomingRegions.prepare? pair.before.ready) :
    Except MoveRefusal (Checked promises source candidate allowInitializerSwap) := do
  let before := unitsOf pair.before.linked
  let after := unitsOf pair.after.linked
  let some id := captureConflict? before after |
    return ← checkUnder promises pair allowInitializerSwap incoming
  let keep := fun (p : HostPromise) => !(p matches .observations .. | .intrinsic .. | .unreplacedBinding ..)
  let checked ← (checkUnder (promises.filter keep) pair allowInitializerSwap incoming).mapError fun refusal =>
    { refusal with reason := s!"cannot justify the Object.defineProperty capture across unit {id} without stable host reads: {refusal.reason}" }
  match checked with
  | .ordered links => return .ordered links
  | .exchanged allowed result failure plan =>
    return .exchanged allowed ⟨result.strength, result.exports,
      result.holds.mono (fun _ hw p hp => hw p (List.mem_filter.mp hp).1)⟩ failure plan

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
