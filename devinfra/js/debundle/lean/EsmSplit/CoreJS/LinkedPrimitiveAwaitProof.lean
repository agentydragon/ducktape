import EsmSplit.CoreJS.LinkWorld
import EsmSplit.CoreJS.LinkedPrimitiveAwait
import EsmSplit.CoreJS.PrimitiveAwait
import EsmSplit.CoreJS.Scope
import EsmSplit.CoreJS.Split
import EsmSplit.CoreJS.StateMatch
import EsmSplit.CoreJS.SyntaxMatch
import EsmSplit.CoreJS.TurnPublication
import EsmSplit.Plan

/-! Derive the immediate outcome and queue premise from checked links. Only
linking is executed by this checker; it never tries a bounded evaluation. -/


namespace CoreJS.LinkedPrimitiveAwait

open LinkedBehavior
variable {W : World}

private def checkUses (names : List Name) (left right : Env) :
    Option (PLift (Agree names left right)) := do
  let ⟨receiver⟩ ← SyntaxMatch.scalarEq left.this right.this
  let ⟨home⟩ ← SyntaxMatch.scalarEq left.home right.home
  if uses : ∀ x ∈ names, left.vars.lookup x = right.vars.lookup x then
    return ⟨⟨receiver, home, uses⟩⟩
  else
    none

private def checkUnits : (left right : List LinkedUnit) → Option (PLift (SameUnits left right))
  | [], [] => some ⟨.nil⟩
  | u :: us, v :: vs => do
    let ⟨id⟩ ← SyntaxMatch.scalarEq u.id v.id
    let ⟨stmt⟩ ← SyntaxMatch.stmtEq u.stmt v.stmt
    let ⟨agree⟩ ← checkUses u.stmt.free u.env v.env
    let ⟨rest⟩ ← checkUnits us vs
    return ⟨.cons ⟨id, stmt, agree⟩ rest⟩
  | _, _ => none

/-- All immediate outcomes of the actual reread placement, including the
complete state and exact pending queue. Public binding addresses are checked
separately from the entry environments. -/
def StagedImmediate (source : ESTree.Program) (files : ESTree.Files) (plan : EsmSplit.Plan) : Prop :=
  ∃ placed : Placed,
    decodePlacedChecked source files plan = .ok placed ∧
      SameExports placed.before.program placed.after.program ∧
      ∀ w display fuel,
        (runImmediate w display fuel placed.before).observed = (runImmediate w display fuel placed.after).observed

/-- The links and finite schedule comparison are world independent. No
evaluator fuel is selected, and abrupt and unknown results are retained. -/
def checkStagedImmediate (source : ESTree.Program) (files : ESTree.Files) (plan : EsmSplit.Plan) :
    Except String (PLift (StagedImmediate source files plan)) := do
  match decoded : decodePlacedChecked source files plan with
  | .error reason =>
    throw reason
  | .ok placed =>
    let pair ← checkProbePair placed.before.program placed.after.program
    let some ⟨eq⟩ :=
      StateMatch.probe pair.before.ready pair.after.ready | throw "different state after linking"
    let some ⟨units⟩ :=
      checkUnits (unitsOf pair.before.linked)
        (unitsOf pair.after.linked) | throw "different ordered linked units or bindings"
    if exported : exportsMatchFrom pair.before pair.after = true then
      if aEntry : (entryEnv placed.before.program.entry pair.before.linked).isSome = true then
        if bEntry : (entryEnv placed.after.program.entry pair.after.linked).isSome = true then
          return ⟨⟨placed, decoded, pair.sameExports exported, fun w display fuel =>
                runImmediate_same (link_from_probe pair.before w display)
                  (by rw [link_from_probe pair.after w display, ← eq]) aEntry bEntry placed.sameCuts units
                  fuel⟩⟩
        else
          throw "missing placed entry"
      else
        throw "missing original entry"
    else
      throw "different public export bindings"

/-- With any chosen checkpoint policy, identical immediate outcomes yield
identical explicit drain observations, including refusal and the remaining tail. -/
theorem StagedImmediate.drains {source files plan} (h : StagedImmediate source files plan) :
    ∃ placed : Placed,
      decodePlacedChecked source files plan = .ok placed ∧
        SameExports placed.before.program placed.after.program ∧
        ∀ w display fuel jobFuel quota,
          (runImmediate w display fuel placed.before).observed.checkpoint jobFuel quota =
            (runImmediate w display fuel placed.after).observed.checkpoint jobFuel quota := by
  obtain ⟨placed, decoded, exported, immediate⟩ := h
  exact
    ⟨placed, decoded, exported, fun w display fuel jobFuel quota =>
      congrArg (TurnResult.checkpoint jobFuel quota) (immediate w display fuel)⟩

/-- Readback and schedule checking prove the bridge at every fuel. They do
not claim that evaluation reaches a language completion in any world. -/
def checkProductionBridges (source : ESTree.Program) (files : ESTree.Files) (plan : EsmSplit.Plan) :
    Except String
      ((placed : Placed) ×
        PLift
          (decodePlacedChecked source files plan = .ok placed ∧
            (∀ w display fuel,
              runProgramTurn w display fuel placed.before = (runImmediate w display fuel placed.before).observed) ∧
            (∀ w display fuel,
              runProgramTurn w display fuel placed.after = (runImmediate w display fuel placed.after).observed))) :=
  do
  match decoded : decodePlacedChecked source files plan with
  | .error reason =>
    throw reason
  | .ok placed =>
    let pair ← checkProbePair placed.before.program placed.after.program
    if aEntry : (entryEnv placed.before.program.entry pair.before.linked).isSome = true then
      if bEntry : (entryEnv placed.after.program.entry pair.after.linked).isSome = true then
        return ⟨placed,
            ⟨decoded, fun w display fuel =>
              (runImmediate_eq_programTurn (link_from_probe pair.before w display) aEntry fuel).symm,
              fun w display fuel =>
              (runImmediate_eq_programTurn (link_from_probe pair.after w display) bEntry fuel).symm⟩⟩
      else
        throw "missing placed entry"
    else
      throw "missing original entry"

/-- The staged theorem can feed the publisher only after the fixed evaluator
agrees on the complete turn of each exact reread program and there is a
positive completion and drain in every world. A pair of refusals supplies
neither premise. -/
theorem StagedImmediate.publicationOfBridge {source files plan placed}
    (h : StagedImmediate source files plan)
    (decoded : decodePlacedChecked source files plan = .ok placed)
    (before :
      ∀ w display fuel, runProgramTurn w display fuel placed.before = (runImmediate w display fuel placed.before).observed)
    (after :
      ∀ w display fuel, runProgramTurn w display fuel placed.after = (runImmediate w display fuel placed.after).observed)
    (supported :
      ∀ w display,
        ∃ (fuel jobFuel quota : Nat) (turn finished : Turn w),
          (runImmediate w display fuel placed.before).observed.completedTurn = some turn ∧
            PrimitiveAwait.drain jobFuel quota turn = .ok .empty finished) :
    TurnPublication placed.before placed.after := by
  obtain ⟨checked, equation, exports, same⟩ := h
  have eq : checked = placed := Except.ok.inj (equation.symm.trans decoded)
  subst checked
  refine ⟨exports, ?_, ?_⟩
  · intro w display fuel
    rw [before, after, same]
  · intro w display
    obtain ⟨fuel, jobFuel, quota, turn, finished, completed, drained⟩ := supported w display
    exact
      ⟨fuel, jobFuel, quota, turn, finished,
        (congrArg TurnResult.completedTurn (before w display fuel)).trans completed, drained⟩

/-- Positive support uses a shared fuel and a successful explicit drain. -/
def Supported (input : TurnProgram) : Prop :=
  ∀ w display,
    ∃ (fuel jobFuel quota : Nat) (turn finished : Turn w),
      (runImmediate w display fuel input).observed.completedTurn = some turn ∧
        PrimitiveAwait.drain jobFuel quota turn = .ok .empty finished

/-- Assemble the publication obligation for the exact disk-reread inputs.
The support checker can only supply a proof about its input. It does not
choose how to execute the program. -/
def checkStagedPublication (source : ESTree.Program) (files : ESTree.Files) (plan : EsmSplit.Plan)
    (checkSupport : (input : TurnProgram) → Except String (PLift (Supported input))) :
    Except String
      (PLift
        (∃ placed,
          decodePlacedChecked source files plan = .ok placed ∧
            TurnPublication placed.before placed.after)) :=
  do
  let ⟨immediate⟩ ← checkStagedImmediate source files plan
  let ⟨placed, ⟨decoded, before, after⟩⟩ ← checkProductionBridges source files plan
  let ⟨supported⟩ ← checkSupport placed.before
  return ⟨⟨placed, decoded, immediate.publicationOfBridge decoded before after supported⟩⟩

end CoreJS.LinkedPrimitiveAwait
