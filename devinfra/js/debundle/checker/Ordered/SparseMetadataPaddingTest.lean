module

public import Checker.Ordered.SparseMetadataTest
public import CoreJS.Machine.Job

public section

/-! Counterexamples for padding a sparse machine schedule with empty blocks. -/

open CoreJS CoreJS.LinkedBehavior CoreJS.Machine.Suspending

namespace SparseMetadataExamples

set_option maxRecDepth 16000
set_option maxHeartbeats 600000
attribute [local cbv_opaque] builtins
attribute [local cbv_eval] List.mergeSort_singleton List.mergeSort_pair String.intercalate_singleton

private def envX : Env := ⟨[("x", ⟨1, 0⟩)], .undef, none⟩

private def small : CheckedLink terminalSparse World.probe [] :=
  ⟨[(⟨"main.mjs", [], [(0, .varDecl "x")],
    [{ publicName := "x", localName := "x" }]⟩, envX)], terminalState 1, by cbv⟩

private def padded : CheckedLink terminalPadded World.probe [] :=
  ⟨[(⟨"main.mjs", [], [(0, .varDecl "x"), (1, .block [])],
    [{ publicName := "x", localName := "x" }]⟩, envX)], terminalState 2, by cbv⟩

private theorem finish {p : Program} {w : World} (link : CheckedLink p w []) (n : Nat) {t : State w}
    (run : Machine.runUnits n (unitsOf link.linked) link.ready = .ok () t)
    (jobs : t.jobs = .empty) (clean : t.microtaskErrors = #[]) :
    Machine.runProgram w [] n p = .ok () t := by
  simp only [Machine.runProgram, M.bind_apply, link.equation, run]
  rw [Machine.drainJobs_of_empty jobs]
  simp [Machine.finishCheckpoint, clean]

private theorem varOnly (n : Nat) (s : State World.probe) :
    Machine.runUnits (n+2) [(0, .varDecl "x", envX)] s = .ok () {s with region := 0} := by
  rfl

private theorem plusBlock (n : Nat) (s : State World.probe) :
    Machine.runUnits (n+3) [(0, .varDecl "x", envX), (1, .block [], envX)] s =
      .ok () {s with region := 0} := by
  rfl

private theorem twoTicks (s : State World.probe) :
    Machine.runUnits 2 [(0, .varDecl "x", envX), (1, .block [], envX)] s = .fuel := by
  rfl

theorem terminal_fuel_counterexample :
    Machine.runProgram World.probe [] 2 terminalSparse = .ok () (terminalState 1) ∧
      Machine.runProgram World.probe [] 2 terminalPadded = .fuel := by
  constructor
  · exact finish small 2 (varOnly 0 _) rfl rfl
  · have run : Machine.runUnits 2 (unitsOf padded.linked) padded.ready = .fuel := twoTicks _
    simp only [Machine.runProgram, M.bind_apply, padded.equation, run]

/-- The same public export aliases the same cell despite the full-state mismatch. -/
theorem terminal_exports (w : World) :
    exports w terminalSparse = some [("x", ⟨1, 0⟩)] ∧
      exports w terminalPadded = some [("x", ⟨1, 0⟩)] := by
  constructor <;> cbv

/-- Padding the final ordinal changes heap and cell region counts even though
it declares nothing and the surviving x cell keeps its original address. -/
theorem terminal_region_counterexample :
    Machine.runProgram World.probe [] 8 terminalSparse = .ok () (terminalState 1) ∧
      Machine.runProgram World.probe [] 8 terminalPadded = .ok () (terminalState 2) ∧
      (terminalState 1).heap.size = 2 ∧
      (terminalState 2).heap.size = 3 ∧
      (terminalState 1).cellAt ⟨1, 0⟩ = (terminalState 2).cellAt ⟨1, 0⟩ := by
  constructor
  · exact finish small 8 (varOnly 6 _) rfl rfl
  · constructor
    · exact finish padded 8 (plusBlock 5 _) rfl rfl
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
  change 2 = 3 at sizes
  contradiction

private def traceState : State World.probe :=
  { initialState World.probe 3 [] with cells := #[#[], #[⟨some .undef, true⟩], #[], #[]] }

private def traceLink : CheckedLink source World.probe [] :=
  ⟨[(sourceModule, envX)], traceState, by cbv⟩

private def reversedLink : CheckedLink reversed World.probe [] :=
  ⟨[({ sourceModule with body := [printX, declaration] }, envX)], traceState, by cbv⟩

private def logged (line : String) : State World.probe :=
  { traceState with cells := #[#[], #[⟨some (.bool true), true⟩], #[], #[]], out := #[line] }

private theorem recorded :
    Machine.runUnits 32 [(0, declaration.2, envX), (2, printX.2, envX)] traceState =
      .ok () (logged "true") := by
  have h : " ".intercalate ["true"] = "true" := by simp
  rw [← h]
  rfl

private theorem reordered :
    Machine.runUnits 32 [(2, printX.2, envX), (0, declaration.2, envX)] traceState =
      .ok () (logged "undefined") := by
  have h : " ".intercalate ["undefined"] = "undefined" := by simp
  rw [← h]
  rfl

/-- Reordering the read before the write changes the host-visible trace. -/
theorem wrong_order_observed :
    output (Machine.runProgram World.probe [] 32 source) = #["true"] ∧
      output (Machine.runProgram World.probe [] 32 reversed) = #["undefined"] := by
  rw [finish traceLink 32 recorded rfl rfl, finish reversedLink 32 reordered rfl rfl]
  exact ⟨rfl, rfl⟩

private def afterLink (p : Program) : State World.probe :=
  let s := initialState World.probe p.regions []
  match link p s with
  | .ok _ t => t
  | _ => s

private def fRow : Stmt := .funDecl (.mk (.fixed "f") .arrow false [] [.ret (.var "f")])
private def envF : Env := ⟨[("f", ⟨1, 0⟩)], .undef, none⟩

private def functionLink (pad : Bool) : CheckedLink (hoisted pad) World.probe [] :=
  ⟨[(⟨"main.mjs", [], if pad then [(0, fRow), (1, .block [])] else [(0, fRow)],
    [{ publicName := "f", localName := "f" }]⟩, envF)],
    afterLink (hoisted pad), by cases pad <;> cbv⟩

private theorem runFunction (pad : Bool) :
    Machine.runProgram World.probe [] 8 (hoisted pad) = .ok () (afterLink (hoisted pad)) := by
  have step (s : State World.probe) :
      Machine.runUnits 8 (unitsOf (functionLink pad).linked) s = .ok () {s with region := 0} := by
    cases pad <;> rfl
  apply finish (functionLink pad)
  · rw [step]
    have root : (afterLink (hoisted pad)).region = 0 := by cases pad <;> cbv
    change Res.ok () { afterLink (hoisted pad) with region := 0 } = _
    rw [← root]
  · cases pad <;> cbv
  · cases pad <;> cbv

/-- Hoisting preserves the recursive capture but the trailing block adds a region. -/
theorem hoisted_region_counterexample :
    hoistedShape (Machine.runProgram World.probe [] 8 (hoisted false)) = some (2, 1, 0, some ⟨1, 0⟩) ∧
      hoistedShape (Machine.runProgram World.probe [] 8 (hoisted true)) = some (3, 1, 0, some ⟨1, 0⟩) := by
  rw [runFunction, runFunction]
  constructor <;> cbv

private def failLink (w : World) (pad : Bool) : CheckedLink (opaqueProgram pad) w [] :=
  let opaqueRow := (0, Stmt.opaque 0 [] [] [] .world)
  let body := if pad then [opaqueRow, (1, Stmt.block [])] else [opaqueRow]
  ⟨[(⟨"main.mjs", [], body, []⟩, ⟨[], .undef, none⟩)],
    initialState w (if pad then 2 else 1) [], by cases pad <;> cbv⟩

private theorem failRun (w : World) (pad : Bool) :
    Machine.runProgram w [] 16 (opaqueProgram pad) =
      (Machine.runUnits 16 (unitsOf (failLink w pad).linked) (failLink w pad).ready).bindM
        (fun _ => Machine.drainJobs 16 16) := by
  simp only [Machine.runProgram, M.bind_apply, (failLink w pad).equation]
  cases Machine.runUnits 16 (unitsOf (failLink w pad).linked) (failLink w pad).ready <;> rfl

/-- An opaque failure occurs before the pad but retains the differing initial
region layout, including the host's state after a throwing request. -/
theorem abrupt_region_counterexamples :
    unknownShape (Machine.runProgram World.probe [] 16 (opaqueProgram false)) = some (2, 1) ∧
      unknownShape (Machine.runProgram World.probe [] 16 (opaqueProgram true)) = some (3, 1) ∧
      throwShape (Machine.runProgram throwingWorld [] 16 (opaqueProgram false)) = some (2, 1, 1) ∧
      throwShape (Machine.runProgram throwingWorld [] 16 (opaqueProgram true)) = some (3, 1, 1) := by
  simp only [failRun]
  exact ⟨rfl, rfl, rfl, rfl⟩

end SparseMetadataExamples
