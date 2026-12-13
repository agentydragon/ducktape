module

public import EsmSplit.CoreJS.ExactLiteralMove

public section

namespace CoreJS.ExactLiteralMove

namespace AuthoredFixture

-- These runs only observe cells. Keep the initial realm as a shared constant.
attribute [local cbv_opaque] builtins

/-- The authored placement of public fixture 8ccb05394d872465. -/
def spec : EsmSplit.Spec :=
  { entry := "entry.mjs"
    modules := [("entry.mjs", [.stmt 2]), ("left.mjs", [.stmt 0]), ("right.mjs", [.stmt 1])]
    order := ["right.mjs", "left.mjs"]
    sequential := true }

def bundle : EsmSplit.Bundle :=
  [{ src := "", defs := ["a"] }, { src := "", defs := ["b"] },
    { src := "", defs := ["result"], eager := ["a"], exports := [("result", some "result")] }]

def stmts (a b : Literal) : List Stmt :=
  [decl "a" a, decl "b" b, .decl .const "result" (.var "a")]

def source (a b : Literal) : Program :=
  ⟨"entry.mjs",
    [⟨"entry.mjs", [], [(0, decl "a" a), (1, decl "b" b), (2, .decl .const "result" (.var "a"))],
        [("result", "result")]⟩]⟩

def plan : EsmSplit.Plan :=
  EsmSplit.mkPlan bundle spec

def output (a b : Literal) : Program :=
  splitProgram (stmts a b) bundle plan

def sourceEnv : Env :=
  ⟨[("a", ⟨1, 0⟩), ("b", ⟨2, 0⟩), ("result", ⟨3, 0⟩)], .undef, none⟩

private def rightEnv : Env :=
  ⟨[("b", ⟨2, 0⟩)], .undef, none⟩

private def leftEnv : Env :=
  ⟨[("a", ⟨1, 0⟩)], .undef, none⟩

private def entryEnv : Env :=
  ⟨[("result", ⟨3, 0⟩), ("a", ⟨1, 0⟩)], .undef, none⟩

def ready (w : World) (display : Display) : State w :=
  let frame : Array Binding := #[⟨none, false⟩]
  { initialState w 3 display with cells := #[#[], frame, frame, frame] }

private def sourceLinked (a b : Literal) : List (Module × Env) :=
  [(⟨"entry.mjs", [], [(0, decl "a" a), (1, decl "b" b), (2, .decl .const "result" (.var "a"))],
        [("result", "result")]⟩,
      sourceEnv)]

private def outputLinked (a b : Literal) : List (Module × Env) :=
  [(⟨"right.mjs", [], [(1, decl "b" b)], []⟩, rightEnv),
    (⟨"left.mjs", [], [(0, decl "a" a)], [("a", "a")]⟩, leftEnv),
    (⟨"entry.mjs", [⟨"right.mjs", []⟩, ⟨"left.mjs", [("a", "a")]⟩],
        [(2, .decl .const "result" (.var "a"))], [("result", "result")]⟩,
      entryEnv)]

-- Linking sorts three statement identities. Use the public sort equations so
-- the fixture does not rely on the implementation of List.mergeSort.
attribute [local cbv_eval] List.mergeSort_pair List.cons_merge_cons List.nil_merge List.merge_right

@[local cbv_eval] private theorem mergeSort_three {α : Type} (a b c : α) (le : α → α → Bool) :
    [a, b, c].mergeSort le = List.merge ([a, b].mergeSort le) [c] le := by
  rw [show [a, b, c] = [a, b] ++ [c] from rfl, List.mergeSort_append _ _ (by simp) (by simp),
    List.mergeSort_singleton]

private def sourceLink (w : World) (display : Display) (a b : Literal) : LinkedBehavior.CheckedLink (source a b) w display :=
  ⟨sourceLinked a b, ready w display, by cbv⟩

private def outputLink (w : World) (display : Display) (a b : Literal) : LinkedBehavior.CheckedLink (output a b) w display :=
  ⟨outputLinked a b, ready w display, by cbv⟩

private theorem leftAgree (a : Literal) : Agree (decl "a" a).free sourceEnv leftEnv := by
  refine ⟨rfl, rfl, ?_⟩
  simp [decl, Stmt.free, literal_closed, sourceEnv, leftEnv] <;> decide

private theorem rightAgree (b : Literal) : Agree (decl "b" b).free sourceEnv rightEnv := by
  refine ⟨rfl, rfl, ?_⟩
  simp [decl, Stmt.free, literal_closed, sourceEnv, rightEnv] <;> decide

private theorem entryAgree :
    Agree (Stmt.decl .const "result" (.var "a")).free sourceEnv entryEnv := by
  refine ⟨rfl, rfl, ?_⟩
  simp [Stmt.free, Expr.free, sourceEnv, entryEnv] <;> decide

/-- The actual requested planner reverses the two independent units. -/
theorem authoredOrder :
    plan.execOrder = [1, 0, 2] ∧ plan.evalOrder = ["right.mjs", "left.mjs", "entry.mjs"] := by
  constructor <;> decide

/-- The planner preserves the authored owner for each source unit. -/
theorem authoredPlacement (a b : Literal) :
    (output a b).modules.map (fun m => (m.name, m.body.map Prod.fst)) =
      [("entry.mjs", [2]), ("left.mjs", [0]), ("right.mjs", [1])] := by
  rfl

/-- The constructed plan preserves the complete bounded outcome for every world. -/
theorem authoredAllOutcomes (a b : Literal) (w : World) (display : Display) (fuel : Nat) :
    runProgram w display fuel (source a b) = runProgram w display fuel (output a b) := by
  have schedule :
    SafeReorder (unitsOf (sourceLink w display a b).linked)
      [(1, decl "b" b, sourceEnv), (0, decl "a" a, sourceEnv),
        (2, .decl .const "result" (.var "a"), sourceEnv)] := by
    exact
      .swap [] [(2, .decl .const "result" (.var "a"), sourceEnv)] 0 1 sourceEnv sourceEnv "a" "b" a
        b ⟨1, 0⟩ ⟨2, 0⟩ rfl rfl (by decide)
  have scopes :
    SameUnits
      [(1, decl "b" b, sourceEnv), (0, decl "a" a, sourceEnv),
        (2, .decl .const "result" (.var "a"), sourceEnv)]
      (unitsOf (outputLink w display a b).linked) := by
    exact
      .cons ⟨rfl, rfl, rightAgree b⟩
        (.cons ⟨rfl, rfl, leftAgree a⟩ (.cons ⟨rfl, rfl, entryAgree⟩ .nil))
  exact preserve_plan fuel (sourceLink w display a b) (outputLink w display a b) rfl _ schedule scopes

/-- The public result resolves to the same live cell. -/
theorem sameExports (a b : Literal) : LinkedBehavior.SameExports (source a b) (output a b) := by
  intro w
  refine ⟨[("result", ⟨3, 0⟩)], [("result", ⟨3, 0⟩)], ?_, ?_, List.Perm.refl _⟩
  · unfold LinkedBehavior.exports
    rw [(sourceLink w [] a b).equation]
    rfl
  · unfold LinkedBehavior.exports
    rw [(outputLink w [] a b).equation]
    rfl

def thrownCells (r : Res World.probe Unit) : Option (Val × Option Val × Option Val) :=
  match r with
  | .throw value state =>
    some (value, (state.cellAt ⟨1, 0⟩).bind (·.value), (state.cellAt ⟨2, 0⟩).bind (·.value))
  | _ => none

/-- A later throw retains both initialized cells and the thrown value in either order. -/
theorem throw_after_swap :
    thrownCells
          (runUnits 16
            [(0, decl "a" (.bool true), sourceEnv), (1, decl "b" (.bool false), sourceEnv),
              (2, .throw (.str "stop"), sourceEnv)]
            (ready World.probe display)) =
        some (.str "stop", some (.bool true), some (.bool false)) ∧
      thrownCells
          (runUnits 16
            [(1, decl "b" (.bool false), sourceEnv), (0, decl "a" (.bool true), sourceEnv),
              (2, .throw (.str "stop"), sourceEnv)]
            (ready World.probe display)) =
        some (.str "stop", some (.bool true), some (.bool false)) := by
  constructor <;> cbv

/-- A read of the crossed binding is not a literal initializer. -/
theorem read_not_admitted (value : Literal) : decl "b" value ≠ .decl .const "b" (.var "a") := by
  cases value <;> simp [decl, Literal.expr]

def ending (r : Res World.probe Unit) : String :=
  match r with
  | .ok .. => "normal"
  | .throw (.error .reference message) _ => message
  | .throw .. => "other throw"
  | .unknown .. => "unknown"
  | .fuel => "fuel"
  | .violated .. => "violated"

/-- Moving a read ahead of its initializing declaration changes a normal
completion into a TDZ throw, so it cannot use the literal swap rule. -/
theorem read_before_initialization :
    ending
          (runUnits 16
            [(0, decl "a" (.bool true), sourceEnv), (1, .decl .const "b" (.var "a"), sourceEnv)]
            (ready World.probe display)) =
        "normal" ∧
      ending
          (runUnits 16
            [(1, .decl .const "b" (.var "a"), sourceEnv), (0, decl "a" (.bool true), sourceEnv)]
            (ready World.probe display)) =
        "cannot access 'a' before initialization" := by
  constructor <;> cbv

end AuthoredFixture


end CoreJS.ExactLiteralMove

end
