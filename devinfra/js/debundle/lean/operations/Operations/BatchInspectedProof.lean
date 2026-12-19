module

public import Operations.BatchSelection
import all Operations.BatchSelection
import all Operations.Graph
import all Operations.Move

namespace EsmSplit.Approaches.Operations.BatchSelection

open CoreJS.LinkedBehavior

variable {s : GraphState} {existing : List String} {moves : List MoveOperation}
  {rows : List (String × List String)} {order : BatchOrder}

/-- The offered graph carries the inspected parts, or the same refusal. -/
public def Reflects (a : BatchAttempt s) (r : Except Refusal GraphState) : Prop :=
  a.resume.get = r.map (·.layout.strength) ∧ ∀ next, r = .ok next → next.parts = a.parts

private theorem reflects_check {a : BatchAttempt s} {flag ids}
    (seen : s.inspectBatch existing moves rows order flag = .ok a)
    (plan : s.planBatch s.parts existing moves rows order flag = .ok (a.parts, ids)) :
    Reflects a (s.checkBatch moves order (a.parts, ids)) := by
  constructor
  · simpa only [GraphState.batchVerdict, plan, bind, Except.bind] using (GraphState.inspectBatch_checked seen).2.2
  · intro next checked
    obtain ⟨_, _, rfl, _⟩ := GraphState.checkBatch_checked checked
    rfl

/-- The missing graph API fact: inspect both plans once; recover the actual
offers, including the equal-order gate, without assuming which one wins. -/
public theorem inspected_offers {first retry combine} (h : s.BatchOffers existing moves rows order first retry combine)
    {p k} (hp : s.inspectBatch existing moves rows order false = .ok p)
    (hk : s.inspectBatch existing moves rows order true = .ok k) :
    Reflects p first ∧ combine = combined ∧ ∃ retained, Reflects k retained ∧
      retry () = (if retryGate order p k then some retained else none) := by
  obtain ⟨pp, i, pi⟩ := GraphState.inspectBatch_parts hp
  obtain ⟨kp, j, kj⟩ := GraphState.inspectBatch_parts hk
  obtain ⟨rfl, offers⟩ := h
  rw [pi] at offers
  obtain ⟨rfl, rfl⟩ := offers
  refine ⟨reflects_check hp pi, rfl, _, reflects_check hk kj, ?_⟩
  change p.program = s.together p.parts at pp
  change k.program = s.together k.parts at kp
  simp only [kj, retryGate, pp, kp]
  by_cases ho : order = .preserve <;>
    by_cases he : (s.together k.parts).evalOrder = (s.together p.parts).evalOrder <;> simp [ho, he]

/-- Two successful preparations suffice. Neither a chosen label nor a
successful application appears among the premises. -/
public theorem inspected_decision {p k} (hp : s.inspectBatch existing moves rows order false = .ok p)
    (hk : s.inspectBatch existing moves rows order true = .ok k) :
    Agrees s existing moves rows order p k (decision order p k) := by
  obtain ⟨first, retry, combine, offers⟩ := s.batchOffers existing moves rows order
  obtain ⟨⟨pv, partsP⟩, rfl, retained, ⟨kv, partsK⟩, gate⟩ := inspected_offers offers hp hk
  have success (tag : Bool) (next : GraphState)
      (h : tagged first retry combined = .ok (tag, next))
      (parts : next.parts = (if tag then k else p).parts) :
      Agrees s existing moves rows order p k (.ok (tag, next.layout.strength)) := by
    have picked : Picked s existing moves rows order (.ok (tag, next)) := ⟨_, _, _, offers, h⟩
    exact ⟨next, picked, (erase picked).symm, parts, rfl⟩
  have refused (why : Refusal) (h : tagged first retry combined = .error why) :
      Agrees s existing moves rows order p k (.error why) := by
    have picked : Picked s existing moves rows order (.error why) := ⟨_, _, _, offers, h⟩
    exact ⟨picked, refused_iff.mp picked⟩
  cases hf : first with
  | error e =>
    cases hg : retryGate order p k with
    | false =>
      simpa [decision, pv, hf, hg, Except.map] using
        refused e (by simp [tagged, preferRequests, hf, gate, hg, Except.map])
    | true =>
      cases hr : retained with
      | error f =>
        simpa [decision, pv, hf, hg, kv, hr, Except.map] using
          refused (combined e f) (by simp [tagged, preferRequests, hf, gate, hg, hr, Except.map])
      | ok b =>
        simpa [decision, pv, hf, hg, kv, hr, Except.map] using
          success true b (by simp [tagged, preferRequests, hf, gate, hg, hr, Except.map]) (partsK b hr)
  | ok a =>
    have plain := success false a
    cases hg : retryGate order p k <;> cases hr : retained with
    | error f =>
      by_cases full : a.layout.strength = .allOutcomes <;>
        simpa [decision, pv, hf, hg, kv, hr, full, Except.map] using
          plain (by simp [tagged, preferRequests, hf, gate, hg, hr, full, Except.map]) (partsP a hf)
    | ok b =>
      by_cases full : a.layout.strength = .allOutcomes <;>
        by_cases tie : a.layout.strength.meet b.layout.strength = b.layout.strength <;>
          first
          | simpa [decision, pv, hf, hg, kv, hr, full, tie, Except.map] using
              plain (by simp [tagged, preferRequests, hf, gate, hg, hr, full, tie, Except.map]) (partsP a hf)
          | simpa [decision, pv, hf, hg, kv, hr, full, tie, Except.map] using
              success true b (by simp [tagged, preferRequests, hf, gate, hg, hr, full, tie, Except.map]) (partsK b hr)

end EsmSplit.Approaches.Operations.BatchSelection
