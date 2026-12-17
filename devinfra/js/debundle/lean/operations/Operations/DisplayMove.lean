module

public import Operations.DisplayWriter
public import Operations.Graph
public import Operations.Rename
public import EsmSplit.CoreJS.EntryExports
public import EsmSplit.CoreJS.SyntaxMatch

@[expose] public section

namespace EsmSplit.Approaches.Operations.DisplayWriter

open CoreJS CoreJS.LinkedBehavior

/-- The recursive placement and registration proofs still use the two-tick
initializer law. The machine startup proof uses its own statement budget. -/
theorem initializeCells_run {units : List LinkedUnit} {s t : State World.probe}
    (checked : initializeCells units s = some t) (w : World) (d : Display) (n : Nat) :
    runUnits (n + 2) units (linkState w d s) = .ok () (linkState w d t) := by
  induction units generalizing s with
  | nil => cases checked; rfl
  | cons u rest ih =>
    obtain ⟨id, stmt, env⟩ := u
    unfold initializeCells at checked
    split at checked
    · exact ih checked
    · split at checked
      · rename_i cell found
        rw [runUnits]
        simp only [runUnit, CoreJS.inRegion, M.bind_apply, execStmt, evalExpr, initVar, found, setCell, modifyState]
        exact ih checked
      · contradiction
    · contradiction

end EsmSplit.Approaches.Operations.DisplayWriter

namespace EsmSplit.Approaches.Operations.DisplayMove

open CoreJS CoreJS.LinkedBehavior DisplayWriter

/-- Lift the emitter's final table for one source file and one renamed binding.
Require a unique declaring ordinal, then shift it into the graph namespace. -/
def presentation (state : GraphState) : Except String (DisplayKey × String) := do
  let [part] := state.parts.toList | throw "expected one original file"
  let [(x, _)] := part.renames | throw "expected one renamed binding"
  let some [unit] := (RenameFacts.ofNodes part.file.nodes).declaring[x]?
    | throw "expected one declaring unit"
  let id := GraphUnitId.forOrdinal part.base (FileUnitOrdinal.ofNat unit)
  return (⟨id.toNat, x⟩, part.renames.display x)

/-- The selected declaration must own the live export. Comparing current
values would also admit a different, equally initialized cell. -/
def declares (key : DisplayKey) (cell : Addr) (u : LinkedUnit) : Bool :=
  match u.stmt with
  | .decl .let_ name (.bool _) =>
    u.id == key.unit && name == key.spelling && u.env.vars.lookup name == some cell
  | _ => false

def through (cut : Option Nat) (units : List LinkedUnit) : List LinkedUnit :=
  match cut with
  | some k => units.take k
  | none => units

def failGuard (param : Name) : CoreJS.Stmt :=
  .ite (.binary .strictEq (.unary .typeof (.var param)) (.str "string"))
    (.throw (.var param)) (.block [])

/-- The parameterized shape reads the actual argument on every call. -/
def writerFor (key : DisplayKey) (target : Name) (old : Bool) (mode : Exit) (param : Option Name)
    (guarded : Bool) (site : Option (Nat × Nat) := none) : Func :=
  match param with
  | none => writer key target (!old) mode site
  | some param => .mk (.binding key) .normal false [param]
      ((if guarded then [failGuard param] else []) ++ .expr (.assign (.var target) (.var param)) :: mode.tail) site

structure Checked (state : GraphState) (valueName callback : Name) (mode : Exit) (cut : Option Nat)
    (param : Option Name := none) where
  ordered : (state.layout.proof matches .ordered _) = true
  scalar : DisplayKey
  printed : String
  table : presentation state = .ok (scalar, printed)
  changed : printed ≠ scalar.spelling
  link : CheckedLink state.installed World.probe []
  names : EntryExports.Bindings
  resolved : EntryExports.resolve state.installed.entry link.linked = .ok names
  cell : Addr
  fnCell : Addr
  exported : (valueName, cell) ∈ names
  callable : (callback, fnCell) ∈ names
  owner : (unitsOf link.linked).any (declares scalar cell) = true
  ready : State World.probe
  startup : initializeCells (through cut (unitsOf link.linked)) link.ready = some ready
  fresh : ready.world.handed = #[]
  old : Bool
  live : ready.cellAt cell = some ⟨some (.bool old), true⟩
  fn : Addr
  mutable : Bool
  saved : ready.cellAt fnCell = some ⟨some (.obj fn), mutable⟩
  object : Obj
  present : ready.objAt fn = some object
  plain : object.proxy = none
  key : DisplayKey
  field : object.props.lookup (.str "name") = some (.named key false false true)
  distinct : key.spelling ≠ scalar.spelling
  closed : Env
  guarded : Bool
  site : Option (Nat × Nat)
  code : object.code = some (.closure (writerFor key scalar.spelling old mode param guarded site) closed [])
  pending : mode.Pending closed ready.cellAt
  capture : closed.vars.lookup scalar.spelling = some cell
  args : (freeStmts (writerFor key scalar.spelling old mode param guarded site).body).contains "arguments" = false
  nt : (freeStmts (writerFor key scalar.spelling old mode param guarded site).body).contains newTargetName = false

def verify (p : Prop) [Decidable p] (why : String) : Except String (PLift p) :=
  if h : p then .ok ⟨h⟩ else .error why

def result {α : Type} (x : Except String α) : Except String {y // x = .ok y} :=
  match x with
  | .ok y => .ok ⟨y, rfl⟩
  | .error why => .error why

def inspectValue {α : Type} (x : α) : {y // x = y} := ⟨x, rfl⟩

def pendingCapture (mode : Exit) (closed : Env) (s : State World.probe) :
    Except String (PLift (mode.Pending closed s.cellAt)) :=
  match mode with
  | .tdz late => do
    let ⟨some a, bound⟩ := inspectValue (closed.vars.lookup late) | throw "missing late capture"
    let ⟨uninit⟩ ← verify (s.cellAt a = some ⟨none, true⟩) "expected an uninitialized lexical"
    return ⟨⟨a, bound, uninit⟩⟩
  | .normal | .raise _ => .ok ⟨trivial⟩

/-- Inspect either the whole startup or the linked prefix preceding a
registration. The renamed Boolean must be the callback's captured export. -/
def check (state : GraphState) (valueName callback : Name) (mode := Exit.normal)
    (cut : Option Nat := none) (param : Option Name := none) (guarded : Bool := false) :
    Except String (Checked state valueName callback mode cut param) := do
  if state.layout.moves.isEmpty then throw "expected a move"
  let ⟨ordered⟩ ← verify ((state.layout.proof matches .ordered _) = true) "expected an ordered move"
  let ⟨(scalar, printed), table⟩ ← result (presentation state)
  let ⟨changed⟩ ← verify (printed ≠ scalar.spelling) "rename is a no-op"
  let link ← checkLink state.installed
  let ⟨names, resolved⟩ ← result (EntryExports.resolve state.installed.entry link.linked)
  let some cell := names.lookup valueName | throw "missing value export"
  let some fnCell := names.lookup callback | throw "missing callback export"
  let ⟨exported⟩ ← verify ((valueName, cell) ∈ names) "value not exported"
  let ⟨callable⟩ ← verify ((callback, fnCell) ∈ names) "callback not exported"
  let ⟨owner⟩ ← verify ((unitsOf link.linked).any (declares scalar cell) = true)
    "renamed declaration does not own the export"
  let ⟨some ready, startup⟩ := inspectValue (initializeCells (through cut (unitsOf link.linked)) link.ready)
    | throw "unsupported initializer"
  let ⟨fresh⟩ ← verify (ready.world.handed = #[]) "unexpected previous host interaction"
  let ⟨some ⟨some (.bool old), true⟩, live⟩ := inspectValue (ready.cellAt cell)
    | throw "expected a mutable Boolean export"
  let ⟨some ⟨some (.obj fn), mutable⟩, saved⟩ := inspectValue (ready.cellAt fnCell)
    | throw "expected a callback"
  let ⟨some object, present⟩ := inspectValue (ready.objAt fn) | throw "missing callback object"
  let ⟨none, plain⟩ := inspectValue object.proxy | throw "unexpected proxy"
  let ⟨some (.named key false false true), field⟩ := inspectValue (object.props.lookup (.str "name"))
    | throw "missing binding name"
  let ⟨distinct⟩ ← verify (key.spelling ≠ scalar.spelling) "callback name changed"
  let ⟨some (.closure f closed []), closure⟩ := inspectValue object.code | throw "expected a closure"
  let expected := writerFor key scalar.spelling old mode param guarded f.sourceSite
  let some ⟨same⟩ := SyntaxMatch.funcEq f expected | throw "unexpected callback body"
  let code := closure.trans (congrArg (fun g => some (Code.closure g closed [])) same)
  let ⟨capture⟩ ← verify (closed.vars.lookup scalar.spelling = some cell) "wrong captured cell"
  let ⟨pending⟩ ← pendingCapture mode closed ready
  let ⟨args⟩ ← verify ((freeStmts expected.body).contains "arguments" = false) "implicit arguments"
  let ⟨nt⟩ ← verify ((freeStmts expected.body).contains newTargetName = false) "implicit new target"
  return {
    ordered, scalar, printed, table, changed, link, names, resolved, cell, fnCell, exported, callable,
    owner, ready, startup, fresh, old, live, fn, mutable, saved, object, present, plain, key, field, distinct, closed,
    guarded, site := f.sourceSite, code, capture, pending, args, nt }

variable {cut : Option Nat} {mode : Exit} {state : GraphState} {valueName callback : Name}

/-- Give the host the exported function, then let it deliver a no-argument
call with any private state. The reply and namespace reflect the same write
even when the callback throws. -/
def Reentry (c : Checked state valueName callback mode cut) (n : Nat) {w : World} (s : State w) : Prop :=
  ∃ handed, toW (.obj c.fn) s = .ok (.handle 0) handed ∧
    ∀ st : w.σ, let entered := RetainedCallback.withHostState handed st
      let after := entered.assign c.cell (.bool (!c.old))
      (attempt (RetainedCallback.invokeMachine (n + 16) 0) >>= toldOf) entered = mode.report after ∧
      getProp (Machine.call n) (.obj c.fn) (.str "name") after = .ok (.str c.key.spelling) after ∧
      readCell c.cell after = .ok (.bool (!c.old)) after

/-- Observe a live namespace before and after invoking its exported writer. -/
def Observed (c : Checked state valueName callback mode cut) (w : World) (n : Nat) (s : State w) : Prop :=
  readCell c.cell s = .ok (.bool c.old) s ∧
  readCell c.fnCell s = .ok (.obj c.fn) s ∧
  getProp (Machine.call n) (.obj c.fn) (.str "name") s = .ok (.str c.key.spelling) s ∧
  let after := s.assign c.cell (.bool (!c.old))
  Machine.call (n + 16) (.obj c.fn) .undef [] s = mode.finish after ∧
  readCell c.cell after = .ok (.bool (!c.old)) after ∧
  (∀ other, other ≠ c.cell → after.cellAt other = s.cellAt other) ∧
  Reentry c n s

theorem Checked.observeAt (c : Checked state valueName callback mode cut) (w : World) (n : Nat)
    (d : Display) (spelling : d.render c.key = c.key.spelling) (region : Nat) (st : w.σ) :
    Observed c w n (RetainedCallback.withHostState {linkState w d c.ready with region} st) := by
  let s := RetainedCallback.withHostState {linkState w d c.ready with region} st
  have obj : s.objAt c.fn = some c.object := c.present
  have live : s.cellAt c.cell = some ⟨some (.bool c.old), true⟩ := c.live
  have saved : s.cellAt c.fnCell = some ⟨some (.obj c.fn), c.mutable⟩ := c.saved
  have label : s.display.render c.key = c.key.spelling := spelling
  change Observed c w n s
  refine ⟨?_, ?_, ?_, invoke obj c.plain c.code c.capture live c.pending c.args c.nt n, ?_,
    (fun other ne => s.cellAt_assign_other _ _ _ ne), ?_⟩
  · simp only [readCell, M.bind_apply, getState, live]; rfl
  · simp only [readCell, M.bind_apply, getState, saved]; rfl
  · rw [readName obj c.plain c.field, label]
  · simp only [readCell, M.bind_apply, getState, State.cellAt_assign_self, live]; rfl
  · let handed : State w := { s with world := { s.world with handed := #[c.fn] } }
    have fresh : s.world.handed = #[] := c.fresh
    refine ⟨handed, ?_, ?_⟩
    · simp [toW, fresh, handed]
    intro st entered after
    have live' : entered.cellAt c.cell = some ⟨some (.bool c.old), true⟩ := live
    have held : entered.world.handed[0]? = some c.fn := rfl
    have called := invoke (s := entered) obj c.plain c.code c.capture live' c.pending c.args c.nt n
    refine ⟨report held called, ?_, ?_⟩
    · have present : after.objAt c.fn = some c.object := obj
      have stable : after.display.render c.key = c.key.spelling := spelling
      rw [readName present c.plain c.field, stable]
    · simp only [after, readCell, M.bind_apply, getState, State.cellAt_assign_self, live']; rfl

theorem Checked.observe (c : Checked state valueName callback mode cut) (w : World) (n : Nat)
    (d : Display) (spelling : d.render c.key = c.key.spelling) :
    Observed c w n (linkState w d c.ready) :=
  c.observeAt w n d spelling c.ready.region w.init

/-- Two different presentations and one linked namespace. Every world
gets the same startup state except for its display. Calling the exported
writer through either namespace changes the same live cell. -/
theorem Checked.transfer (c : Checked state valueName callback mode none) (w : World) (n : Nat) :
    let d : Display := [(c.scalar, c.printed)]
    let before := linkState w [] c.ready
    let after := linkState w d c.ready
    d.render c.scalar ≠ Display.render [] c.scalar ∧
    (∃ published, exports w state.layout.installed = some published ∧ c.names.Perm published ∧
      (valueName, c.cell) ∈ published ∧ (callback, c.fnCell) ∈ published) ∧
    runProgram w [] (n + 2) state.installed = .ok () before ∧
    runProgram w d (n + 2) state.layout.installed = .ok () after ∧
    Observed c w n before ∧ Observed c w n after := by
  intro d before after
  have links := state.orderedLinks c.ordered
  have start (display : Display) : runProgram w display (n + 2) state.installed =
      .ok () (linkState w display c.ready) := by
    rw [run_after_link _ (c.link.forWorld w display)]
    exact initializeCells_run c.startup w display n
  have different : c.key ≠ c.scalar := fun eq => c.distinct (congrArg DisplayKey.spelling eq)
  have stable : d.render c.key = c.key.spelling := by
    simp [Display.render, d, List.lookup, beq_eq_false_iff_ne.mpr different]
  refine ⟨?_, ?_, start [], (links.equalRuns w d (n + 2)).symm.trans (start d),
    c.observe w n [] rfl, c.observe w n d stable⟩
  · simpa [Display.render, d] using c.changed
  · obtain ⟨names, published, source, output, perm⟩ := links.sameExports w
    rw [exports, link_from_probe c.link w [], readExports, c.resolved] at source
    cases source
    exact ⟨published, output, perm, perm.mem_iff.mp c.exported, perm.mem_iff.mp c.callable⟩

/-- Resolve the namespace under the actual presentation, not just the
empty table used by the linker's export comparison. -/
def Published (p : Program) (w : World) (d : Display) (names : EntryExports.Bindings) : Prop :=
  ∃ linked : CheckedLink p w d, EntryExports.resolve p.entry linked.linked = .ok names

theorem published_of_exports {p : Program} {w : World} {names : EntryExports.Bindings}
    (probe : CheckedLink p World.probe []) (d : Display) (found : exports w p = some names) :
    Published p w d names := by
  rw [exports, link_from_probe probe w [], readExports] at found
  refine ⟨probe.forWorld w d, ?_⟩
  change EntryExports.resolve p.entry probe.linked = .ok names
  cases h : EntryExports.resolve p.entry probe.linked <;> simp [h, Except.toOption] at found
  rw [found]

/-- Start at the input to the actual operation log. The name-to-address
pairs are those resolved at each run's display, including the callback
and the changed cell. -/
theorem Checked.fromLog {initial : GraphState} {move : MoveOperation} {rename : RenameOperation}
    {existing : List String}
    (accepted : applyAll (·.apply · existing) initial [.move move, .rename rename] = .ok state)
    (c : Checked state valueName callback mode none) (w : World) (n : Nat) :
    let d : Display := [(c.scalar, c.printed)]
    let before := linkState w [] c.ready
    let after := linkState w d c.ready
    d.render c.scalar ≠ Display.render [] c.scalar ∧
    (∃ input output, Published initial.installed w [] input ∧ Published state.layout.installed w d output ∧
      input.Perm output ∧ (valueName, c.cell) ∈ input ∧ (callback, c.fnCell) ∈ input) ∧
    runProgram w [] (n + 2) initial.installed = .ok () before ∧
    runProgram w d (n + 2) state.layout.installed = .ok () after ∧
    Observed c w n before ∧ Observed c w n after := by
  intro d before after
  have links := GraphState.applyAll_orderedLinks accepted c.ordered
  obtain ⟨distinct, ⟨published, found, _, value, fn⟩, start, finish, both⟩ := c.transfer w n
  have original := (links.equalRuns w [] (n + 2)).trans
    (((state.orderedLinks c.ordered).equalRuns w [] (n + 2)).symm.trans start)
  refine ⟨distinct, ?_, original, finish, both⟩
  obtain ⟨input, output, left, right, perm⟩ := links.sameExports w
  rw [found] at right
  cases right
  obtain ⟨pair, _⟩ := links
  exact ⟨input, published, published_of_exports pair.before [] left,
    published_of_exports pair.after d found, perm, perm.mem_iff.mpr value, perm.mem_iff.mpr fn⟩

end EsmSplit.Approaches.Operations.DisplayMove

end
