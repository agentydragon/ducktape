module

public import Operations.ReachedBatch
public import Operations.PairedComparison
import all Operations.ReachedBatch
import all Operations.BatchSelection
import all Operations.Move
import all Operations.Graph
import all Operations.Schedule
import all EsmSplit.CoreJS.LinkedPivotCertificate

namespace EsmSplit.Approaches.Operations.BatchSelection.OfferTree

open CoreJS CoreJS.LinkedBehavior

public structure Batch where
  existing : List String
  moves : List MoveOperation
  rows : List (String × List String)
  order : BatchOrder

/-- Retain the successful alternative, including the exact plan, linked pair
and export gate. The equations are erased; projecting them does not rerun a check. -/
public structure Accepted (s : GraphState) (b : Batch) where
  flag : Bool
  a : MotionAttempt s
  seen : s.observeBeforeMotion b.existing b.moves b.rows b.order flag = .ok a
  cert : PairedComparison.Certified s a.candidate
  certified : PairedComparison.certify s a.pair a.checkExports = .ok cert

public structure Cell (α : Type) where
  original : Thunk (Reached.Check Unit)
  alternative : Thunk (Except Refusal α)
  /-- Diagnostic only. Kept lazy even when the checker has already selected a winner. -/
  effective : Thunk (Option (List HostPromise))

public inductive Gate (α : Type) where
  | preserve | equalOrder | planFailed (why : Refusal) | offered (a : Cell α)

public inductive Tree (α : Type) where
  | prepareFailed (why : Refusal) | planFailed (why : Refusal)
  | ready (first : Cell α) (kept : Thunk (Gate α))

private def onOk (r : Except Refusal α) (bad : Refusal → β) (good : ∀ x, r = .ok x → β) : β :=
  match r with
  | .error why => bad why
  | .ok x => good x rfl

private theorem onOk_ok {r : Except Refusal α} (h : r = .ok x) (bad good) :
    @onOk α β r bad good = good x h := by subst r; rfl

private theorem onOk_error {r : Except Refusal α} (h : r = .error e) (bad good) :
    @onOk α β r bad good = bad e := by subst r; rfl

private def early (why : Refusal) : Cell α :=
  ⟨Thunk.mk fun _ => .beforeLink why, Thunk.mk fun _ => .error why, Thunk.mk fun _ => none⟩

private def attempt (s : GraphState) (b : Batch) (p : BatchPlan) (prep : PreparedLayout s) : MotionAttempt s :=
  ⟨prep.parts, prep.program, prep.candidate, prep.pair, prep.exportGate b.order p.2,
    Thunk.mk fun _ => (prep.resume b.order p.2).map (·.layout.strength)⟩

private theorem attempt_seen (s : GraphState) (b : Batch) (flag : Bool) (p : BatchPlan)
    (hp : s.planBatch s.parts b.existing b.moves b.rows b.order flag = .ok p)
    {prep} (hl : s.preparePlanned b.moves b.order p = .ok prep) :
    s.observeBeforeMotion b.existing b.moves b.rows b.order flag = .ok (attempt s b p prep) := by
  obtain ⟨parts, ids⟩ := p
  simp [GraphState.observeBeforeMotion, GraphState.prepareInspection, hp, hl, attempt, bind, Except.bind,
    pure, Except.pure]

private def cell (s : GraphState) (b : Batch) (flag : Bool) (p : BatchPlan)
    (hp : s.planBatch s.parts b.existing b.moves b.rows b.order flag = .ok p) : Cell (Accepted s b) :=
  onOk (s.preparePlanned b.moves b.order p) early fun prep hl =>
    let a := attempt s b p prep
    let original := Thunk.mk fun _ =>
      Reached.Check.linked prep.parts () (prep.resume b.order p.2) (fun _ => Reached.resume_parts prep)
    let alternative := Thunk.mk fun _ =>
      onOk (PairedComparison.certify s a.pair a.checkExports) Except.error fun cert hc =>
        Except.ok ⟨flag, a, attempt_seen s b flag p hp hl, cert, hc⟩
    let effective := Thunk.mk fun _ =>
      let rows := OrderedMachine.scheduleRows prep.pair
      -- Apply the naming guard and the linked-row source-write filter to
      -- the actual source rows. This does not invoke either motion check.
      let ps := if (captureConflict? rows.before.full rows.after.full).isSome then
        s.promises.filter fun p => !(p matches .observations .. | .intrinsic .. | .unreplacedBinding ..)
        else s.promises
      let writes := writtenReads ps rows.before.full
      some (if writes.isEmpty then ps else (HostPromise.withoutReads writes ps).1)
    ⟨original, alternative, effective⟩

private def gate (s : GraphState) (b : Batch) (plan : Bool → Except Refusal BatchPlan)
    (hp : s.prepareBatch s.parts b.existing b.moves b.rows b.order = .ok plan) (p : BatchPlan) :
    Gate (Accepted s b) :=
  if b.order = .preserve then .preserve else
  onOk (plan true) Gate.planFailed fun k hk =>
    if (s.together k.1).evalOrder == (s.together p.1).evalOrder then .equalOrder else
    .offered (cell s b true k (by simpa [GraphState.planBatch, hp, bind, Except.bind] using hk))

/-- Retain this tree to share preparation, the retained plan/link and both
independent verdict thunks between the two projections. -/
public def build (s : GraphState) (b : Batch) : Tree (Accepted s b) :=
  onOk (s.prepareBatch s.parts b.existing b.moves b.rows b.order) Tree.prepareFailed fun plan hp =>
    onOk (plan false) Tree.planFailed fun p hf =>
      .ready (cell s b false p (by simpa [GraphState.planBatch, hp, bind, Except.bind] using hf))
        (Thunk.mk fun _ => gate s b plan hp p)

private def originalGate : Gate α → Reached.Retry Unit
  | .preserve => .preserve
  | .equalOrder => .equalOrder
  | .planFailed e => .planFailed e
  | .offered k => .checked k.original.get

public def original : Tree α → Reached.Trace Unit
  | .prepareFailed e => .prepareFailed e
  | .planFailed e => .plainPlanFailed e
  | .ready p k =>
    let first := p.original.get
    .checked first (if Reached.full first.result then .full else originalGate k.get)

public inductive Path where
  | noPlain | full | preserve | equalOrder | planFailed | offered
  deriving DecidableEq, Repr

public structure Decision (α : Type) where
  path : Path
  result : Except Refusal α

/-- Every paired success carries a full-strength proof. A consumer can use
the winning certificate directly, without forcing the original motion thunk. -/
public def alternative : Tree (Accepted s b) → Decision (Accepted s b)
  | .prepareFailed e | .planFailed e => ⟨.noPlain, .error e⟩
  | .ready p k =>
    match p.alternative.get with
    | .ok w => ⟨.full, .ok w⟩
    | .error why =>
      let pick := fun r => preferRequests (fun _ : Accepted s b => .allOutcomes) combined (.error why) (fun _ => r)
      match k.get with
      | .preserve => ⟨.preserve, pick none⟩
      | .equalOrder => ⟨.equalOrder, pick none⟩
      | .planFailed e => ⟨.planFailed, pick (some (.error e))⟩
      | .offered a => ⟨.offered, pick (some a.alternative.get)⟩

private theorem cell_eq (s : GraphState) (b : Batch) (flag p hp) :
    (cell s b flag p hp).original.get = Reached.check s b.moves b.order flag p (fun _ _ _ _ => ()) := by
  cases hl : s.preparePlanned b.moves b.order p with
  | error => simp [cell, onOk_error hl, Reached.check, hl, early, Thunk.get]
  | ok => simp [cell, onOk_ok hl, Reached.check, hl, Thunk.get]

private theorem gate_eq (s : GraphState) (b : Batch) (plan hp p) :
    originalGate (gate s b plan hp p) = Reached.retry s b.moves b.order plan p (fun _ _ _ _ => ()) := by
  by_cases ho : b.order = .preserve
  · simp [gate, Reached.retry, ho, originalGate]
  · cases hk : plan true with
    | error => simp [gate, Reached.retry, ho, onOk_error hk, hk, originalGate]
    | ok k =>
      by_cases he : (s.together k.1).evalOrder = (s.together p.1).evalOrder <;>
        simp [gate, Reached.retry, ho, onOk_ok hk, hk, he, originalGate, cell_eq]

public theorem original_eq (s : GraphState) (b : Batch) :
    original (build s b) = Reached.observe s b.existing b.moves b.rows b.order (fun _ _ _ _ => ()) := by
  cases hp : s.prepareBatch s.parts b.existing b.moves b.rows b.order with
  | error => simp [build, onOk_error hp, Reached.observe, hp, original]
  | ok plan =>
    cases hf : plan false with
    | error => simp [build, onOk_ok hp, onOk_error hf, Reached.observe, hp, hf, original]
    | ok p =>
      simp only [build, onOk_ok hp, onOk_ok hf, Reached.observe, hp, hf, original, cell_eq]
      simp only [Thunk.get, gate_eq]

public theorem erase_result (s : GraphState) (b : Batch) :
    (original (build s b)).result.map Prod.snd = s.apply (.batch b.moves b.rows b.order) b.existing := by
  rw [original_eq]
  exact Reached.erase_result ..

public theorem offered_iff (p : Cell (Accepted s b)) (k : Thunk (Gate (Accepted s b))) :
    (alternative (.ready p k)).path = .offered ↔
      (∃ why, p.alternative.get = .error why) ∧ ∃ a, k.get = .offered a := by
  cases hf : p.alternative.get <;> cases hg : k.get <;> simp [alternative, hf, hg]

end EsmSplit.Approaches.Operations.BatchSelection.OfferTree
