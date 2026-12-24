module

public import EsmSplit.CoreJS.LocalPivotShape
public import EsmSplit.CoreJS.OrdinaryEnumAdmission
public import EsmSplit.CoreJS.PrefixReadShape

@[expose] public section

/-! Which units the linked move check can use as a pivot. A window can also be
exchanged by checking each crossed unit as a pivot in the reverse direction. -/

namespace CoreJS

/-- Number arithmetic over literals and bindings (`PrefixProjection.numeric?`). -/
def PrefixProjection.numericShape : Expr → Bool
  | .num _ | .var _ => true
  | .binary op left right => op.numberArithmetic && numericShape left && numericShape right
  | _ => false

/-- A string addition or untagged template whose leaves may be known string cells. -/
def PrefixProjection.stringShape (e : Expr) : Bool :=
  (stringShape? (fun _ => some ()) e).isSome

/-- `PrefixProjection` can replace this initializer by a pure stand-in: a
member read, string expression, Number arithmetic, or a literal holding member reads among
allocation-only values. -/
def PrefixProjection.rewritable (e : Expr) : Bool :=
  memberRead e || nestedReads e || numericShape e || stringShape e

namespace LinkedBehavior

/-- `checkMove`'s pivot arms, by the same predicates: an inert statement, a
local declaration (`localPivotShape?`), an allocation-only declaration reading
other regions (`ownedAllocDecl`), or a declaration `PrefixProjection` may turn
into a pure one. A new arm in `checkMove` belongs here too, except closed operator
expressions: `Schedule` nominates those with the checker's own evaluator. -/
def runsAhead (promises : List HostPromise) (u : LinkedUnit) : Bool :=
  u.stmt.inert || ownedAllocDecl u || (localPivotShape? promises u).isSome ||
    match u.stmt with
    | .decl .var self (.call (.func f) [.logical .or (.var name) fallback]) =>
      let projected : LinkedUnit := (u.id, .decl .var self (.call (.func f) [.seq .undef fallback]), u.env)
      self == name && ((localPivotShape? promises projected).isSome ||
        (OrdinaryEnum.site? u).any fun ⟨site, _⟩ => (site.missingPromises promises).isEmpty)
    | .decl _ _ e => PrefixProjection.rewritable e ||
      (promises.contains .nativeArrayIteration && PrefixProjection.variableSpread e)
    | _ => false

end LinkedBehavior

end CoreJS
