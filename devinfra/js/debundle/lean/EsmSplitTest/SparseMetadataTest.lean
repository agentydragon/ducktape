module

public import EsmSplit.CoreJS.Equivalence.SuspendingEquivalence
public import EsmSplit.CoreJS.Modules.DeploymentPlacement
public import EsmSplit.CoreJS.Modules.CheckedLink
public import Operations.Machine.Scope.Check

@[expose] public section

/-! Proof-only examples of one omitted metadata ordinal. The modeled programs
are explicit CoreJS fixtures; this file does not add a decoder or a move rule. -/

open CoreJS CoreJS.LinkedBehavior CoreJS.Machine.Suspending
open EsmSplit.Approaches.Operations.MachineScope

-- The realm heap is large; these checks never read it.
attribute [local cbv_opaque] builtins

namespace SparseMetadataExamples

set_option maxRecDepth 16000
set_option maxHeartbeats 4000000

-- The linker sorts one or two statements and log prints one argument.
-- Use the public equations for those cases.
attribute [local cbv_eval] List.mergeSort_singleton List.mergeSort_pair String.intercalate_singleton

def declaration : Nat × Stmt :=
  (0, .decl .var "x" (.bool true))

def printX : Nat × Stmt :=
  (2, .expr (.prim .log [.var "x"]))

def sourceModule : Module :=
  ⟨"main.mjs", [], [declaration, printX], [("visible", "x")]⟩

def chunk : Module :=
  ⟨"chunk.mjs", [], [declaration], [("x", "x")]⟩

def entry : Module :=
  ⟨"main.mjs", [⟨"chunk.mjs", [("x", "x"), ("x", "alias")]⟩], [printX], [("visible", "x")]⟩

def source : Program :=
  ⟨"main.mjs", [sourceModule]⟩

def ordered : Program :=
  ⟨"main.mjs", [chunk, entry]⟩

def reversed : Program :=
  ⟨"main.mjs", [{ sourceModule with body := [printX, declaration] }]⟩

private def scope : Env :=
  ⟨[("x", ⟨1, 0⟩)], .undef, none⟩

private def importedScope : Env :=
  { scope with vars := scope.vars ++ [("alias", ⟨1, 0⟩)] }

private def ready (w : World) (display : Display) : State w :=
  { initialState w 3 display with cells := #[#[], #[⟨some .undef, true⟩], #[], #[]] }

private def sourceLink (w : World) (display : Display) : CheckedLink source w display :=
  ⟨[(sourceModule, scope)], ready w display, by cbv⟩

private def orderedLink (w : World) (display : Display) : CheckedLink ordered w display :=
  ⟨[(chunk, scope), (entry, importedScope)], ready w display, by cbv⟩

/-- The real sparse graphs have the same complete bounded result for every
world and fuel. This includes throws, unknowns, fuel and all state fields. -/
theorem sparse_order_kept (w : World) (display : Display) (fuel : Nat) :
    Machine.runProgram w display fuel source = Machine.runProgram w display fuel ordered := by
  apply run_eq_of_units (sourceLink w display) (orderedLink w display)
  have checked : (checkStmt printX.2).isSome = true := by decide
  obtain ⟨⟨proof⟩, _⟩ := Option.isSome_iff_exists.mp checked
  have agree : Agree printX.2.free scope importedScope := Agree.capture importedScope printX.2.free
  exact congrArg (fun step : M w Flow => (do
    let _ ← inRegion 0 (Machine.execStmt fuel scope declaration.2)
    let _ ← inRegion 2 step
    pure ()) (ready w display)) (proof.exec agree fuel)

/-- The sparse example also satisfies the fuel-independent outcome relation. -/
theorem sparse_all_outcomes (w : World) (display : Display) (result : Res w Unit) :
    Ends w display source result ↔ Ends w display ordered result := by
  constructor
  · rintro ⟨fuel, run, notFuel⟩
    exact ⟨fuel, (sparse_order_kept w display fuel).symm.trans run, notFuel⟩
  · rintro ⟨fuel, run, notFuel⟩
    exact ⟨fuel, (sparse_order_kept w display fuel).trans run, notFuel⟩

/-- The public export resolves to the same actual live cell in both links. -/
theorem sparse_exports : SameExports source ordered := by
  apply sameExports_of_match
  intro w
  rw [exportsMatch_from_checked (sourceLink w []) (orderedLink w [])]
  rfl

/-- The omitted ordinal 1 is not a placement. Both actual executable IDs are
assigned exactly once to their emitted module. -/
theorem sparse_placement : Places [(0, "chunk.mjs"), (2, "main.mjs")] source ordered := by
  unfold Places
  constructor
  · decide
  · constructor
    · conv =>
        lhs; cbv
      exact List.Perm.refl _
    · conv =>
        lhs; cbv

def output (r : Res World.probe Unit) : Array String :=
  match r with
  | .ok _ state => state.out
  | _ => #[]

/-- A terminal metadata ordinal is omitted from the sparse body. The padded
variant instead executes an empty block at that ordinal. -/
def terminalSparse : Program :=
  ⟨"main.mjs", [⟨"main.mjs", [], [(0, .varDecl "x")], [("x", "x")]⟩]⟩

def terminalPadded : Program :=
  ⟨"main.mjs", [⟨"main.mjs", [], [(0, .varDecl "x"), (1, .block [])], [("x", "x")]⟩]⟩

def terminalState (regions : Nat) : State World.probe :=
  { initialState World.probe regions [] with
    cells :=
      if regions == 1 then #[#[], #[⟨some .undef, true⟩]] else #[#[], #[⟨some .undef, true⟩], #[]] }

def hoisted (padded : Bool) : Program :=
  let f := Stmt.funDecl (.mk (.fixed "f") .arrow false [] [.ret (.var "f")])
  ⟨"main.mjs",
    [⟨"main.mjs", [], if padded then [(0, f), (1, .block [])] else [(0, f)], [("f", "f")]⟩]⟩

def hoistedShape (r : Res World.probe Unit) : Option (Nat × Nat × Nat × Option Addr) := do
  let .ok () s := r | none
  let some (.obj address) := (s.cellAt ⟨1, 0⟩).bind (·.value) | none
  let some (.closure _ closed _) := (s.objAt address).bind (·.code) | none
  return (s.heap.size, address.region, address.index, closed.vars.lookup "f")

def opaqueProgram (padded : Bool) : Program :=
  ⟨"main.mjs",
    [⟨"main.mjs", [],
        if padded then [(0, .opaque 0 [] [] [] .world), (1, .block [])]
        else [(0, .opaque 0 [] [] [] .world)],
        []⟩]⟩

def throwingWorld : World where
  σ := Nat
  init := 0
  step := fun _ _ _ state => (.ret .undef, state)
  talk := fun _ state => (.throw (.prim (.str "stop")), state + 1)

def unknownShape (r : Res World.probe Unit) : Option (Nat × Nat) :=
  match r with
  | .unknown _ s => some (s.heap.size, s.region)
  | _ => none

def throwShape (r : Res throwingWorld Unit) : Option (Nat × Nat × Nat) :=
  match r with
  | .throw (.str "stop") s => some (s.heap.size, s.region, s.world.state)
  | _ => none

end SparseMetadataExamples
