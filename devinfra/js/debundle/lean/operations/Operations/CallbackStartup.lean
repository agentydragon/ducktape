module

public import Operations.DisplayDerived
public import Operations.GraphTrace
public import Lean.Data.Json

@[expose] public section

namespace EsmSplit.Approaches.Operations.CallbackStartup

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink DisplayMove

/-- One synchronous registration. The named export must be the exact
argument. The host catches only the pending read of the specified lexical. -/
structure Spec where
  binding : String
  callback : String
  late : String
  first : Bool
  deriving Lean.ToJson

/-- The legacy four-field contract catches the exact TDZ error. The only
alternative propagates that error and cannot certify normal startup. -/
structure Config where
  spec : Spec
  propagate : Bool

instance : Lean.ToJson Config where
  toJson c := if c.propagate then (Lean.toJson c.spec).setObjVal! "propagate" (.bool true)
    else Lean.toJson c.spec

def parse (json : Lean.Json) : Except String Config := do
  for (key, _) in (← json.getObj?).toList do
    unless ["binding", "callback", "late", "first", "propagate"].contains key do
      throw s!"unknown callback registration field {key}"
  let name (key : String) : Except String String := do
    let value ← json.getObjValAs? String key
    if value.isEmpty then throw s!"empty callback registration field {key}"
    return value
  let propagate ← match json.getObjVal? "propagate" with
    | .ok flag => flag.getBool?
    | .error _ => pure false
  return ⟨⟨← name "binding", ← name "callback", ← name "late", ← json.getObjValAs? Bool "first"⟩, propagate⟩

inductive Phase where
  | initial
  | resolved
  | calling
  | completed
  | propagated
  | failed
  deriving DecidableEq

/-- The private identity is separate from the ambient spelling. It cannot
be selected by a different global lookup or a property read. -/
def identity := "callback registration"

def lookup (spec : Spec) : HostRef → Phase → Option (HostValue × Phase)
  | .binding name, .initial =>
    if name = spec.binding then some (.identity identity, .resolved) else none
  | _, _ => none

def reject : Request × Phase := (.unknown "unexpected callback registration interaction", .failed)

def dispatch (spec : Spec) : Told → Phase → Request × Phase
  | .host id (.prim .undef) [.handle 0] false, .resolved =>
    if id = identity then (.call (.handle 0) (.prim .undef) [.prim (.bool spec.first)], .calling)
    else reject
  | .threw (.error .reference msg), .calling =>
    if msg = DisplayWriter.diagnostic spec.late then (.done (.prim .undef), .completed) else reject
  | _, _ => reject

/-- Only a checked TDZ report can become a propagated exception. -/
def propagateThrow (spec : Spec) (msg : Told) (phase : Phase) : Request × Phase :=
  match dispatch spec msg phase with
  | (.done (.prim .undef), .completed) =>
    (.throw (.error .reference (DisplayWriter.diagnostic spec.late)), .propagated)
  | other => other

def world (spec : Spec) (propagate : Bool := false) : World where
  σ := Phase
  init := .initial
  hostRef := lookup spec
  talk := if propagate then propagateThrow spec else dispatch spec
  step := fun _ _ _ _ => (.unknown "unexpected primitive host call", .failed)

theorem lookupOnly (spec : Spec) (ref : HostRef) (phase : Phase) (answer : HostValue × Phase)
    (found : lookup spec ref phase = some answer) :
    ref = .binding spec.binding ∧ phase = .initial ∧ answer = (.identity identity, .resolved) := by
  unfold lookup at found
  split at found
  · split at found
    · next eq => cases found; exact ⟨by rw [eq], rfl, rfl⟩
    · contradiction
  · contradiction

/-- Every other message, including a second registration or an unsolicited
reply, is an unknown. There is no default successful return. -/
theorem dispatchOnly (spec : Spec) (msg : Told) (phase : Phase) :
    dispatch spec msg phase = reject ∨
    (phase = .resolved ∧ msg = .host identity (.prim .undef) [.handle 0] false ∧
      dispatch spec msg phase = (.call (.handle 0) (.prim .undef) [.prim (.bool spec.first)], .calling)) ∨
    (phase = .calling ∧ msg = .threw (.error .reference (DisplayWriter.diagnostic spec.late)) ∧
      dispatch spec msg phase = (.done (.prim .undef), .completed)) := by
  unfold dispatch
  split
  · split
    · next eq => exact .inr (.inl ⟨rfl, by rw [eq], rfl⟩)
    · exact .inl rfl
  · split
    · next eq => exact .inr (.inr ⟨rfl, by rw [eq], rfl⟩)
    · exact .inl rfl
  · exact .inl rfl

variable {state : GraphState} {spec : Spec}

/-- Match by linked address, including when the export is an alias.
A different writer may have exactly the same body and observable effects. -/
structure Validated (state : GraphState) (spec : Spec) where
  evidence : Evidence state
  binding : evidence.site.host = spec.binding
  argument : evidence.checked.names.lookup spec.callback = some evidence.checked.fnCell
  expected : evidence.late = spec.late
  external : modeledRealmAddr? (.host identity) = none
  route : hostFallback (evidence.site.atHost (world spec) [] Phase.resolved) identity evidence.checked.fn

def validate (state : GraphState) (spec : Spec) : Except String (Validated state spec) := do
  let e ← DisplayMove.derive state
  let ⟨binding⟩ ← verify (e.site.host = spec.binding) "unexpected registration host"
  let ⟨argument⟩ ← verify (e.checked.names.lookup spec.callback = some e.checked.fnCell)
    "registration argument is not the configured export"
  let ⟨expected⟩ ← verify (e.late = spec.late) "unexpected callback result binding"
  let ⟨external⟩ ← verify (modeledRealmAddr? (.host identity) = none) "registration identity is intrinsic"
  let ⟨route⟩ ← verify (hostFallback (e.site.atHost (world spec) [] Phase.resolved) identity e.checked.fn = true)
    "registration bypasses host dispatch"
  return ⟨e, binding, argument, expected, external, route⟩

def Validated.delivery (v : Validated state spec) :
    Delivery v.evidence.site (world spec) [.prim (.bool spec.first)] where
  handle := identity
  registered := Phase.resolved
  calling := Phase.calling
  returned := Phase.completed
  lookup := by simp [world, lookup, v.binding]
  external := v.external
  ask := by simp [world, dispatch]
  opaqueReply := rfl
  onThrow := by simp [world, dispatch, v.expected]

/-- Both actual runs consume the registration, catching the first write's
TDZ throw. The second delivery uses the resulting state and handle. -/
theorem Validated.completed (v : Validated state spec) (n : Nat) :
    let e := v.evidence
    let d : Display := [(e.checked.scalar, e.checked.printed)]
    let final := e.derived.done v.delivery
    runProgram (world spec) [] (n + 8 + 2) state.installed = .ok () (final []) ∧
    runProgram (world spec) d (n + 8 + 2) state.layout.installed = .ok () (final d) ∧
    (final []).world.state = Phase.completed ∧ (final d).world.state = Phase.completed ∧
    e.derived.Observations v.delivery [] n ∧ e.derived.Observations v.delivery d n := by
  intro e d final
  have ne : e.checked.key ≠ e.checked.scalar :=
    fun eq => e.checked.distinct (congrArg DisplayKey.spelling eq)
  have stable : d.render e.checked.key = e.checked.key.spelling := by
    simp [Display.render, d, List.lookup, beq_eq_false_iff_ne.mpr ne]
  have runs (display : Display) :=
    (e.site.start (world spec) display (n + 8)).trans (e.derived.resume v.delivery display v.route n)
  have layout := state.orderedLinks e.checked.ordered
  exact ⟨runs [], (layout.equalRuns (world spec) d _).symm.trans (runs d), rfl, rfl,
    e.derived.observe v.delivery [] rfl n, e.derived.observe v.delivery d stable n⟩

def Validated.propagating (v : Validated state spec) :
    Delivery v.evidence.site (world spec true) [.prim (.bool spec.first)] true where
  handle := identity
  registered := Phase.resolved
  calling := Phase.calling
  returned := Phase.propagated
  lookup := by simp [world, lookup, v.binding]
  external := v.external
  ask := by simp [world, propagateThrow, dispatch]
  opaqueReply := rfl
  onThrow := by simp [world, propagateThrow, dispatch, v.expected]

/-- Propagation ends both schedules before the snapshot declaration. The
first write survives even though the import will reject. -/
theorem Validated.uncaught (v : Validated state spec) (n : Nat) :
    let e := v.evidence
    let d : Display := [(e.checked.scalar, e.checked.printed)]
    let final := fun display => RetainedCallback.withHostState
      (e.derived.thrown v.propagating display) Phase.propagated
    let err := Val.error .reference (DisplayWriter.diagnostic spec.late)
    runProgram (world spec true) [] (n + 8 + 2) state.installed = .throw err (final []) ∧
    runProgram (world spec true) d (n + 8 + 2) state.layout.installed = .throw err (final d) ∧
    ∀ display, (final display).cellAt e.checked.cell = some ⟨some (.bool spec.first), true⟩ ∧
      (final display).cellAt e.snapshot.delayed = some ⟨none, true⟩ := by
  intro e d final err
  have runs (display : Display) : runProgram (world spec true) display (n + 8 + 2) state.installed =
      .throw err (final display) := by
    have route : hostFallback (e.site.atHost (world spec true) display v.propagating.registered)
        v.propagating.handle e.checked.fn := v.route
    have stopped := v.propagating.conversationAfter display (n + 1) (e.derived.thrown v.propagating display)
      rfl (e.derived.early v.propagating display n)
    rw [e.site.start, v.propagating.atCall display route (n + 1), M.bind_apply, stopped]
    simp only [↓reduceIte, v.expected]
    rfl
  have layout := state.orderedLinks e.checked.ordered
  refine ⟨runs [], (layout.equalRuns (world spec true) d _).symm.trans (runs d), ?_⟩
  intro display
  obtain ⟨live, kept⟩ := survives (s := e.site.entered (world spec true) display Phase.calling)
    e.derived.active e.checked.live spec.first
  exact ⟨live, kept _ _ e.snapshot.separate e.snapshot.uninitialized⟩

/-- Both policies are validated against the same program. A validated
propagating host witnesses a throw, never a normal startup certificate. -/
structure CheckedHost (program : Program) where
  config : Config
  consumed : ∀ n, ∃ final : State (world config.spec config.propagate),
    if config.propagate then
      runProgram (world config.spec config.propagate) [] (n + 8 + 2) program =
        .throw (.error .reference (DisplayWriter.diagnostic config.spec.late)) final ∧
      final.world.state = Phase.propagated
    else
      runProgram (world config.spec config.propagate) [] (n + 8 + 2) program = .ok () final ∧
      final.world.state = Phase.completed

def Validated.host (config : Config) (v : Validated state config.spec) : CheckedHost state.installed :=
  ⟨config, by
    intro n
    obtain ⟨spec, flag⟩ := config
    cases flag
    · exact ⟨_, (v.completed n).1, (v.completed n).2.2.1⟩
    · exact ⟨_, (v.uncaught n).1, rfl⟩⟩

/-- Resolve the configured export, not just the name inferred by the
graph scan. Before initialization the registered object throws; after
startup handle zero still resolves to that export and returns the snapshot. -/
theorem Validated.reentry (v : Validated state spec) (n : Nat) (second : Bool) :
    let e := v.evidence
    let d : Display := [(e.checked.scalar, e.checked.printed)]
    let s := e.derived.done v.delivery d
    let thrown := e.derived.thrown v.delivery d
    e.site.host = spec.binding ∧
    e.checked.names.lookup spec.callback = some e.checked.fnCell ∧
    e.site.env.vars.lookup e.site.arg = some e.checked.fnCell ∧
    (attempt (request (n + 6) spec.first) >>= toldOf) (e.site.entered (world spec) d Phase.calling) =
      .ok (.threw (.error .reference (DisplayWriter.diagnostic spec.late))) thrown ∧
    readCell e.checked.cell thrown = .ok (.bool spec.first) thrown ∧
    runProgram (world spec) d (n + 8 + 2) state.layout.installed = .ok () s ∧
    fromW (.handle 0) s = .ok (.obj e.checked.fn) s ∧
    readCell e.checked.fnCell s = .ok (.obj e.checked.fn) s ∧
    readCell e.checked.cell s = .ok (.bool spec.first) s ∧
    ∃ after, request (n + 6) second s = .ok (.value (.prim (.bool spec.first))) after ∧
      readCell e.checked.cell after = .ok (.bool second) after ∧
      after.cellAt e.snapshot.delayed = some ⟨some (.bool spec.first), true⟩ := by
  intro e d s thrown
  obtain ⟨_, run, _, _, _, early, live, again⟩ := v.completed n
  obtain ⟨held, saved, before, after, call, written, _, snap⟩ := again second Phase.completed
  have message := congrArg (fun name =>
    Res.ok (Told.threw (.error .reference (DisplayWriter.diagnostic name))) thrown) v.expected
  exact ⟨v.binding, v.argument, e.site.target, early.trans message, live, run, held, saved, before,
    after, call, written, snap⟩

/-- Continue from the exact startup result. A propagated TDZ error
leaves no opportunity to invoke the retained closure again. -/
def following {w : World} (startup : Res w Unit) (fuel : Nat) (bits : List Bool) : Res w (List Told) :=
  match startup with
  | .ok () s => deliver fuel bits s
  | .throw reason s => .throw reason s
  | .unknown reason s => .unknown reason s
  | .fuel => .fuel
  | .violated promise => .violated promise

/-- Empty continuation keeps the first write. Each subsequent call
replaces it; the returned snapshot is unchanged. -/
def Validated.Run (v : Validated state spec) (p : Program) (d : Display) (n : Nat)
    (bits : List Bool) : Prop :=
  let e := v.evidence
  let s := e.derived.done v.delivery d
  let startup := runProgram (world spec) d (n + 8 + 2) p
  startup = .ok () s ∧ Ready e.snapshot s spec.first spec.first ∧
  ∃ final, following startup (n + 6) bits =
      .ok (bits.map fun _ => Told.value (.prim (.bool spec.first))) final ∧
    Steps e.snapshot spec.first n bits s final ∧
    Ready e.snapshot final spec.first (bits.foldl (fun _ bit => bit) spec.first)

theorem Validated.sequence (v : Validated state spec) (n : Nat) (bits : List Bool) :
    let d : Display := [(v.evidence.checked.scalar, v.evidence.checked.printed)]
    d.render v.evidence.checked.scalar ≠ Display.render [] v.evidence.checked.scalar ∧
    v.Run state.installed [] n bits ∧ v.Run state.layout.installed d n bits := by
  intro d
  let e := v.evidence
  have ne : v.evidence.checked.key ≠ v.evidence.checked.scalar :=
    fun eq => v.evidence.checked.distinct (congrArg DisplayKey.spelling eq)
  have stable : d.render v.evidence.checked.key = v.evidence.checked.key.spelling := by
    simp [Display.render, d, List.lookup, beq_eq_false_iff_ne.mpr ne]
  have run (p : Program) (display : Display)
      (same : display.render e.checked.key = e.checked.key.spelling)
      (start : runProgram (world spec) display (n + 8 + 2) p =
        .ok () (e.derived.done v.delivery display)) : v.Run p display n bits := by
    have ready : Ready e.snapshot (e.derived.done v.delivery display) spec.first spec.first :=
      e.derived.ready v.delivery display same Phase.completed
    refine ⟨start, ready, ?_⟩
    rw [start]
    exact e.derived.sequence ready bits n
  obtain ⟨source, output, _⟩ := v.completed n
  refine ⟨?_, run _ [] rfl source, run _ d stable output⟩
  simpa [Display.render, d] using v.evidence.checked.changed

/-- The observable prefix ends at the real failing call. Its final state
differs from the last successful state only by the string parameter. -/
def Validated.Abrupt (v : Validated state spec) (p : Program) (d : Display) (n : Nat)
    (prior : List Bool) (reason : JSString) (later : List Primitive) : Prop :=
  let e := v.evidence
  let s := e.derived.done v.delivery d
  let current := prior.foldl (fun _ bit => bit) spec.first
  runProgram (world spec) d (n + 8 + 2) p = .ok () s ∧
  ∃ before, record (n + 6) e.checked.cell prior s =
      .ok (prior.map fun bit => (spec.first, bit)) before ∧
    ∃ ready : Ready e.snapshot before spec.first current,
      let final := frameValue before (getElem before.cells before.region ready.valid) (.str reason)
      (attempt (issue (n + 6) (.str reason)) >>= toldOf) before =
        .ok (.threw (.prim (.str reason))) final ∧
      deliverValues (n + 6) (prior.map Primitive.bool ++ .str reason :: later) s =
        .throw (.str reason) final ∧
      Ready e.snapshot final spec.first current

theorem Validated.abrupt (v : Validated state spec) (guard : v.evidence.checked.guarded = true)
    (n : Nat) (prior : List Bool) (reason : JSString) (later : List Primitive) :
    let d : Display := [(v.evidence.checked.scalar, v.evidence.checked.printed)]
    v.Abrupt state.installed [] n prior reason later ∧
    v.Abrupt state.layout.installed d n prior reason later := by
  intro d
  have stop (p : Program) (display : Display) (run : v.Run p display n prior) :
      v.Abrupt p display n prior reason later := by
    obtain ⟨start, _, before, prefixRun, steps, ready⟩ := run
    rw [start] at prefixRun
    obtain ⟨failed, pending, kept⟩ := ready.failure guard reason n
    exact ⟨start, before, steps.recorded, ready, pending,
      deliver_stops (prior := prior.map Primitive.bool) prefixRun failed later, kept⟩
  obtain ⟨_, source, output⟩ := v.sequence n prior
  exact ⟨stop _ [] source, stop _ d output⟩

/-- Equal measured traces force equal argument lists, even when their
last writes and all of their return values agree. -/
theorem Validated.sameArguments (v : Validated state spec) (n : Nat) (left right : List Bool)
    {a b : State (world spec)} {observed : List (Bool × Bool)}
    (source : record (n + 6) v.evidence.checked.cell left
      (v.evidence.derived.done v.delivery []) = .ok observed a)
    (output : record (n + 6) v.evidence.checked.cell right
      (v.evidence.derived.done v.delivery [(v.evidence.checked.scalar, v.evidence.checked.printed)]) =
        .ok observed b) : left = right := by
  obtain ⟨_, _, _, _, ls, _⟩ := (v.sequence n left).2.1
  obtain ⟨_, _, _, _, rs, _⟩ := (v.sequence n right).2.2
  have l := (ls.recorded.symm.trans source)
  have r := (rs.recorded.symm.trans output)
  have eq := (Res.ok.inj l).1.trans (Res.ok.inj r).1.symm
  simpa [List.map_map, Function.comp_def] using congrArg (List.map Prod.snd) eq

theorem Validated.lastWrite (v : Validated state spec) (n : Nat)
    (prior : List Bool) (bit : Bool) (p : Program) (d : Display)
    (run : v.Run p d n (prior ++ [bit])) :
    ∃ replies final, following (runProgram (world spec) d (n + 8 + 2) p) (n + 6) (prior ++ [bit]) =
        .ok replies final ∧
      readCell v.evidence.checked.cell final = .ok (.bool bit) final := by
  obtain ⟨_, _, final, result, _, ready⟩ := run
  refine ⟨_, final, result, ?_⟩
  have live := ready.live
  simp only [List.foldl_append, List.foldl_cons, List.foldl_nil] at live
  simp only [readCell, M.bind_apply, getState, live]
  rfl

/-- The exact exceptional store still contains every earlier binding
except the one deliberately overwritten. No later write can run. -/
theorem Validated.stops (v : Validated state spec) (n : Nat) (bits : List Bool) :
    let e := v.evidence
    let d : Display := [(e.checked.scalar, e.checked.printed)]
    let stopped := fun display => RetainedCallback.withHostState
      (e.derived.thrown v.propagating display) Phase.propagated
    let err := Val.error .reference (DisplayWriter.diagnostic spec.late)
    following (runProgram (world spec true) [] (n + 8 + 2) state.installed) (n + 6) bits =
      .throw err (stopped []) ∧
    following (runProgram (world spec true) d (n + 8 + 2) state.layout.installed) (n + 6) bits =
      .throw err (stopped d) ∧
    ∀ display, (stopped display).cellAt e.checked.cell = some ⟨some (.bool spec.first), true⟩ ∧
      ∀ a b, a ≠ e.checked.cell → e.checked.ready.cellAt a = some b →
        (stopped display).cellAt a = some b := by
  intro e d stopped err
  obtain ⟨source, output, kept⟩ := v.uncaught n
  refine ⟨by rw [source]; rfl, by rw [output]; rfl, ?_⟩
  intro display
  exact ⟨(kept display).1, (survives (s := e.site.entered (world spec true) display Phase.calling)
    e.derived.active e.checked.live spec.first).2⟩

/-- The namespace and live observations use the same reinstalled program.
The retained object is the configured alias, even if the graph scan found
a different public name for that cell. -/
def Validated.Observed (v : Validated state spec) (p : Program) (d : Display)
    (n : Nat) (bits : List Bool) : Prop :=
  let e := v.evidence
  let c := e.checked
  let s := e.derived.done v.delivery d
  (∃ names, DisplayMove.Published p (world spec) d names ∧
    (spec.callback, c.fnCell) ∈ names ∧ (e.valueName, c.cell) ∈ names) ∧
  runProgram (world spec) d (n + 8 + 2) p = .ok () s ∧
  ∃ final, deliver (n + 6) bits s =
      .ok (bits.map fun _ => Told.value (.prim (.bool spec.first))) final ∧
    record (n + 6) c.cell bits s = .ok (bits.map fun bit => (spec.first, bit)) final ∧
    fromW (.handle 0) final = .ok (.obj c.fn) final ∧
    readCell c.fnCell final = .ok (.obj c.fn) final ∧
    readCell c.cell final = .ok (.bool (bits.foldl (fun _ bit => bit) spec.first)) final ∧
    readCell e.snapshot.delayed final = .ok (.bool spec.first) final

/-- The post-startup result is conditional on a finite input list, independent
of the CLI's certificate of normal startup. -/
def Validated.Output (v : Validated state spec) (actual : Except String Program) : Prop :=
  ∀ candidate, (actual >>= (LinkedInput.installTemplates · state.templates)) = .ok candidate →
    let d : Display := [(v.evidence.checked.scalar, v.evidence.checked.printed)]
    ∀ n bits, v.Observed candidate d n bits ∧
      (v.evidence.checked.guarded = true → ∀ reason later, v.Abrupt candidate d n bits reason later)

theorem Validated.readback (v : Validated state spec) {actual : Except String Program}
    (read : state.Readback false actual) : v.Output actual := by
  intro candidate installed
  rw [Except.ok.inj (installed.symm.trans read.installed)]
  intro d n bits
  refine ⟨?_, fun guard reason later => (v.abrupt guard n bits reason later).2⟩
  obtain ⟨start, _, final, run, steps, ready⟩ := (v.sequence n bits).2.2
  rw [start] at run
  refine ⟨?_, start, final, run, steps.recorded, ?_, ?_, ?_, ?_⟩
  · have links := state.orderedLinks v.evidence.checked.ordered
    obtain ⟨names, output, src, dest, perm⟩ := links.sameExports (world spec)
    rw [exports, link_from_probe v.evidence.checked.link (world spec) [], readExports,
      v.evidence.checked.resolved] at src
    cases src
    obtain ⟨pair, _⟩ := links
    exact ⟨output, published_of_exports pair.after d dest, perm.mem_iff.mp (lookup_mem v.argument),
      perm.mem_iff.mp v.evidence.checked.exported⟩
  · simp [fromW, ready.held]
  · simp only [readCell, M.bind_apply, getState, ready.saved]; rfl
  · simp only [readCell, M.bind_apply, getState, ready.live]; rfl
  · simp only [readCell, M.bind_apply, getState, ready.snapshot]; rfl

end EsmSplit.Approaches.Operations.CallbackStartup

end
