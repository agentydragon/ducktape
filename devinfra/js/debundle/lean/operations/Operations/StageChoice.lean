module

public import Operations.SelectedReceipt
public import Operations.SelectorReadback

public section
namespace EsmSplit.Approaches.Operations.StageChoice

open Resolved SelectorReadback CoreJS ModuleFiles

/-- Evidence that an ordered alternate cannot displace the ordinary success.
Equivalent requests may have different step boundaries. -/
inductive Gate (s : GraphState) (chunks : List ChunkPlacement) (steps : List Step)
    (batch : Operation) : Type
  | absent : sourceOrder? s [] chunks steps = none → Gate s chunks steps batch
  | equivalent {p parts} : sourceOrder? s [] chunks steps = some (p,parts) →
      Step.batch [p] = batch → Gate s chunks steps batch
  | missed {p parts} : sourceOrder? s [] chunks steps = some (p,parts) →
      (∀ r ls, execute s [] false [p] = .ok (r,ls) → r.state.startupUnits ≠ s.startupUnits) →
      Gate s chunks steps batch

/-- Inspect the alternate gate only. An equivalent batch needs no execution. -/
def gate (s : GraphState) (chunks : List ChunkPlacement) (steps : List Step) (ms rows order) :
    Except String (Gate s chunks steps (.batch ms rows order)) := do
  match offered : sourceOrder? s [] chunks steps with
  | none => return .absent offered
  | some (p, parts) =>
    match op : Step.batch [p] with
    | .batch ms' rows' order' =>
      if eq : (ms', rows', order') = (ms, rows, order) then
        return .equivalent offered (by cases eq; exact op)
    | _ => pure ()
    match alt : execute s [] false [p] with
    | .error _ => return .missed offered (by intro r ls ok; simp [alt] at ok)
    | .ok (r,ls) =>
      if miss : r.state.startupUnits ≠ s.startupUnits then
        return .missed offered (by intro r' ls' ok; rw [alt] at ok; cases ok; exact miss)
      else throw "distinct ordered proposal requires the outer ordered-success branch"

/-- The permission returned by a successful staging callback. Its inputs are
the actual decoded tree, its inspection and the original resolved steps. -/
structure Bound {s : GraphState} (chunks : List ChunkPlacement) (steps : List Step)
    (ms rows order) (a : BatchAttempt s) {ps input tree w fuel}
    (run : InstalledStartup.Receipt ps input s (PreparedReadback.view s a.parts) tree w fuel) : Prop where
  nonempty : steps ≠ []
  operation : Step.batch steps = .batch ms rows order
  ordinary : Nonempty (Gate s chunks steps (.batch ms rows order))
  seen : s.inspectBatch [] ms rows order false = .ok a
  full : a.resume.get = .ok .allOutcomes
  checkpoints : ∀ n, beforeJobs w (PreparedReadback.view s a.parts).startupDisplay n s.installed =
    beforeJobs w (PreparedReadback.view s a.parts).startupDisplay n a.candidate
  physical : PreparedReadback.Evidence input s a.parts a.program tree

end EsmSplit.Approaches.Operations.StageChoice
end
