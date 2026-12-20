module

public import Operations.Callback.Request
public import Operations.Callback.Startup

public section

namespace EsmSplit.Approaches.Operations.OrderedDelivery

open CoreJS CoreJS.LinkedBehavior DisplayMove CallbackStartup

variable {ps : List HostPromise} {entry : String} {input : GraphInput}
    {initial state : GraphState} {existing : List String} {requests : List Operation}
    {spec : CallbackStartup.Spec} {actual : Except String Program}

/-- The names in the callback proof are those from the emitter's single
renamed part. Both namespaces must resolve the configured alias, even when
the graph scan chose a different name for the registered function. Each
Boolean prefix starts at the respective startup result. For a guarded
writer, both programs support fresh calls from the caught string throw. -/
def Pair (v : Validated state spec) (source output : Program) : Prop :=
  let e := v.evidence
  let c := e.checked
  let d : Display := [(c.scalar, c.printed)]
  presentation state = .ok (c.scalar, c.printed) ∧
  d.render c.scalar ≠ Display.render [] c.scalar ∧
  d.render c.key = Display.render [] c.key ∧
  e.site.env.vars.lookup e.site.arg = some c.fnCell ∧
  c.closed.vars.lookup c.scalar.spelling = some c.cell ∧
  e.snapshot.env.vars.lookup e.snapshot.source = some c.cell ∧
  ∀ n, (∀ bits, v.Observed source [] n bits ∧ v.Observed output d n bits) ∧
    e.derived.Observations v.delivery [] n ∧ e.derived.Observations v.delivery d n

/-- Replay original ordinals on the decoded files, and execute the program
obtained by reinstalling the checked template registry in those same files. -/
theorem integrated
    (initialized : GraphState.init ps entry input = .ok initial)
    (accepted : applyAll (·.apply · existing) initial requests = .ok state)
    (v : Validated state spec) (read : state.Readback false actual) :
    PlacementIntent.Verified initial.before input.widths (requests.flatMap Operation.moveOps) actual ∧
    ∃ candidate, reinstall actual state.templates = .ok candidate ∧
      Pair v initial.installed candidate := by
  let e := v.evidence
  let c := e.checked
  have placed := GraphState.applyAll_placement initialized accepted
  refine ⟨placed.readback read.decoded, _, read.installed, c.table, c.rendered.1, c.rendered.2,
    e.site.target, c.capture, e.snapshot.fromLive, ?_⟩
  intro n
  obtain ⟨_, _, _, _, _, _, _, left, right⟩ := e.fromLog accepted v.delivery v.route n
  rw [← (GraphState.applyAll_context accepted).1]
  exact ⟨v.observeBoth n, left, right⟩

/-- The atomic run, also obtained by replaying a pinned keep-going log. -/
@[expose] def Accepted (ps : List HostPromise) (entry : String) (input : GraphInput)
    (requests : List Operation) (existing : List String) (keepGoing : Bool) (state : GraphState) : Prop :=
  keepGoing = false → ∃ initial, GraphState.init ps entry input = .ok initial ∧
    applyAll (·.apply · existing) initial requests = .ok state

/-- Both protocols compare the original program with the reinstalled output
of the entire accepted log. Placement counts every move inside a batch.
Only the keep-going pin check restricts the shape of the selected log. -/
@[expose] def PublishedLog (ps : List HostPromise) (entry : String) (input : GraphInput)
    (requests : List Operation) (existing : List String) (keepGoing : Bool)
    (state : GraphState) (actual : Except String Program) (compare : Program → Program → Prop) : Prop :=
  keepGoing = false →
    ∃ initial, GraphState.init ps entry input = .ok initial ∧
      applyAll (·.apply · existing) initial requests = .ok state ∧
      PlacementIntent.Verified initial.before input.widths (requests.flatMap Operation.moveOps) actual ∧
      ∃ candidate, reinstall actual state.templates = .ok candidate ∧
        compare initial.installed candidate

theorem Accepted.published {keepGoing}
    (log : Accepted ps entry input requests existing keepGoing state)
    (v : Validated state spec) (read : state.Readback false actual) :
    PublishedLog ps entry input requests existing keepGoing state actual (Pair v) := by
  intro strict
  obtain ⟨initial, initialized, accepted⟩ := log strict
  exact ⟨initial, initialized, accepted, integrated initialized accepted v read⟩

/-- One-based source-log positions, in the order used for the CLI report.
The selected operations are never inferred from the emitted names. -/
@[expose] def selectIds (requests : List Operation) (ids : List Nat) : List Operation :=
  ids.filterMap fun n => requests[n - 1]?

/-- Only admit a move followed by a rename. In particular, a refused
operation cannot be silently substituted for an accepted operation. -/
structure Pinned (requests : List Operation) (refused : List LogRefusal) (ids : List Nat) : Prop where
  exactIds : ids = acceptedNumbers requests.length refused
  shape : ∃ request : CallbackRequest, selectIds requests ids = request.operations

def pin (requests : List Operation) (refused : List LogRefusal) (ids : List Nat) :
    Except String (PLift (Pinned requests refused ids)) := do
  if same : ids = acceptedNumbers requests.length refused then
    match shape : selectIds requests ids with
    | [.batch [move] rows .checked, .rename rename] =>
      if target : (move.importOrder matches .declared _) = true then
        if source : (rows.lookup move.source).isSome = true then
          return ⟨same, ⟨move, rows, rename, target, source⟩, shape⟩
      throw "callback move requires declared source and target import lists"
    | _ => throw "accepted callback log must be one move followed by one rename"
  else throw "callback accepted IDs differ from the checked operation log"

variable {refused : List LogRefusal} {ids : List Nat}

/-- The actual leveled keep-going fold, including its refusal records.
The CLI's selected operations replay strictly on the very same input. -/
@[expose] def Ran (ps : List HostPromise) (entry : String) (input : GraphInput)
    (requests : List Operation) (existing : List String) (refused : List LogRefusal) (state : GraphState) : Prop :=
  ∃ initial levels, GraphState.init ps entry input = .ok initial ∧
    applyKeepGoing (leveled (·.layout.strength) (·.apply · existing)) (initial, #[]) requests =
      ((state, levels), refused)

theorem Ran.replay (run : Ran ps entry input requests existing refused state)
    (pinned : Pinned requests refused ids) :
    Accepted ps entry input (selectIds requests ids) existing false state := by
  obtain ⟨initial, _, initialized, checked⟩ := run
  intro _
  rw [pinned.exactIds]
  exact ⟨initial, initialized, GraphState.applyAll_accepted (applyKeepGoing_replay checked)⟩

/-- Strict replay determines the decoded program and every part's name
map, including the table used by the callback display proof. -/
def Files (ps : List HostPromise) (entry : String) (input : GraphInput) (requests : List Operation)
    (existing : List String) (ids : List Nat) (state : GraphState) (actual : Except String Program) : Prop :=
  ∃ initial, GraphState.init ps entry input = .ok initial ∧
    applyAll (·.apply · existing) initial (selectIds requests ids) = .ok state ∧
    ∀ replay, applyAll (·.apply · existing) initial (selectIds requests ids) = .ok replay →
      actual = .ok replay.checked.program ∧ replay.parts.map (·.renames) = state.parts.map (·.renames) ∧
      presentation replay = presentation state

theorem Ran.files (run : Ran ps entry input requests existing refused state)
    (pinned : Pinned requests refused ids) (read : state.Readback false actual) :
    Files ps entry input requests existing ids state actual := by
  obtain ⟨initial, initialized, strict⟩ := run.replay pinned rfl
  refine ⟨initial, initialized, strict, fun replay same => ?_⟩
  cases Except.ok.inj (same.symm.trans strict)
  exact ⟨read.decoded, rfl, rfl⟩

end EsmSplit.Approaches.Operations.OrderedDelivery

end
