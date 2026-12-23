module

public import EsmSplit.CoreJS.State

@[expose] public section

namespace CoreJS

variable {W V U : World}

/-- The complete binding record matters: assignment observes initialization and mutability as well as its value. -/
def CellsAgree (cells : Addr → Prop) (s : State W) (t : State V) : Prop :=
  ∀ a, cells a → s.cellAt a = t.cellAt a

theorem CellsAgree.refl (cells : Addr → Prop) (s : State W) : CellsAgree cells s s := fun _ _ => rfl

theorem CellsAgree.symm {cells : Addr → Prop} {s : State W} {t : State V} (h : CellsAgree cells s t) :
    CellsAgree cells t s := fun a ha => (h a ha).symm

theorem CellsAgree.trans {cells : Addr → Prop} {s : State W} {t : State V} {u : State U}
    (st : CellsAgree cells s t) (tu : CellsAgree cells t u) : CellsAgree cells s u :=
  fun a ha => (st a ha).trans (tu a ha)

theorem CellsAgree.mono {cells cells' : Addr → Prop} {s : State W} {t : State V} (h : CellsAgree cells s t)
    (hs : ∀ a, cells' a → cells a) : CellsAgree cells' s t := fun a ha => h a (hs a ha)

end CoreJS

end
