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
    ∀ w,
      ∃ a : CheckedLink before w,
        ∃ b : CheckedLink program w,
          ∃ cells,
            inputCells before.modules a.linked = some cells ∧
              inputCells before.modules b.linked = some cells
  sameExports : SameExports before program
  allOutcomes : ∀ w fuel, runProgram w fuel before = runProgram w fuel program
  linked :
    ∀ w, ∃ a : CheckedLink before w, ∃ b : CheckedLink program w,
      a.ready = b.ready ∧ SameUnits (unitsOf a.linked) (unitsOf b.linked)

/-- Calls through an original public cell start with the same value and
complete state. The observer may construct arbitrary modeled arguments,
methods or receivers, and may make further calls after the first one. -/
theorem RootBehavior.observeExport_eq {before program : Program}
    (proof : RootBehavior before program) (w : World) (fuel : Nat) (name : Name) (cell : Addr)
    (observe : Val → M w α) :
    OrderedArrowInit.observeExport before fuel name cell observe =
      OrderedArrowInit.observeExport program fuel name cell observe :=
  OrderedArrowInit.Behavior.observeExport_eq
    ⟨proof.linked, proof.sameExports, proof.allOutcomes⟩ w fuel name cell observe

end CoreJS.FiniteStaticGraph
