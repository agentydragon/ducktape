module

public import Operations.DisplayDerived
public import Operations.GraphTrace
public import Operations.MachineCheckpoint
public import Operations.MachineSites
public import Operations.SharedPrefix
public import EsmSplit.CoreJS.ExternalCall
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

section
open CoreJS.Machine DisplayWriter
variable {w : World}

/-- A checked prefix contains only hoisted declarations and Boolean lexical
initializers. Each statement gets the same budget, regardless of prefix length. -/
theorem prefixRun {us : List LinkedUnit} {s t : State World.probe}
    (checked : initializeCells us s = some t) (w : World) (d : Display) (n : Nat) :
    Machine.runUnits (n + 5) us (linkState w d s) = .ok () (linkState w d t) :=
  initializeCells_machine checked w d n

/-- EvaluateCall (#sec-evaluatecall) for the registration expression statement:
resolve the global, then read the argument in the resulting state. Only a
normal return is discarded. -/
theorem registrationStmt (env : Env) (host arg : Name) (n : Nat) :
    (Machine.execStmt (n + 15) env (.expr (.call (.prim (.globalRef host) []) [.var arg])) : M w Flow) =
      (do let fn ← readObservedRef (.binding host)
          let value ← readVar env arg
          let _ ← Machine.call (n + 3) fn .undef [value]
          pure .normal) := by
  funext s
  let frames := [Frame.exprStmt]
  change ((Next.over (.callCallee env [.var arg] :: frames) <$>
    guarded (do give (.val (← readObservedRef (.binding host))))) >>=
    Machine.run (n + 10) >>= Ret.flow?) s = _
  cases lookup : readObservedRef (.binding host) s with
  | ok fn t =>
    simp only [M.bind_apply, MachineSites.read_ok lookup, lookup]
    change ((Next.over (.argHead env false [] :: .callArgs fn .undef :: frames) <$>
      guarded (do give (.val (← readVar env arg)))) >>= Machine.run (n + 7) >>= Ret.flow?) t = _
    cases read : readVar env arg t with
    | ok value u =>
      simp only [M.bind_apply, MachineSites.read_ok read]
      let m := Machine.call (W := w) (n + 3) fn .undef [value]
      change ((Next.over frames <$> guarded (do give (.val (← m)))) >>=
        Machine.run (n + 3) >>= Ret.flow?) u = (m >>= fun _ => pure .normal) u
      simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply]
      cases m u <;> rfl
    | _ => simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, read] <;> rfl
  | _ => simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, lookup] <;> rfl

variable {first propagate : Bool} {tail : List LinkedUnit} {e : Evidence state tail}

/-- Spend twelve ticks reaching dispatch and one entering the conversation.
One more reaches the callback with the delivery bound. -/
def startupFuel (n : Nat) := deliveryFuel n + 14

/-- Hand the checked object to the host, whether the handle is fresh
or already retained. The host sees the state left by resolving the callee. -/
theorem dispatchStmt {s t u : State w} {env : Env} {host arg : Name}
    {handle : String} {fn : Addr} {slot : Nat}
    (lookup : readObservedRef (.binding host) s = .ok (.host handle) t)
    (read : readVar env arg t = .ok (.obj fn) t)
    (route : hostFallback t handle fn)
    (hand : toW (.obj fn) t = .ok (.handle slot) u) (n : Nat) :
    Machine.execStmt (startupFuel n) env (.expr (.call (.prim (.globalRef host) []) [.var arg])) s =
      (Machine.converse (deliveryFuel n + 1) hostCode [] (.host handle (.prim .undef) [.handle slot] false)
        >>= fun _ => pure .normal) u := by
  have dispatched : Machine.call (n + 29) (.host handle) .undef [.obj fn] t =
      Machine.converse (deliveryFuel n + 1) hostCode [] (.host handle (.prim .undef) [.handle slot] false)
        u := by
    rw [ExternalCall.machine route]
    simp only [show (toW .undef : M w WVal) = pure (.prim .undef) from rfl,
      List.mapM_cons, List.mapM_nil, bind_assoc, pure_bind]
    erw [M.bind_apply, hand]
    rfl
  erw [registrationStmt env host arg (n + 26)]
  simp only [M.bind_apply, lookup, read, dispatched]

variable {valueName callback late : Name} {k : Nat} {param : Option Name}
  {c : DisplayMove.Checked state valueName callback (.tdz late) (some k) param} {r : Registration c}

/-- EvaluateCall (#sec-evaluatecall) on the checked link, immediately
before the job checkpoint. Only a normal reply reaches the suffix. -/
theorem _root_.EsmSplit.Approaches.Operations.DisplayMove.Delivery.atCall {inputs : List WVal}
    (h : Delivery r w inputs propagate) (d : Display)
    (route : hostFallback (r.atHost w d h.registered) h.handle c.fn) (n : Nat) :
    beforeJobs w d (startupFuel n) state.installed =
      ((Machine.converse (deliveryFuel n + 1) hostCode [] (.host h.handle (.prim .undef) [.handle 0] false)
        >>= fun _ => do
          modifyState fun t => {t with region := 0}
          Machine.runUnits (startupFuel n) r.rest) (r.entered w d h.registered)) := by
  let t := r.atHost w d h.registered
  have saved : t.cellAt c.fnCell = some ⟨some (.obj c.fn), c.mutable⟩ := c.saved
  have read : readVar r.env r.arg t = .ok (.obj c.fn) t := by
    simp only [readVar, r.target, M.bind_apply, getState, saved]
    rfl
  have hand : toW (.obj c.fn) t = .ok (.handle 0) (r.entered w d h.registered) := by
    have fresh : (r.atHost w d h.registered).world.handed = #[] := c.fresh
    simp [toW, t, fresh, Registration.entered]
    rfl
  have pre := prefixRun c.startup w d (n + 36)
  unfold through at pre
  simp only [beforeJobs, M.bind_apply, link_from_probe c.link w d]
  rw [← List.take_append_drop k (unitsOf c.link.linked), r.suffix, MachineExchange.append]
  simp only [M.bind_apply]
  erw [pre]
  rw [Machine.runUnits]
  have call := dispatchStmt (h.lookupHost d) read route hand n
  simp only [CoreJS.inRegion, M.bind_apply, modifyState]
  erw [call]
  simp only [M.bind_apply]
  cases Machine.converse (deliveryFuel n + 1) hostCode [] (.host h.handle (.prim .undef) [.handle 0] false)
    (r.entered w d h.registered) <;> rfl

/-- The actual initializer runs in its own region and copies the surviving
store. A second delivery must read through the separate late capture. -/
theorem _root_.EsmSplit.Approaches.Operations.DisplayMove.LateCopy.continueWith
    (copy : LateCopy r tail) (s : State w) (bit : Bool)
    (live : s.cellAt c.cell = some ⟨some (.bool bit), true⟩) (n : Nat) :
    Machine.runUnits (n + 8) r.rest s =
      Machine.runUnits (n + 8) tail {s.assign copy.delayed (.bool bit) with region := 0} := by
  let inner := {s with region := copy.id + 1}
  have read : readVar copy.env copy.source inner = .ok (.bool bit) inner := by
    have here : inner.cellAt c.cell = some ⟨some (.bool bit), true⟩ := live
    simp only [readVar, copy.fromLive, M.bind_apply, getState, here]
    rfl
  unfold inner at read
  rw [copy.rest, Machine.runUnits]
  simp only [CoreJS.inRegion, M.bind_apply, modifyState]
  erw [SharedPrefix.aliasInitializer read .let_ copy.localName n]
  simp only [initVar, copy.intoLate, M.bind_apply]
  rfl

/-- After a caught reply the lexical copy precedes the entire tail.
A propagated exception skips the copy, the tail and the checkpoint. -/
theorem machineStartup (h : Delivery e.site w [.prim (.bool first)] propagate)
    (d : Display) (route : hostFallback (e.site.atHost w d h.registered) h.handle e.checked.fn)
    (n : Nat) :
    let returned := RetainedCallback.withHostState (e.derived.thrown h d) h.returned
    Machine.runProgram w d (startupFuel n) state.installed =
      if propagate then .throw (.error .reference (diagnostic e.late)) returned
      else (Machine.runUnits (startupFuel n) tail >>= fun _ => drainJobs (startupFuel n) (startupFuel n))
        {(returned.assign e.snapshot.delayed (.bool first)) with region := 0} := by
  intro returned
  rw [MachineCheckpoint.finish, h.atCall d route n]
  simp only [M.bind_apply, e.derived.conversation h d n]
  cases propagate
  · simp only [Bool.false_eq_true, ↓reduceIte, modifyState]
    erw [e.snapshot.continueWith {returned with region := 0} first (e.derived.retained h d).1 (n + 33)]
    rfl
  · rfl

end

/-- The checker admits hoisted declarations, Boolean initializers, the
lexical copy and direct host calls. Transferring these statements requires
agreement only on their free bindings, not equality of whole scopes. -/
def Stable (stmt : CoreJS.Stmt) : Prop :=
  ∀ {a b : Env}, Agree stmt.free a b → ∀ (w : World) (n : Nat),
    (Machine.execStmt (startupFuel n) a stmt : M w Flow) =
      Machine.execStmt (startupFuel n) b stmt

theorem stableCall (host arg : Name) :
    Stable (.expr (.call (.prim (.globalRef host) []) [.var arg])) := by
  intro a b agree w n
  have eq := agree.vars arg (by simp [Stmt.free, Expr.free, freeExprs])
  erw [registrationStmt a host arg (n + 26),
    registrationStmt b host arg (n + 26), readVar_agree eq]

open DisplayWriter in
private theorem stablePrefix {us : List LinkedUnit} {s t : State World.probe}
    (checked : initializeCells us s = some t) : ∀ u ∈ us, Stable u.stmt := by
  induction us generalizing s with
  | nil => simp
  | cons u rest ih =>
    obtain ⟨id, stmt, env⟩ := u
    unfold initializeCells at checked
    split at checked
    · simp only [List.forall_mem_cons]
      exact ⟨by intro a b agree w n; rfl, ih checked⟩
    · split at checked
      · simp only [List.forall_mem_cons]
        refine ⟨?_, ih checked⟩
        intro a b agree w n
        exact MachineScope.statement agree rfl (n + 39)
      · contradiction
    · contradiction

theorem copyLayoutRun {tail : List LinkedUnit} {valueName callback late : Name} {k : Nat}
    {param : Option Name} {c : DisplayMove.Checked state valueName callback (.tdz late) (some k) param}
    {r : Registration c} (copy : LateCopy r tail)
    (suffix : ∀ u ∈ tail, Stable u.stmt) (w : World) (d : Display) (n : Nat) :
    Machine.runProgram w d (startupFuel n) state.installed =
      Machine.runProgram w d (startupFuel n) state.layout.installed := by
  have stable : ∀ u ∈ unitsOf c.link.linked, Stable u.stmt := by
    rw [← List.take_append_drop k (unitsOf c.link.linked), r.suffix, copy.rest]
    simp only [List.forall_mem_append, List.forall_mem_cons]
    refine ⟨stablePrefix c.startup, stableCall _ _, ?_, suffix⟩
    intro a b agree w n
    exact MachineScope.statement agree rfl (n + 39)
  obtain ⟨pair, ready, root, _, same, _⟩ := state.orderedLinks c.ordered
  rw [OrderedMachine.unique c.link pair.before] at stable
  apply Machine.Suspending.run_eq_of_units (pair.before.forWorld w d) (pair.after.forWorld w d)
  change Machine.runUnits (n + 41) (unitsOf pair.before.linked) (linkState w d pair.before.ready) =
    Machine.runUnits (n + 41) (unitsOf pair.after.linked) (linkState w d pair.after.ready)
  rw [← ready, OrderedMachine.filter_inert (n + 39) (unitsOf pair.before.linked) (linkState w d pair.before.ready) root,
    OrderedMachine.filter_inert (n + 39) (unitsOf pair.after.linked) (linkState w d pair.before.ready) root]
  refine congrFun (OrderedMachine.run_congr same _ ?_) _
  intro p hp agree
  exact stable _ (List.mem_filter.mp (List.of_mem_zip hp).1).1 agree w n

theorem layoutRun {tail : List LinkedUnit} (e : Evidence state tail)
    (suffix : ∀ u ∈ tail, Stable u.stmt) (w : World) (d : Display) (n : Nat) :
    Machine.runProgram w d (startupFuel n) state.installed =
      Machine.runProgram w d (startupFuel n) state.layout.installed :=
  copyLayoutRun e.snapshot suffix w d n

/-- Keep the entire resolved table: the configured alias and the name
found by the checker can identify the same cell. -/
theorem publishedNames {tail : List LinkedUnit} (e : Evidence state tail) (w : World) (d : Display) :
    Published state.installed w [] e.checked.names ∧
    ∃ output, Published state.layout.installed w d output ∧ e.checked.names.Perm output := by
  have layout := state.orderedLinks e.checked.ordered
  obtain ⟨names, output, source, dest, perm⟩ := layout.sameExports w
  rw [exports, link_from_probe e.checked.link w [], readExports, e.checked.resolved] at source
  cases source
  obtain ⟨pair, _⟩ := layout
  exact ⟨⟨e.checked.link.forWorld w [], e.checked.resolved⟩, output,
    published_of_exports pair.after d dest, perm⟩

private theorem normalRuns {w : World} {first : Bool}
    (e : Evidence state) (h : Delivery e.site w [.prim (.bool first)])
    (route : hostFallback (e.site.atHost w [] h.registered) h.handle e.checked.fn) (n : Nat) :
    let d : Display := [(e.checked.scalar, e.checked.printed)]
    Machine.runProgram w [] (startupFuel n) state.installed = .ok () (e.derived.done h []) ∧
    Machine.runProgram w d (startupFuel n) state.layout.installed = .ok () (e.derived.done h d) ∧
    e.derived.Observations h [] n ∧ e.derived.Observations h d n := by
  intro d
  have ne : e.checked.key ≠ e.checked.scalar :=
    fun eq => e.checked.distinct (congrArg DisplayKey.spelling eq)
  have stable : d.render e.checked.key = e.checked.key.spelling := by
    simp [Display.render, d, List.lookup, beq_eq_false_iff_ne.mpr ne]
  have runs (display : Display) : Machine.runProgram w display (startupFuel n) state.installed =
      .ok () (e.derived.done h display) := machineStartup h display route n
  exact ⟨runs [], (layoutRun e (by simp) w d n).symm.trans (runs d),
    e.derived.observe h [] rfl n, e.derived.observe h d stable n⟩

/-- A checked operation log, with both export names and the registration
site derived from the linked syntax. No result or argument value is baked
into the checker. -/
theorem _root_.EsmSplit.Approaches.Operations.DisplayMove.Evidence.fromLog {w : World} {first : Bool}
    {initial : GraphState} {move : MoveOperation} {rename : RenameOperation}
    {existing : List String}
    (accepted : applyAll (·.apply · existing) initial [.move move, .rename rename] = .ok state)
    (e : Evidence state) (h : Delivery e.site w [.prim (.bool first)])
    (route : hostFallback (e.site.atHost w [] h.registered) h.handle e.checked.fn) (n : Nat) :
    let d : Display := [(e.checked.scalar, e.checked.printed)]
    d.render e.checked.scalar ≠ Display.render [] e.checked.scalar ∧
    (∃ input output, Published initial.installed w [] input ∧ Published state.layout.installed w d output ∧
      input.Perm output ∧ (e.valueName, e.checked.cell) ∈ input ∧ (e.callback, e.checked.fnCell) ∈ input) ∧
    e.site.env.vars.lookup e.site.arg = some e.checked.fnCell ∧
    e.checked.closed.vars.lookup e.checked.scalar.spelling = some e.checked.cell ∧
    e.snapshot.env.vars.lookup e.snapshot.source = some e.checked.cell ∧
    Machine.runProgram w [] (startupFuel n) initial.installed = .ok () (e.derived.done h []) ∧
    Machine.runProgram w d (startupFuel n) state.layout.installed = .ok () (e.derived.done h d) ∧
    e.derived.Observations h [] n ∧ e.derived.Observations h d n := by
  intro d
  rw [← (GraphState.applyAll_context accepted).1]
  refine ⟨?_, ?_, e.site.target, e.checked.capture, e.snapshot.fromLive, normalRuns e h route n⟩
  · simpa [Display.render, d] using e.checked.changed
  · obtain ⟨src, output, dest, perm⟩ := publishedNames e w d
    exact ⟨_, output, src, dest, perm, e.checked.exported, e.checked.callable⟩

/-- Both actual runs consume the registration, catching the first write's
TDZ throw. The second delivery uses the resulting state and handle. -/
theorem Validated.completed (v : Validated state spec) (n : Nat) :
    let e := v.evidence
    let d : Display := [(e.checked.scalar, e.checked.printed)]
    let final := e.derived.done v.delivery
    Machine.runProgram (world spec) [] (startupFuel n) state.installed = .ok () (final []) ∧
    Machine.runProgram (world spec) d (startupFuel n) state.layout.installed = .ok () (final d) ∧
    (final []).world.state = Phase.completed ∧ (final d).world.state = Phase.completed ∧
    e.derived.Observations v.delivery [] n ∧ e.derived.Observations v.delivery d n := by
  obtain ⟨left, right, observations⟩ := normalRuns v.evidence v.delivery v.route n
  exact ⟨left, right, rfl, rfl, observations⟩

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
    Machine.runProgram (world spec true) [] (startupFuel n) state.installed = .throw err (final []) ∧
    Machine.runProgram (world spec true) d (startupFuel n) state.layout.installed = .throw err (final d) ∧
    ∀ display, (final display).cellAt e.checked.cell = some ⟨some (.bool spec.first), true⟩ ∧
      (final display).cellAt e.snapshot.delayed = some ⟨none, true⟩ := by
  intro e d final err
  have runs (display : Display) : Machine.runProgram (world spec true) display (startupFuel n) state.installed =
      .throw err (final display) := by
    have route : hostFallback (e.site.atHost (world spec true) display v.propagating.registered)
        v.propagating.handle e.checked.fn := v.route
    have run := machineStartup v.propagating display route n
    simp only [↓reduceIte, v.expected] at run
    exact run
  refine ⟨runs [], (layoutRun e (by simp) (world spec true) d n).symm.trans (runs d), ?_⟩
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
      Machine.runProgram (world config.spec config.propagate) [] (startupFuel n) program =
        .throw (.error .reference (DisplayWriter.diagnostic config.spec.late)) final ∧
      final.world.state = Phase.propagated
    else
      Machine.runProgram (world config.spec config.propagate) [] (startupFuel n) program = .ok () final ∧
      final.world.state = Phase.completed

def Validated.host (config : Config) (v : Validated state config.spec) : CheckedHost state.installed :=
  ⟨config, by
    intro n
    obtain ⟨spec, flag⟩ := config
    cases flag
    · exact ⟨_, (v.completed n).1, rfl⟩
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
    (attempt (request (deliveryFuel n) spec.first) >>= toldOf) (e.site.entered (world spec) d Phase.calling) =
      .ok (.threw (.error .reference (DisplayWriter.diagnostic spec.late))) thrown ∧
    readCell e.checked.cell thrown = .ok (.bool spec.first) thrown ∧
    Machine.runProgram (world spec) d (startupFuel n) state.layout.installed = .ok () s ∧
    fromW (.handle 0) s = .ok (.obj e.checked.fn) s ∧
    readCell e.checked.fnCell s = .ok (.obj e.checked.fn) s ∧
    readCell e.checked.cell s = .ok (.bool spec.first) s ∧
    ∃ after, request (deliveryFuel n) second s = .ok (.value (.prim (.bool spec.first))) after ∧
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
  let startup := Machine.runProgram (world spec) d (startupFuel n) p
  startup = .ok () s ∧ Ready e.snapshot s spec.first spec.first ∧
  ∃ final, following startup (deliveryFuel n) bits =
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
      (start : Machine.runProgram (world spec) display (startupFuel n) p =
        .ok () (e.derived.done v.delivery display)) : v.Run p display n bits := by
    have ready : Ready e.snapshot (e.derived.done v.delivery display) spec.first spec.first :=
      e.derived.ready v.delivery display same Phase.completed
    refine ⟨start, ready, ?_⟩
    rw [start]
    exact e.derived.sequence ready bits n
  obtain ⟨source, output, _⟩ := v.completed n
  refine ⟨?_, run _ [] rfl source, run _ d stable output⟩
  simpa [Display.render, d] using v.evidence.checked.changed

/-- Equal measured traces force equal argument lists, even when their
last writes and all of their return values agree. -/
theorem Validated.sameArguments (v : Validated state spec) (n : Nat) (left right : List Bool)
    {a b : State (world spec)} {observed : List (Bool × Bool)}
    (source : record (deliveryFuel n) v.evidence.checked.cell left
      (v.evidence.derived.done v.delivery []) = .ok observed a)
    (output : record (deliveryFuel n) v.evidence.checked.cell right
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
    ∃ replies final, following (Machine.runProgram (world spec) d (startupFuel n) p) (deliveryFuel n) (prior ++ [bit]) =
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
    following (Machine.runProgram (world spec true) [] (startupFuel n) state.installed) (deliveryFuel n) bits =
      .throw err (stopped []) ∧
    following (Machine.runProgram (world spec true) d (startupFuel n) state.layout.installed) (deliveryFuel n) bits =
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

/-- Observe a Boolean sequence starting with the current live value.
The last write of an empty sequence is the value on entry, which can
differ from the snapshot after a caught exception. -/
def Validated.Delivered (v : Validated state spec) (n : Nat) (current : Bool)
    (bits : List Bool) (s final : State (world spec)) : Prop :=
  let e := v.evidence
  let c := e.checked
  deliver (deliveryFuel n) bits s =
    .ok (bits.map fun _ => Told.value (.prim (.bool spec.first))) final ∧
  record (deliveryFuel n) c.cell bits s = .ok (bits.map fun bit => (spec.first, bit)) final ∧
  fromW (.handle 0) final = .ok (.obj c.fn) final ∧
  readCell c.fnCell final = .ok (.obj c.fn) final ∧
  readCell c.cell final = .ok (.bool (bits.foldl (fun _ bit => bit) current)) final ∧
  readCell e.snapshot.delayed final = .ok (.bool spec.first) final

private theorem Validated.delivered (v : Validated state spec) {n : Nat} (current : Bool)
    {bits : List Bool} {s final : State (world spec)}
    (run : deliver (deliveryFuel n) bits s =
      .ok (bits.map fun _ => Told.value (.prim (.bool spec.first))) final)
    (steps : Steps v.evidence.snapshot spec.first n bits s final)
    (ready : Ready v.evidence.snapshot final spec.first (bits.foldl (fun _ bit => bit) current)) :
    v.Delivered n current bits s final := by
  refine ⟨run, steps.recorded, ?_, ?_, ?_, ?_⟩
  · simp [fromW, ready.held]
  · simp only [readCell, M.bind_apply, getState, ready.saved]; rfl
  · simp only [readCell, M.bind_apply, getState, ready.live]; rfl
  · simp only [readCell, M.bind_apply, getState, ready.snapshot]; rfl

/-- A guarded string stops the current batch. A host that catches the
exception may start a separate batch from the exact exceptional store. -/
def Validated.Abrupt (v : Validated state spec) (n : Nat) (prior : List Bool)
    (s before : State (world spec)) (reason : JSString) : Prop :=
  let e := v.evidence
  let current := prior.foldl (fun _ bit => bit) spec.first
  ∃ ready : Ready e.snapshot before spec.first current,
    let final := frameValue before (getElem before.cells before.region ready.valid) (.str reason)
    (attempt (issue (deliveryFuel n) (.str reason)) >>= toldOf) before =
      .ok (.threw (.prim (.str reason))) final ∧
    (∀ later, deliverValues (deliveryFuel n) (prior.map Primitive.bool ++ .str reason :: later) s =
      .throw (.str reason) final) ∧
    Ready e.snapshot final spec.first current ∧
    ∀ fresh, ∃ after, v.Delivered n current fresh final after

theorem Validated.abrupt (v : Validated state spec) (guard : v.evidence.checked.guarded = true)
    {n : Nat} {prior : List Bool} {s before : State (world spec)}
    (run : deliver (deliveryFuel n) prior s =
      .ok (prior.map fun _ => Told.value (.prim (.bool spec.first))) before)
    (ready : Ready v.evidence.snapshot before spec.first (prior.foldl (fun _ bit => bit) spec.first))
    (reason : JSString) : v.Abrupt n prior s before reason := by
  obtain ⟨failed, pending, kept⟩ := ready.failure guard reason n
  refine ⟨ready, pending, deliver_stops (prior := prior.map Primitive.bool) run failed, kept, ?_⟩
  intro fresh
  obtain ⟨after, calls, steps, final⟩ := v.evidence.derived.sequence kept fresh n
  exact ⟨after, v.delivered _ calls steps final⟩

/-- The namespace and live observations use the same program.
The retained object is the configured alias, even if the graph scan found
a different public name for that cell. -/
def Validated.Observed (v : Validated state spec) (p : Program) (d : Display)
    (n : Nat) (bits : List Bool) : Prop :=
  let e := v.evidence
  let c := e.checked
  let s := e.derived.done v.delivery d
  (∃ names, DisplayMove.Published p (world spec) d names ∧
    (spec.callback, c.fnCell) ∈ names ∧ (e.valueName, c.cell) ∈ names) ∧
  Machine.runProgram (world spec) d (startupFuel n) p = .ok () s ∧
  ∃ final, v.Delivered n spec.first bits s final ∧
    (c.guarded = true → ∀ reason, v.Abrupt n bits s final reason)

/-- Deliver the same finite list to the registered closure on each side.
The return values come from the snapshot, while each recorded write reads
the live export. Both namespaces must expose the configured alias. -/
theorem Validated.observeBoth (v : Validated state spec) (n : Nat) (bits : List Bool) :
    let d : Display := [(v.evidence.checked.scalar, v.evidence.checked.printed)]
    v.Observed state.installed [] n bits ∧ v.Observed state.layout.installed d n bits := by
  intro d
  have observe {p : Program} {display : Display} {names : EntryExports.Bindings}
      (ran : v.Run p display n bits) (published : DisplayMove.Published p (world spec) display names)
      (same : v.evidence.checked.names.Perm names) : v.Observed p display n bits := by
    obtain ⟨start, _, final, run, steps, ready⟩ := ran
    rw [start] at run
    exact ⟨⟨names, published, same.mem_iff.mp (lookup_mem v.argument),
      same.mem_iff.mp v.evidence.checked.exported⟩, start, final,
      v.delivered spec.first run steps ready, fun guard => v.abrupt guard run ready⟩
  obtain ⟨source, _, output, perm⟩ := publishedNames v.evidence (world spec) d
  obtain ⟨_, left, right⟩ := v.sequence n bits
  exact ⟨observe left source (.refl _), observe right output perm⟩

/-- The post-startup result is conditional on a finite input list, independent
of the CLI's certificate of normal startup. -/
def Validated.Output (v : Validated state spec) (actual : Except String Program) : Prop :=
  ∀ candidate, reinstall actual state.templates = .ok candidate →
    let d : Display := [(v.evidence.checked.scalar, v.evidence.checked.printed)]
    ∀ n bits, v.Observed candidate d n bits

theorem Validated.readback (v : Validated state spec) {actual : Except String Program}
    (read : state.Readback false actual) : v.Output actual := by
  intro candidate installed
  rw [Except.ok.inj (installed.symm.trans read.installed)]
  intro d n bits
  exact (v.observeBoth n bits).2

end EsmSplit.Approaches.Operations.CallbackStartup

end
