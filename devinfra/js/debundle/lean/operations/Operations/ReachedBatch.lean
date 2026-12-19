module

public import Operations.BatchSelection
import all Operations.Graph
import all Operations.Move
import all Operations.BatchSelection

namespace EsmSplit.Approaches.Operations.BatchSelection.Reached

open CoreJS CoreJS.LinkedBehavior

/-- A client may inspect the very pair passed to the motion continuation. -/
public abbrev Visit (s : GraphState) (α : Type) :=
  Bool → (candidate : Program) → CheckedProbePair s.installed candidate → ExportGate s candidate → α

public inductive Check (α : Type) where
  | beforeLink (why : Refusal)
  | linked (parts : Array GraphPart) (note : α) (out : Except Refusal GraphState)
      (same : ∀ next, out = .ok next → next.parts = parts)

public def Check.result : Check α → Except Refusal GraphState
  | .beforeLink why => .error why
  | .linked _ _ out _ => out

public inductive Retry (α : Type) where
  | full | preserve | planFailed (why : Refusal) | equalOrder | checked (attempt : Check α)

public def Retry.offer : Retry α → Option (Except Refusal GraphState)
  | .planFailed e => some (.error e)
  | .checked a => some a.result
  | _ => none

public inductive Trace (α : Type) where
  | prepareFailed (why : Refusal)
  | plainPlanFailed (why : Refusal)
  | checked (plain : Check α) (retry : Retry α)

public def Trace.result : Trace α → Except Refusal (Bool × GraphState)
  | .prepareFailed e | .plainPlanFailed e => .error e
  | .checked p k => tagged p.result (fun _ => k.offer) combined

private theorem resume_parts {s : GraphState} (prep : PreparedLayout s) {order ids next}
    (h : prep.resume order ids = .ok next) : next.parts = prep.parts := by
  unfold PreparedLayout.resume at h
  cases v : prep.finish.mapError (batchRefusal order ids .other) with
  | error => simp [v, bind, Except.bind] at h
  | ok l =>
    simp only [v, bind, Except.bind, pure, Except.pure, Except.ok.injEq] at h
    cases h
    rfl

/-- Consume the settled plan once. The observer sees the original linked
pair and deferred export check, and the selector resumes the same layout. -/
private def check (s : GraphState) (moves : List MoveOperation) (order : BatchOrder)
    (flag : Bool) (plan : BatchPlan) (visit : Visit s α) : Check α :=
  match s.preparePlanned moves order plan with
  | .error why => .beforeLink why
  | .ok prep =>
    let note := visit flag prep.candidate prep.pair (prep.exportGate order plan.2)
    .linked prep.parts note (prep.resume order plan.2) (fun _ => resume_parts prep)

private theorem check_eq (s : GraphState) (moves order flag) (plan : BatchPlan) (visit : Visit s α) :
    (check s moves order flag plan visit).result = s.checkBatch moves order plan := by
  obtain ⟨parts, ids⟩ := plan
  cases ho : s.checkBatchOrder order parts with
  | error e => simp [check, GraphState.preparePlanned, Check.result, GraphState.checkBatch, ho, bind, Except.bind]
  | ok u =>
    cases u
    cases hp : s.beforeMotion parts moves with
    | error e => simp [check, GraphState.preparePlanned, Check.result, GraphState.checkBatch, GraphState.check, ho, hp,
                        bind, Except.bind, Except.mapError]
    | ok prep =>
      simpa only [check, GraphState.preparePlanned, ho, hp, bind, Except.bind, Except.mapError,
        pure, Except.pure, Check.result] using PreparedLayout.resume_eq ho hp (selected := ids)

private def full : Except Refusal GraphState → Bool
  | .error _ => false
  | .ok a => a.layout.strength == .allOutcomes

private def retry (s : GraphState) (moves : List MoveOperation) (order : BatchOrder) (plan : Bool → Except Refusal BatchPlan)
    (plain : BatchPlan) (visit : Visit s α) : Retry α :=
  if order = .preserve then .preserve else
  match plan true with
  | .error e => .planFailed e
  | .ok kept =>
    if (s.together kept.1).evalOrder == (s.together plain.1).evalOrder then .equalOrder
    else .checked (check s moves order true kept visit)

/-- Evaluate prepareBatch once. The retained plan is requested only after
a sub-full success or a refusal, and its check only after the order gate. -/
public def observe (s : GraphState) (existing : List String) (moves : List MoveOperation)
    (rows : List (String × List String)) (order : BatchOrder) (visit : Visit s α) : Trace α :=
  match s.prepareBatch s.parts existing moves rows order with
  | .error e => .prepareFailed e
  | .ok plan =>
    match plan false with
    | .error e => .plainPlanFailed e
    | .ok plain =>
      let first := check s moves order false plain visit
      .checked first (if full first.result then .full else retry s moves order plan plain visit)

private theorem skip_full {first : Except Refusal GraphState} (h : full first = true) (k k' combine) :
    tagged first k combine = tagged first k' combine := by
  cases first with
  | error => simp [full] at h
  | ok x =>
    have rank : x.layout.strength = .allOutcomes := by simpa [full] using h
    simp [tagged, preferRequests, Except.map, rank]

/-- No inspection, successful preparation or caller-selected branch is assumed. -/
public theorem picked (s : GraphState) (existing moves rows order) (visit : Visit s α) :
    Picked s existing moves rows order (observe s existing moves rows order visit).result := by
  obtain ⟨first, offered, combine, offers⟩ := s.batchOffers existing moves rows order
  refine ⟨_, _, _, offers, ?_⟩
  obtain ⟨rfl, h⟩ := offers
  cases prep : s.prepareBatch s.parts existing moves rows order with
  | error e =>
    simp only [GraphState.planBatch, prep, bind, Except.bind] at h
    obtain ⟨rfl, rfl⟩ := h
    simp [observe, prep, Trace.result, tagged, preferRequests, Except.map]
  | ok plan =>
    cases pp : plan false with
    | error e =>
      simp only [GraphState.planBatch, prep, pp, bind, Except.bind] at h
      obtain ⟨rfl, rfl⟩ := h
      simp [observe, prep, pp, Trace.result, tagged, preferRequests, Except.map]
    | ok p =>
      simp only [GraphState.planBatch, prep, pp, bind, Except.bind] at h
      obtain ⟨rfl, rfl⟩ := h
      simp only [observe, prep, pp, Trace.result, check_eq]
      by_cases hf : full (s.checkBatch moves order p) = true
      · simp only [hf, ite_true]
        apply skip_full hf
      · simp only [hf]
        congr 1
        funext u
        by_cases ho : order = .preserve
        · simp [ho, retry, Retry.offer]
        · cases hk : plan true with
          | error => simp [ho, retry, Retry.offer, hk]
          | ok k =>
            by_cases he : (s.together k.1).evalOrder = (s.together p.1).evalOrder <;>
              simp [ho, retry, Retry.offer, hk, he, check_eq]

public theorem erase_result (s : GraphState) (existing moves rows order) (visit : Visit s α) :
    (observe s existing moves rows order visit).result.map Prod.snd = s.apply (.batch moves rows order) existing :=
  erase (picked s existing moves rows order visit)

/-- A receipt belongs only to a callback that ran and whose continuation succeeded. -/
public def Check.receipt : Check α → Option (Array GraphPart × α × Strength)
  | .linked parts note (.ok n) _ => some (parts, note, n.layout.strength)
  | _ => none

public def Trace.receipt : Trace α → Bool → Option (Array GraphPart × α × Strength)
  | .checked plain _, false => plain.receipt
  | .checked _ (.checked k), true => k.receipt
  | _, _ => none

private theorem receipt_ok {a : Check α} {n} (ok : a.result = .ok n) :
    ∃ note, a.receipt = some (n.parts, note, n.layout.strength) := by
  cases a with
  | beforeLink => contradiction
  | linked parts note out same =>
    change out = .ok n at ok
    subst out
    exact ⟨note, by simp [Check.receipt, same n rfl]⟩

/-- The selected tag identifies a reached callback on the exact winning parts
and strength, even when the candidate programs do not distinguish attempts. -/
public theorem winner_receipt {t : Trace α} {tag next} (ok : t.result = .ok (tag, next)) :
    ∃ note, t.receipt tag = some (next.parts, note, next.layout.strength) := by
  cases t with
  | prepareFailed => contradiction
  | plainPlanFailed => contradiction
  | checked p k =>
    change tagged p.result _ combined = .ok (tag, next) at ok
    rcases preferRequests_checked ok with plain | kept
    · cases hp : p.result with
      | error => simp [hp, Except.map] at plain
      | ok n =>
        simp only [hp, Except.map, Except.ok.injEq, Prod.mk.injEq] at plain
        obtain ⟨rfl, rfl⟩ := plain
        exact receipt_ok hp
    · cases k with
      | checked a =>
        cases hk : a.result with
        | error => simp [Retry.offer, hk, Except.map] at kept
        | ok n =>
          simp only [Retry.offer, hk, Option.map_some, Except.map, Option.some.injEq,
            Except.ok.injEq, Prod.mk.injEq] at kept
          obtain ⟨rfl, rfl⟩ := kept
          exact receipt_ok hk
      | full | preserve | equalOrder | planFailed => simp [Retry.offer, Except.map] at kept

end EsmSplit.Approaches.Operations.BatchSelection.Reached
