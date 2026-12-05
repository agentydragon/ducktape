import EsmSplit.CoreJS.LinkedPivotReads
import EsmSplit.CoreJS.PrefixProjection

/-! Which units the linked pivot check has an arm for when they run ahead of
units they followed in the source. A caller may refuse other units early: the
check would refuse them as pivots (`not a local allocating declaration`). -/

namespace CoreJS

/-- Number arithmetic over literals and bindings (`PrefixProjection.numeric?`). -/
def PrefixProjection.numericShape : Expr → Bool
  | .num _ | .var _ => true
  | .binary op left right => op.numberArithmetic && numericShape left && numericShape right
  | _ => false

/-- `PrefixProjection` can replace this initializer by a pure stand-in: a
member read `o.k`, Number arithmetic, or a literal holding member reads among
allocation-only values. -/
def PrefixProjection.rewritable (e : Expr) : Bool :=
  memberRead e || nestedReads e || numericShape e

namespace LinkedBehavior

/-- `checkMove`'s pivot arms, by the same predicates: an inert statement, a
local declaration (`checkedLocal?`), an allocation-only declaration reading
other regions (`readingLocal?`), or a declaration `PrefixProjection` may turn
into a pure one. A new arm in `checkMove` belongs here too. -/
def runsAhead (intrinsics : List StableIntrinsic) (u : LinkedUnit) : Bool :=
  u.stmt.inert || (checkedLocal? intrinsics u).isSome || (readingLocal? u).isSome ||
    match u.stmt with
    | .decl _ _ e => PrefixProjection.rewritable e
    | _ => false

end LinkedBehavior

end CoreJS
