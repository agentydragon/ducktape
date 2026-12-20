module

public import EsmSplit.CoreJS.Transformation.Pivot.LinkedPivotStructure
public import EsmSplit.CoreJS.Transformation.Initializer.TotalInitializerShape

@[expose] public section

namespace CoreJS.LinkedBehavior

/-- `u` is an allocation-only declaration of the binding at `c` whose
initializer is a `keyLiteral`. -/
def declaresKeyCell (c : Addr) (u : LinkedUnit) : Bool :=
  match u.stmt with
  | .decl _ x e => e.allocOnly && e.keyLiteral && u.env.vars.lookup x == some c
  | _ => false

/-- The binding at `c` exists in the linked state, and is initialized there
(a `var`) or by its own region's lexical declaration among the units placed
before the pivot. Every other unit of that region declares it too. -/
def cellReady {w : World} (ready : State w) (pre : List LinkedUnit) (c : Addr) : Bool :=
  (ready.cellAt c).isSome &&
    ((ready.cellAt c).any (·.value.isSome) ||
      pre.any fun u => u.id + 1 == c.region && declaresCell c u) &&
    pre.all fun u => u.id + 1 != c.region || declaresCell c u

/-- The bindings a declaration reads as computed object literal keys. -/
def keyCells (u : LinkedUnit) : List Addr :=
  match u.stmt with
  | .decl _ _ e => e.keyReads.filterMap fun z => u.env.vars.lookup z
  | _ => []

/-- The binding at `c` holds a `keyable` value in the linked state, or its own
region's declaration among the units placed before the pivot gives it one.
Every unit of that region placed earlier gives it a `keyLiteral`. -/
def keyCellReady {w : World} (ready : State w) (pre : List LinkedUnit) (c : Addr) : Bool :=
  ((ready.cellAt c).any (·.value.any Val.keyable) || pre.any fun u => u.id + 1 == c.region) &&
    pre.all fun u => u.id + 1 != c.region || declaresKeyCell c u

/-- The foreign key reads are `keyable` once the units before the pivot have run. -/
def keysReady {w : World} (ready : State w) (pre : List LinkedUnit) (pivot : LinkedUnit) : Bool :=
  (foreignReads pivot).all fun c => !(keyCells pivot).contains c || keyCellReady ready pre c

end CoreJS.LinkedBehavior

end
