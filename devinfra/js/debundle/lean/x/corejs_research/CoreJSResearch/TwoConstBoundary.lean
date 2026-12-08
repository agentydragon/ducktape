module

public import EsmSplit.CoreJS.LinkedBehavior
public import EsmSplit.CoreJS.Split

@[expose] public section

/-! An order-preserving boundary for two top-level lexical initializers.
The first initializer cannot reference the later binding. This is a CoreJS
construction, independent of the frontend, printer, or publishing command. -/

namespace CoreJS.TwoConstBoundary

set_option maxRecDepth 16000
set_option maxHeartbeats 4000000

def source (first second : Expr) : Program :=
  ⟨"main",
    [⟨"main", [], [(0, .decl .const "x" first), (1, .decl .const "y" second)],
        [("x", "x"), ("y", "y")]⟩]⟩

/-- The first declaration moves to a provider; the entry imports its live cell. -/
def introduce (first second : Expr) : Program :=
  ⟨"main",
    [⟨"part", [], [(0, .decl .const "x" first)], [("x", "x")]⟩,
      ⟨"main", [⟨"part", [("x", "x")]⟩], [(1, .decl .const "y" second)], [("x", "x"), ("y", "y")]⟩]⟩

def sourceEnv : Env :=
  ⟨[("x", ⟨1, 0⟩), ("y", ⟨2, 0⟩)], .undef, none⟩

def partEnv : Env :=
  ⟨[("x", ⟨1, 0⟩)], .undef, none⟩

def entryEnv : Env :=
  ⟨[("y", ⟨2, 0⟩), ("x", ⟨1, 0⟩)], .undef, none⟩

def ready (w : World) (display : Display) : State w :=
  let frame : Array Binding := #[⟨none, false⟩]
  { initialState w 2 display with cells := #[#[], frame, frame] }

def sourceLinked (a b : Expr) : List (Module × Env) :=
  [(⟨"main", [], [(0, .decl .const "x" a), (1, .decl .const "y" b)], [("x", "x"), ("y", "y")]⟩,
      sourceEnv)]

def splitLinked (a b : Expr) : List (Module × Env) :=
  [(⟨"part", [], [(0, .decl .const "x" a)], [("x", "x")]⟩, partEnv),
    (⟨"main", [⟨"part", [("x", "x")]⟩], [(1, .decl .const "y" b)], [("x", "x"), ("y", "y")]⟩,
      entryEnv)]

def sourceLink (w : World) (display : Display) (a b : Expr) : LinkedBehavior.CheckedLink (source a b) w display :=
  let body : List (Nat × Stmt) :=
    [(0, .decl .const "x" a), (1, .decl .const "y" b)]
  let module : Module := ⟨"main", [], body, [("x", "x"), ("y", "y")]⟩
  let program := source a b
  let frames : List (Nat × List (Name × Addr)) :=
    [(0, [("x", ⟨1, 0⟩)]), (1, [("y", ⟨2, 0⟩)])]
  have loaded : program.loaded = [module] := by
    simp [program, source, Program.loaded, Program.evalOrder, Program.visit,
      EsmSplit.visitImports, Program.find, module, body]
  have tops : program.tops = body := by
    unfold Program.tops
    rw [loaded]
    change body.mergeSort (fun x y => decide (x.1 ≤ y.1)) = body
    exact List.mergeSort_of_pairwise ((by simp [body] : body.Pairwise (fun x y => x.1 ≤ y.1)).imp
      fun h => by simpa using h)
  have regions : program.regions = 2 := by simp [program, source, Program.regions]
  have allocated :
      declareTops body (initialState w 2 display) = .ok frames (ready w display) := by rfl
  have scopes : program.scopes frames program.loaded = .ok (sourceLinked a b) := by
    rw [loaded]
    rfl
  have identities : (checkIdentities body : M w Unit) = pure () := by
    simp [checkIdentities, body]
  have unitsSorted : (unitsOf (sourceLinked a b)).Pairwise (fun x y => x.1 ≤ y.1) := by
    simp [unitsOf, sourceLinked]
  have hoists : (initFunctions (unitsOf (sourceLinked a b)) : M w Unit) = pure () := by
    simp [initFunctions, initFunction, unitsOf, sourceLinked]
  have equation : link program (initialState w program.regions display) =
      .ok (sourceLinked a b) (ready w display) := by
    rw [regions]
    unfold link linkUsingScopes
    rw [tops, identities, pure_bind, M.bind_apply, allocated]
    change
      ((lift (program.scopes frames program.loaded) >>= fun linked => do
            initFunctions ((unitsOf linked).mergeSort fun x y => decide (x.1 ≤ y.1))
            pure linked) : M w (List (Module × Env))) (ready w display) = _
    rw [scopes, lift, pure_bind, sorted_units unitsSorted, hoists, pure_bind]
    rfl
  ⟨sourceLinked a b, ready w display, by simpa [program, source] using equation⟩

def splitLink (w : World) (display : Display) (a b : Expr) : LinkedBehavior.CheckedLink (introduce a b) w display :=
  let body : List (Nat × Stmt) :=
    [(0, .decl .const "x" a), (1, .decl .const "y" b)]
  let part : Module := ⟨"part", [], [(0, .decl .const "x" a)], [("x", "x")]⟩
  let main : Module := ⟨"main", [⟨"part", [("x", "x")]⟩], [(1, .decl .const "y" b)],
      [("x", "x"), ("y", "y")]⟩
  let program := introduce a b
  let frames : List (Nat × List (Name × Addr)) :=
    [(0, [("x", ⟨1, 0⟩)]), (1, [("y", ⟨2, 0⟩)])]
  have loaded : program.loaded = [part, main] := by
    simp [program, introduce, Program.loaded, Program.evalOrder, Program.visit,
      EsmSplit.visitImports, Program.find, part, main]
  have tops : program.tops = body := by
    unfold Program.tops
    rw [loaded]
    change body.mergeSort (fun x y => decide (x.1 ≤ y.1)) = body
    exact List.mergeSort_of_pairwise ((by simp [body] : body.Pairwise (fun x y => x.1 ≤ y.1)).imp
      fun h => by simpa using h)
  have regions : program.regions = 2 := by simp [program, introduce, Program.regions]
  have allocated :
      declareTops body (initialState w 2 display) = .ok frames (ready w display) := by rfl
  have scopes : program.scopes frames program.loaded = .ok (splitLinked a b) := by
    rw [loaded]
    rfl
  have identities : (checkIdentities body : M w Unit) = pure () := by
    simp [checkIdentities, body]
  have unitsSorted : (unitsOf (splitLinked a b)).Pairwise (fun x y => x.1 ≤ y.1) := by
    simp [unitsOf, splitLinked]
  have hoists : (initFunctions (unitsOf (splitLinked a b)) : M w Unit) = pure () := by
    simp [initFunctions, initFunction, unitsOf, splitLinked]
  have equation : link program (initialState w program.regions display) =
      .ok (splitLinked a b) (ready w display) := by
    rw [regions]
    unfold link linkUsingScopes
    rw [tops, identities, pure_bind, M.bind_apply, allocated]
    change
      ((lift (program.scopes frames program.loaded) >>= fun linked => do
            initFunctions ((unitsOf linked).mergeSort fun x y => decide (x.1 ≤ y.1))
            pure linked) : M w (List (Module × Env))) (ready w display) = _
    rw [scopes, lift, pure_bind, sorted_units unitsSorted, hoists, pure_bind]
    rfl
  ⟨splitLinked a b, ready w display, by simpa [program, introduce] using equation⟩

private theorem firstAgree (a : Expr) (noLater : "y" ∉ a.free) :
    Agree (Stmt.decl .const "x" a).free sourceEnv partEnv := by
  refine ⟨rfl, rfl, ?_⟩
  intro name member
  have ne : name ≠ "y" := by
    intro eq
    subst name
    simp [Stmt.free] at member
    exact noLater member
  by_cases hx : name = "x"
  · subst name; rfl
  · simp [sourceEnv, partEnv, List.lookup_cons, beq_eq_false_iff_ne.mpr hx,
      beq_eq_false_iff_ne.mpr ne]

private theorem entryAgree (names : List Name) : Agree names sourceEnv entryEnv := by
  refine ⟨rfl, rfl, fun name _ => ?_⟩
  by_cases hx : name = "x"
  · subst name; rfl
  by_cases hy : name = "y"
  · subst name; rfl
  simp [sourceEnv, entryEnv, List.lookup_cons, beq_eq_false_iff_ne.mpr hx,
    beq_eq_false_iff_ne.mpr hy]

/-- The generated graph has the same full bounded result in every world.
The result includes effects and state for normal, thrown, unknown, and fuel endings. -/
theorem allOutcomes (a b : Expr) (noLater : "y" ∉ a.free) (w : World) (display : Display) (fuel : Nat) :
    runProgram w display fuel (source a b) = runProgram w display fuel (introduce a b) := by
  rw [LinkedBehavior.run_after_link fuel (sourceLink w display a b),
    LinkedBehavior.run_after_link fuel (splitLink w display a b)]
  apply congrFun (runUnits_same fuel ?_) (ready w display)
  exact .cons ⟨rfl, rfl, firstAgree a noLater⟩ (.cons ⟨rfl, rfl, entryAgree _⟩ .nil)

/-- The real linked schedules execute both declarations in their source order. -/
theorem linkedOrder (a b : Expr) (w : World) :
    ((unitsOf (sourceLink w [] a b).linked).map LinkedUnit.id) = [0, 1] ∧
      ((unitsOf (splitLink w [] a b).linked).map LinkedUnit.id) = [0, 1] := by
  exact ⟨rfl, rfl⟩

/-- The actual linker assigns the same addresses to the public exports. -/
theorem sameExports (a b : Expr) : LinkedBehavior.SameExports (source a b) (introduce a b) := by
  intro w
  refine ⟨[("x", ⟨1, 0⟩), ("y", ⟨2, 0⟩)], [("x", ⟨1, 0⟩), ("y", ⟨2, 0⟩)], ?_, ?_, List.Perm.refl _⟩
  · unfold LinkedBehavior.exports
    rw [(sourceLink w [] a b).equation]
    rfl
  · unfold LinkedBehavior.exports
    rw [(splitLink w [] a b).equation]
    rfl

/-- Read the two actual cells after normal initialization. -/
def initialized (r : Res World.probe Unit) : Option (Val × Val) :=
  match r with
  | .ok _ state => do
    let x ← (state.cellAt ⟨1, 0⟩).bind (·.value)
    let y ← (state.cellAt ⟨2, 0⟩).bind (·.value)
    pure (x, y)
  | _ => none

/-- The entry initializer reads the already-initialized provider cell. -/
theorem initializedRead :
    initialized (runProgram World.probe [] 32 (source (.bool true) (.var "x"))) =
        some (.bool true, .bool true) ∧
      initialized (runProgram World.probe [] 32 (introduce (.bool true) (.var "x"))) =
        some (.bool true, .bool true) := by
  constructor
  · rw [LinkedBehavior.run_after_link 32 (sourceLink World.probe [] (.bool true) (.var "x"))]
    cbv
  · rw [LinkedBehavior.run_after_link 32 (splitLink World.probe [] (.bool true) (.var "x"))]
    cbv

/-- Extract a thrown error and its already-produced output for concrete controls. -/
def thrown (r : Res World.probe Unit) : Option (Val × Array String) :=
  match r with
  | .throw value state => some (value, state.out)
  | _ => none

/-- Removing the scope condition changes the thrown reference error: the source
sees the later TDZ binding, while the provider has no such local binding. -/
theorem forwardReference_changes_throw :
    thrown (runProgram World.probe [] 32 (source (.var "y") (.bool true))) =
        some (.error .reference "cannot access 'y' before initialization", #[]) ∧
      thrown (runProgram World.probe [] 32 (introduce (.var "y") (.bool true))) =
        some (.error .reference "y is not defined", #[]) := by
  constructor
  · rw [LinkedBehavior.run_after_link 32 (sourceLink World.probe [] (.var "y") (.bool true))]
    cbv
  · rw [LinkedBehavior.run_after_link 32 (splitLink World.probe [] (.var "y") (.bool true))]
    cbv

/-- A throw following an effect keeps both the thrown value and output. -/
theorem effectThenThrow :
    thrown
          (runProgram World.probe [] 32
            (source (.seq (.prim .log [.str "before"]) (.var "x")) (.bool true))) =
        some (.error .reference "cannot access 'x' before initialization", #["before"]) ∧
      thrown
          (runProgram World.probe [] 32
            (introduce (.seq (.prim .log [.str "before"]) (.var "x")) (.bool true))) =
        some (.error .reference "cannot access 'x' before initialization", #["before"]) := by
  constructor
  · rw [LinkedBehavior.run_after_link 32
      (sourceLink World.probe [] (.seq (.prim .log [.str "before"]) (.var "x")) (.bool true))]
    cbv
    simp [List.intercalate]
  · rw [LinkedBehavior.run_after_link 32
      (splitLink World.probe [] (.seq (.prim .log [.str "before"]) (.var "x")) (.bool true))]
    cbv
    simp [List.intercalate]

end CoreJS.TwoConstBoundary

end
