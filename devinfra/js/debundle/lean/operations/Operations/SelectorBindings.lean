module

public import Operations.DisplayMove
public import Operations.GraphTrace
public import Operations.SelectorRealization
public import EsmSplit.CoreJS.Transition

@[expose] public section

namespace EsmSplit.Approaches.Operations.SelectorBindings

open CoreJS CoreJS.LinkedBehavior ModuleFiles Resolved SelectorReadback SelectorCoverage SelectorRealization
open DisplayMove (inspectValue verify)

variable {initial : GraphState} {existing : List String} {mode : Bool} {input : GraphInput}
    {sources : List (SelectorResolution.Checked input)} {excluded : List ChunkOwner}
    {attempts : List Move} {run : Selection initial existing mode} {failed : Refusals run}
    {scan : Facts} {enabled : Bool} {plan : Plan run scan enabled}
    {tree : Readback} {actual : Except String Program} {output : Program}
    {w : World} {d : Display} {fuel : Nat}

/-- Replay only accepted edits, with collision claims from *all* attempts.
A refused request can still block a second claimant of the same name. -/
def replay (start : GraphState) (facts : Facts) (rows : List Decision) :=
  (retainedEdits rows).foldlM (rename facts (renameClaims (rows.map Prod.fst))) start

/-- Accepted, refused and disabled renames all use the actual decision log.
The spelling at every retained owner comes from this same subset. -/
theorem retained (staged : Staged sources excluded attempts run failed plan tree actual)
    (full : input.standIns = []) :
    replay run.state scan plan.rows = .ok plan.names.state ∧
    ∀ m ∈ run.moves, ∀ u ∈ m.operation.units,
      RoutedAs scan (spelling (retainedEdits plan.rows)) initial plan.names.state m u := by
  rw [← staged.retained]
  refine ⟨?_, (staged.decoded full).2.2⟩
  unfold replay
  rw [staged.attempted, ← staged.retained]
  exact plan.names.ran

/-- These addresses identify the bindings, independently of what is in them. -/
structure Cells where
  live : Addr
  alias : Addr
  deriving DecidableEq, Repr

def Public {p : Program} (l : CheckedLink p w d) (entry current send : String) (ids : Cells) : Prop :=
  ∃ rows, EntryExports.resolve entry l.linked = .ok rows ∧ (rows.map Prod.fst).Nodup ∧
    rows.lookup current = some ids.live ∧ rows.lookup send = some ids.alias ∧ ids.live ≠ ids.alias

def resolve {p : Program} (l : CheckedLink p w d) (entry current send : String) :
    Except String { ids // Public l entry current send ids } := do
  match found : EntryExports.resolve entry l.linked with
  | .error why => throw why
  | .ok rows =>
    let ⟨unique⟩ ← verify (rows.map Prod.fst).Nodup "ambiguous public binding"
    let ⟨some live, a⟩ := inspectValue (rows.lookup current) | throw "missing live export"
    let ⟨some alias, b⟩ := inspectValue (rows.lookup send) | throw "missing callback alias"
    let ⟨distinct⟩ ← verify (live ≠ alias) "expected distinct public cells"
    return ⟨⟨live, alias⟩, rows, found, unique, a, b, distinct⟩

/-- A same-valued substitute or a swap cannot be another resolution. -/
theorem Public.unique {p : Program} {l : CheckedLink p w d} {entry current send a b}
    (left : Public l entry current send a) (right : Public l entry current send b) : a = b := by
  obtain ⟨xs, hx, _, live, alias, _⟩ := left
  obtain ⟨ys, hy, _, live', alias', _⟩ := right
  cases hx.symm.trans hy
  cases a
  cases b
  simp only [Cells.mk.injEq]
  exact ⟨Option.some.inj (live.symm.trans live'), Option.some.inj (alias.symm.trans alias')⟩

variable {original : CoreJS.Module} {current send : String} {ids : Cells}

/-- The permutation alone would not imply lookup agreement in the presence
of duplicate keys. Transport the source namespace's uniqueness first. -/
theorem linked (staged : Staged sources excluded attempts run failed plan tree actual)
    (full : input.standIns = [])
    (read : (actual >>= (LinkedInput.installTemplates · plan.names.state.templates)) = .ok output)
    (l : CheckedLink initial.installed w plan.names.state.startupDisplay)
    (r : CheckedLink output w plan.names.state.startupDisplay)
    (member : original ∈ initial.before.modules)
    (publicNames : Public l original.name current send ids) :
    Public r original.name current send ids := by
  rw [staged.installed full] at read
  cases read
  obtain ⟨rows, resolved, unique, live, alias, distinct⟩ := publicNames
  obtain ⟨published, result, same⟩ := (staged.decoded full).2.1.exports l r original member rows resolved
  have keys := (same.map Prod.fst).nodup_iff.mp unique
  have kept {name cell} (found : rows.lookup name = some cell) : published.lookup name = some cell := by
    have mem := same.mem_iff.mp (lookup_mem found)
    exact lookup_of_mem mem fun _ other => nodup_keys keys other mem
  exact ⟨published, result, keys, kept live, kept alias, distinct⟩

/-- The production runner drains only a normal return. In particular,
a refused host call leaves the pending queue for a later host checkpoint. -/
private theorem drain (p : Program) :
    Machine.runProgram true w d fuel p =
      (beforeJobs w d fuel p).bindM (fun _ => Machine.drainJobs fuel fuel) := by
  simp only [Machine.runProgram, beforeJobs, M.bind_apply]
  cases link p (initialState w p.regions d) <;> rfl

/-- Instantiate a pre-drain proof on the actual staged decoder result.
The equality transfers every outcome but supplies no progress on its own. -/
theorem transfer (staged : Staged sources excluded attempts run failed plan tree actual)
    (full : input.standIns = [])
    (read : (actual >>= (LinkedInput.installTemplates · plan.names.state.templates)) = .ok output)
    (same : beforeJobs w plan.names.state.startupDisplay fuel initial.installed =
      beforeJobs w plan.names.state.startupDisplay fuel plan.names.state.layout.installed) :
    beforeJobs w plan.names.state.startupDisplay fuel initial.installed =
      beforeJobs w plan.names.state.startupDisplay fuel output ∧
    Machine.runProgram true w plan.names.state.startupDisplay fuel initial.installed =
      Machine.runProgram true w plan.names.state.startupDisplay fuel output := by
  rw [staged.installed full] at read
  cases read
  exact ⟨same, by rw [drain, drain, same]⟩

/-- One real heap. Require the handed object itself at the callback alias
and the captured mutable cell itself at the live export. -/
structure Snapshot (s : State w) (display : Display) (ids : Cells) (lexical : String) (slot : Nat) where
  callback : Addr
  key : DisplayKey
  value : Val
  shown : s.display = display
  handed : s.world.handed[slot]? = some callback
  stored : ∃ mutable, s.cellAt ids.alias = some ⟨some (.obj callback), mutable⟩
  live : s.cellAt ids.live = some ⟨some value, true⟩
  captured : ∃ o f env fields, s.objAt callback = some o ∧ o.proxy = none ∧
    o.code = some (.closure f env fields) ∧ env.vars.lookup lexical = some ids.live ∧
    f.display = .binding key ∧ o.props.lookup (.str "name") = some (.named key false false true)

def inspect (s : State w) (display : Display) (ids : Cells) (lexical : String) (slot : Nat) :
    Except String (Snapshot s display ids lexical slot) := do
  let ⟨shown⟩ ← verify (s.display = display) "stale startup display"
  let ⟨some fn, handed⟩ := inspectValue s.world.handed[slot]? | throw "missing callback handle"
  let ⟨some ⟨some (.obj a), flag⟩, stored⟩ := inspectValue (s.cellAt ids.alias) | throw "missing callback"
  let ⟨same⟩ ← verify (a = fn) "callback alias differs from the registered object"
  let ⟨some ⟨some value, true⟩, live⟩ := inspectValue (s.cellAt ids.live) | throw "missing mutable export"
  let ⟨some o, found⟩ := inspectValue (s.objAt fn) | throw "missing callback object"
  let ⟨none, plain⟩ := inspectValue o.proxy | throw "proxy callback"
  let ⟨some (.closure f env fields), code⟩ := inspectValue o.code | throw "expected a closure"
  let ⟨captured⟩ ← verify (env.vars.lookup lexical = some ids.live) "wrong captured cell"
  let ⟨.binding key, binding⟩ := inspectValue f.display | throw "expected a binding-derived name"
  let ⟨some (.named own false false true), field⟩ := inspectValue (o.props.lookup (.str "name"))
    | throw "missing name descriptor"
  let ⟨named⟩ ← verify (own = key) "wrong name descriptor"
  return ⟨fn, key, value, shown, handed, ⟨flag, by rw [stored, same]⟩, live,
    o, f, env, fields, found, plain, code, captured, binding, by rw [field, named]⟩

variable {s : State w} {lexical : String} {slot : Nat}

/-- An external handle and the public alias read the same object. Reading
the lexical capture and the public cell yields the same current value. -/
def Snapshot.Observations (v : Snapshot s d ids lexical slot) : Prop :=
    fromW (.handle slot) s = .ok (.obj v.callback) s ∧
    readCell ids.alias s = .ok (.obj v.callback) s ∧ readCell ids.live s = .ok v.value s ∧
    (∃ o f env fields, s.objAt v.callback = some o ∧ o.code = some (.closure f env fields) ∧
      env.vars.lookup lexical = some ids.live ∧ readVar env lexical s = .ok v.value s) ∧
    ∀ n, getProp (callFn n) (.obj v.callback) (.str "name") s = .ok (.str (d.render v.key)) s

theorem Snapshot.reads (v : Snapshot s d ids lexical slot) : v.Observations := by
  obtain ⟨o, f, env, fields, found, plain, code, captured, _, field⟩ := v.captured
  obtain ⟨flag, stored⟩ := v.stored
  refine ⟨by simp [fromW, v.handed], ?_, ?_, ⟨o, f, env, fields, found, code, captured, ?_⟩, ?_⟩
  · simp only [readCell, M.bind_apply, getState, stored]; rfl
  · simp only [readCell, M.bind_apply, getState, v.live]; rfl
  · simp only [readVar, captured, M.bind_apply, getState, v.live]; rfl
  · intro n
    rw [DisplayWriter.readName found plain field, v.shown]

/-- Match the actual function key against a unique authored declaration
and its physical scope. Derive the observed name from the decision log,
including the case where this pin's requested rename was refused. -/
def checkPin (staged : Staged sources excluded attempts run failed plan tree actual)
    (full : input.standIns = []) (v : Snapshot s plan.names.state.startupDisplay ids lexical slot)
    (source : { x // x ∈ sources }) (pin : { x // x ∈ SelectorResolution.pins source.val.modules })
    (move : { x // x ∈ run.moves }) :
    Except String (PLift (
      let shown := spelling (retainedEdits plan.rows) move.val (pin.val.binding, pin.val.readable)
      v.key.spelling = pin.val.binding ∧
      (∃ i, (SelectorResolution.declarations input source.val.chunk.file).getD pin.val.binding [] = [i] ∧
        initial.locateUnit (.ofNat v.key.unit) = some (source.val.chunk.file, .ofNat i) ∧
        i ∈ move.val.operation.units ∧
        (pin.val.binding, pin.val.readable) ∈ (move.val.members.lookup i).getD []) ∧
      (∃ part, plan.names.state.checked.parts.find? (·.file.name == source.val.chunk.file) = some part ∧
        part.renames.display pin.val.binding = shown ∧ part.renames.restore shown = pin.val.binding) ∧
      ∀ n, getProp (callFn n) (.obj v.callback) (.str "name") s = .ok (.str shown) s)) := do
  let ⟨owner⟩ ← verify (move.val.chunk = source.val.chunk.chunk ∧ move.val.owner = pin.val.owner)
    "wrong selector owner"
  let ⟨binding⟩ ← verify (v.key.spelling = pin.val.binding) "wrong callback binding"
  let ⟨[i], declared⟩ := inspectValue
    (source.val.index.getD pin.val.binding [])
    | throw "ambiguous callback declaration"
  let ⟨located⟩ ← verify (initial.locateUnit (.ofNat v.key.unit) = some (source.val.chunk.file, .ofNat i))
    "wrong callback declaration"
  let ⟨some part, scope⟩ := inspectValue
    (plan.names.state.checked.parts.find? (·.file.name == source.val.chunk.file)) | throw "missing scope"
  let ⟨render⟩ ← verify (plan.names.state.startupDisplay.render v.key = part.renames.display pin.val.binding)
    "startup display differs from emitted spelling"
  let ⟨known⟩ ← verify ((scan part.file).resolved.contains pin.val.binding = true) "unresolved binding"
  let ⟨display⟩ ← verify (part.renames.display pin.val.binding =
    spelling plan.names.kept.toList move.val (pin.val.binding, pin.val.readable)) "stale physical alias"
  return ⟨by
    obtain ⟨unit, unique, _, _, _, _, member, alias, _⟩ :=
      staged.intent.selected source.property pin.property move.property owner.1 owner.2
    rw [source.val.indexed] at declared
    cases List.cons.inj (unique.symm.trans declared) |>.1
    have restore := ((staged.decoded full).2.1.safe _ (List.mem_of_find?_eq_some scope)).1 _ known
    rw [staged.retained] at display
    rw [display] at restore
    refine ⟨binding, ⟨_, unique, located, member, alias⟩, ⟨_, scope, display, restore⟩, ?_⟩
    intro n
    rw [v.reads.2.2.2.2 n, render, display]⟩

/-- Select an exact checkpoint, excluding model stops and exhausted fuel.
A refusal carries the actual thrown value and the undrained state. -/
def exit (s : State w) : Option { v : Val // v.engineError = false } → Res w Unit
  | none => .ok () s
  | some v => .throw v.val s

/-- From a single reached source checkpoint, recover both public addresses,
the registered closure and its live capture on the actual installation.
Only a normal return drains jobs as part of the machine run. -/
theorem checkpoint (staged : Staged sources excluded attempts run failed plan tree actual)
    (full : input.standIns = [])
    (read : (actual >>= (LinkedInput.installTemplates · plan.names.state.templates)) = .ok output)
    (l : CheckedLink initial.installed w plan.names.state.startupDisplay)
    (r : CheckedLink output w plan.names.state.startupDisplay)
    (member : original ∈ initial.before.modules)
    (names : Public l original.name current send ids)
    (same : beforeJobs w plan.names.state.startupDisplay fuel initial.installed =
      beforeJobs w plan.names.state.startupDisplay fuel plan.names.state.layout.installed)
    {thrown} (hit : beforeJobs w plan.names.state.startupDisplay fuel initial.installed = exit s thrown)
    (v : Snapshot s plan.names.state.startupDisplay ids lexical slot) :
    replay run.state scan plan.rows = .ok plan.names.state ∧
    Public r original.name current send ids ∧ v.Observations ∧
    beforeJobs w plan.names.state.startupDisplay fuel output = exit s thrown ∧
    Machine.runProgram true w plan.names.state.startupDisplay fuel output =
      match thrown with
      | none => Machine.drainJobs fuel fuel s
      | some e => .throw e.val s := by
  have reached := (transfer staged full read same).1.symm.trans hit
  refine ⟨(retained staged full).1, linked staged full read l r member names, v.reads, reached, ?_⟩
  rw [drain, reached]
  cases thrown <;> rfl

end EsmSplit.Approaches.Operations.SelectorBindings

end
