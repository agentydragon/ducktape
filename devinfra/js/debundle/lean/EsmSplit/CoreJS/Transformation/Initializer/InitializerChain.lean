module

public import EsmSplit.CoreJS.Transformation.Initializer.LinkedInitializer

@[expose] public section

/-! Compose checked extractions through the actual linked intermediate
program. Project every stateful outcome, including throws and model stops. -/

namespace CoreJS

/-- Erase exactly the selected rows of every stateful result. The order is
the reverse of the chain's extraction order. -/
def Res.eraseRows (result : Res w α) (rows : List Nat) : Res w α :=
  rows.foldl (fun result q => result.put q #[] #[]) result

@[simp] theorem Res.eraseRows_fuel {w : World} {α : Type} (rows : List Nat) :
    (Res.fuel : Res w α).eraseRows rows = .fuel := by
  induction rows with
  | nil => rfl
  | cons q rest ih => exact ih

end CoreJS

namespace CoreJS.InitializerCallBody

open LinkedBehavior

/-- Each step compares the programs at the same bound and the next
projection clears the newest helper first. -/
theorem CheckedInitializer.add {p q r : Program} {names : List String} {a b fuel : Nat}
    (left : CheckedInitializer p q names a fuel) (right : CheckedInitializer q r names b fuel) :
    Machine.runProgram World.probe [] fuel p =
      (Machine.runProgram World.probe [] fuel r).eraseRows [b, a] := by
  rw [left.same, right.same]
  rfl

/-- Export cells compose through the same intermediate linker state. The
captured public module list is fixed across the chain. -/
theorem PreservesOriginalExports.trans {source current candidate : Program}
    {originalModules : List String}
    (prior : PreservesOriginalExports source current originalModules)
    (next : PreservesOriginalExports current candidate originalModules)
    (link : CheckedLink current World.probe []) :
    PreservesOriginalExports source candidate originalModules := by
  intro w display before after name hPublic
  let middle := link.forWorld w display
  obtain ⟨a, b, first, intermediate, ab⟩ := prior before middle name hPublic
  obtain ⟨b', c, intermediate', last, bc⟩ := next middle after name hPublic
  have equal : b = b' := Except.ok.inj (intermediate.symm.trans intermediate')
  subst b'
  exact ⟨a, c, first, last, ab.trans bc⟩

end CoreJS.InitializerCallBody
