import EsmSplit.CoreJS.OrderedArrowInit

/-! Observations at a root of a linked static graph with the same input cells. -/

namespace CoreJS.FiniteStaticGraph

open LinkedBehavior

/-- Project even unused named imports. A same-valued binding from a different
source cell does not count as the same import. -/
private def inputCells (inputs : List Module) (linked : List (Module × Env)) :
    Option (List (List Addr)) :=
  inputs.mapM fun m => do
    let (_, env) ← linked.find? (fun (linkedModule, _) => linkedModule.name == m.name)
    (m.imports.flatMap (·.names)).mapM fun (_, localName) => env.vars.lookup localName

structure RootBehavior (before program : Program) : Prop where
  sameInputCells :
    ∀ w display,
      ∃ a : CheckedLink before w display,
        ∃ b : CheckedLink program w display,
          ∃ cells,
            inputCells before.modules a.linked = some cells ∧
              inputCells before.modules b.linked = some cells
  sameExports : SameExports before program
  allOutcomes : ∀ w display fuel, runProgram w display fuel before = runProgram w display fuel program
  linked :
    ∀ w display, ∃ a : CheckedLink before w display, ∃ b : CheckedLink program w display,
      a.ready = b.ready ∧ SameUnits (unitsOf a.linked) (unitsOf b.linked)

/-- Calls through an original public cell start with the same value and
complete state. The observer may construct arbitrary modeled arguments,
methods or receivers, and may make further calls after the first one. -/
theorem RootBehavior.observeExport_eq {before program : Program}
    (proof : RootBehavior before program) (w : World) (display : Display) (fuel : Nat) (name : Name)
    (cell : Addr) (observe : Val → M w α) :
    OrderedArrowInit.observeExport before display fuel name cell observe =
      OrderedArrowInit.observeExport program display fuel name cell observe :=
  OrderedArrowInit.Behavior.observeExport_eq
    ⟨proof.linked, proof.sameExports, proof.allOutcomes⟩ w display fuel name cell observe

end CoreJS.FiniteStaticGraph
