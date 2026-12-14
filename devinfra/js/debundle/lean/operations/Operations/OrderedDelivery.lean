module

public import Operations.CallbackStartup

public section

namespace EsmSplit.Approaches.Operations.OrderedDelivery

open CoreJS CoreJS.LinkedBehavior DisplayMove CallbackStartup

variable {ps : List HostPromise} {entry : String} {input : GraphInput}
    {initial state : GraphState} {existing : List String} {move : MoveOperation}
    {rename : RenameOperation} {spec : CallbackStartup.Spec} {actual : Except String Program}

/-- The names in the callback proof are those from the emitter's single
renamed part. Both namespaces must resolve the configured alias, even when
the graph scan chose a different name for the registered function. -/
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
  ∀ n, v.Observed source [] n [] ∧ v.Observed output d n [] ∧
    e.derived.Observations v.delivery [] n ∧ e.derived.Observations v.delivery d n

/-- Replay original ordinals on the decoded files, and execute the program
obtained by reinstalling the checked template registry in those same files. -/
theorem integrated
    (initialized : GraphState.init ps entry input = .ok initial)
    (accepted : applyAll (·.apply · existing) initial [.move move, .rename rename] = .ok state)
    (v : Validated state spec) (read : state.Readback false actual) :
    PlacementIntent.Verified initial.before input.widths
      ([Operation.move move, .rename rename].flatMap Operation.moveOps) actual ∧
    ∃ candidate, (actual >>= (LinkedInput.installTemplates · state.templates)) = .ok candidate ∧
      Pair v initial.installed candidate := by
  let e := v.evidence
  let c := e.checked
  have placed := GraphState.applyAll_placement initialized accepted
  have linked := e.fromLog accepted v.delivery v.route
  obtain ⟨changed, _, argument, captured, copied, _⟩ := linked 0
  have distinct : c.key ≠ c.scalar := fun eq => c.distinct (congrArg DisplayKey.spelling eq)
  refine ⟨placed.readback read.decoded, _, read.installed, c.table, changed, ?_, argument, captured, copied, ?_⟩
  · unfold c e at distinct
    simp [Display.render, List.lookup, beq_eq_false_iff_ne.mpr distinct]
  intro n
  obtain ⟨_, _, _, _, _, start, _, left, right⟩ := linked n
  refine ⟨?_, (v.readback read _ read.installed n []).1, left, right⟩
  obtain ⟨_, _, final, _, steps, ready⟩ := (v.sequence n []).2.1
  change final = v.evidence.derived.done v.delivery [] at steps
  subst final
  refine ⟨?_, start, _, rfl, rfl, ?_, ?_, ?_, ?_⟩
  · have links := GraphState.applyAll_orderedLinks accepted c.ordered
    obtain ⟨names, output, src, dest, perm⟩ := links.sameExports (world spec)
    obtain ⟨before, after, old, matched, same⟩ := (state.orderedLinks c.ordered).sameExports (world spec)
    rw [exports, link_from_probe c.link (world spec) [], readExports, c.resolved] at old
    cases old
    rw [dest] at matched
    cases matched
    obtain ⟨pair, _⟩ := links
    exact ⟨names, published_of_exports pair.before [] src,
      perm.mem_iff.mpr (same.mem_iff.mp (lookup_mem v.argument)),
      perm.mem_iff.mpr (same.mem_iff.mp c.exported)⟩
  · simp [fromW, ready.held]
  · simp only [readCell, M.bind_apply, getState, ready.saved]; rfl
  · simp only [readCell, M.bind_apply, getState, ready.live]; rfl
  · simp only [readCell, M.bind_apply, getState, ready.snapshot]; rfl

/-- Proof retained by the strict source-log path. No claim about a
keep-going subset or a different log shape is needed here. -/
@[expose] def Accepted (ps : List HostPromise) (entry : String) (input : GraphInput)
    (requests : List Operation) (existing : List String) (keepGoing : Bool) (state : GraphState) : Prop :=
  keepGoing = false → ∃ initial, GraphState.init ps entry input = .ok initial ∧
    applyAll (·.apply · existing) initial requests = .ok state

def PublishedLog (ps : List HostPromise) (entry : String) (input : GraphInput)
    (requests : List Operation) (existing : List String) (keepGoing : Bool)
    (v : Validated state spec) (actual : Except String Program) : Prop :=
  keepGoing = false → ∀ move rename, requests = [.move move, .rename rename] →
    ∃ initial, GraphState.init ps entry input = .ok initial ∧
      applyAll (·.apply · existing) initial requests = .ok state ∧
      PlacementIntent.Verified initial.before input.widths (requests.flatMap Operation.moveOps) actual ∧
      ∃ candidate, (actual >>= (LinkedInput.installTemplates · state.templates)) = .ok candidate ∧
        Pair v initial.installed candidate

theorem Accepted.published {requests keepGoing}
    (log : Accepted ps entry input requests existing keepGoing state)
    (v : Validated state spec) (read : state.Readback false actual) :
    PublishedLog ps entry input requests existing keepGoing v actual := by
  intro strict move rename shape
  subst requests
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
  shape : ∃ move rename, selectIds requests ids = [.move move, .rename rename]

def pin (requests : List Operation) (refused : List LogRefusal) (ids : List Nat) :
    Except String (PLift (Pinned requests refused ids)) := do
  if same : ids = acceptedNumbers requests.length refused then
    match shape : selectIds requests ids with
    | [.move move, .rename rename] => return ⟨same, move, rename, shape⟩
    | _ => throw "accepted callback log must be one move followed by one rename"
  else throw "callback accepted IDs differ from the checked operation log"

variable {requests : List Operation} {refused : List LogRefusal} {ids : List Nat}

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
