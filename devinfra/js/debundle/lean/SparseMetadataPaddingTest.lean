module

public import SparseMetadataTest
public import EsmSplit.CoreJS.EvalFuel

public section

/-! Counterexamples for the depth-indexed move contract that still consumes this result. -/

open CoreJS CoreJS.LinkedBehavior

namespace SparseMetadataExamples

set_option maxRecDepth 16000
set_option maxHeartbeats 4000000
attribute [local cbv_opaque] builtins
attribute [local cbv_eval] List.mergeSort_singleton List.mergeSort_pair String.intercalate_singleton

/-- Reordering the read before the write changes the host-visible trace. -/
theorem wrong_order_observed :
    output (runProgram World.probe [] 32 source) = #["true"] ∧
      output (runProgram World.probe [] 32 reversed) = #["undefined"] := by
  constructor <;> cbv

/-- The same public export aliases the same cell despite the full-state mismatch. -/
theorem terminal_exports (w : World) :
    exports w terminalSparse = some [("x", ⟨1, 0⟩)] ∧
      exports w terminalPadded = some [("x", ⟨1, 0⟩)] := by
  constructor <;> cbv

/-- Padding the final ordinal changes heap and cell region counts even though
it declares nothing and the surviving x cell keeps its original address. -/
theorem terminal_region_counterexample :
    runProgram World.probe [] 8 terminalSparse = .ok () (terminalState 1) ∧
      runProgram World.probe [] 8 terminalPadded = .ok () (terminalState 2) ∧
      (terminalState 1).heap.size = 2 ∧
      (terminalState 2).heap.size = 3 ∧
      (terminalState 1).cellAt ⟨1, 0⟩ = (terminalState 2).cellAt ⟨1, 0⟩ := by
  constructor
  · cbv
  · constructor
    · cbv
    · constructor
      · cbv
      · constructor <;> cbv

/-- The actual normal-completion relation used by the move theorem cannot
transfer unchanged between these programs: its final state is the full state. -/
theorem terminal_normal_transfer_fails :
    ¬(∀ final : State World.probe,
        Ends World.probe [] terminalSparse (.ok () final) ↔
          Ends World.probe [] terminalPadded (.ok () final)) := by
  intro transfer
  have left : Ends World.probe [] terminalSparse (.ok () (terminalState 1)) :=
    ⟨8, terminal_region_counterexample.1, by simp⟩
  have right : Ends World.probe [] terminalPadded (.ok () (terminalState 2)) :=
    ⟨8, terminal_region_counterexample.2.1, by simp⟩
  have both := Ends.unique ((transfer (terminalState 1)).mp left) right
  have sizes :=
    congrArg
      (fun r : Res World.probe Unit =>
        match r with
        | .ok _ state => state.heap.size
        | _ => 0)
      both
  simp [terminalState, initialState] at sizes

/-- Exact fuel is also not invariant: an empty block needs more than one step. -/
theorem terminal_fuel_counterexample :
    runProgram World.probe [] 1 terminalSparse = .ok () (terminalState 1) ∧
      runProgram World.probe [] 1 terminalPadded = .fuel := by
  constructor <;> cbv

/-- Link-time function allocation and its recursive capture keep their cell
and object addresses, while the trailing padding still adds a region. -/
theorem hoisted_region_counterexample :
    hoistedShape (runProgram World.probe [] 8 (hoisted false)) = some (2, 1, 0, some ⟨1, 0⟩) ∧
      hoistedShape (runProgram World.probe [] 8 (hoisted true)) = some (3, 1, 0, some ⟨1, 0⟩) := by
  constructor <;> cbv

/-- An opaque failure occurs before the pad but retains the differing initial
region layout, including the host's state after a throwing request. -/
theorem abrupt_region_counterexamples :
    unknownShape (runProgram World.probe [] 16 (opaqueProgram false)) = some (2, 1) ∧
      unknownShape (runProgram World.probe [] 16 (opaqueProgram true)) = some (3, 1) ∧
      throwShape (runProgram throwingWorld [] 16 (opaqueProgram false)) = some (2, 1, 1) ∧
      throwShape (runProgram throwingWorld [] 16 (opaqueProgram true)) = some (3, 1, 1) := by
  constructor
  · cbv
  · constructor
    · cbv
    · constructor <;> cbv

end SparseMetadataExamples
