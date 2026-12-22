module

public import EsmSplit.CoreJS.Fragment

public section

/-! Syntactic candidates for prefix projection, shared with the run-ahead check.
Matching a shape does not establish that the read can be replaced. -/

namespace CoreJS.PrefixProjection

private def staticReceiver : Expr → Bool
  | .var _ => true
  | .get base (.str (.text _)) => staticReceiver base
  | _ => false

/-- A fixed-key path rooted in a variable, or a literal membership test. -/
def memberRead : Expr → Bool
  | .hasProp (.str (.text _)) (.var _)
  | .cond (.hasProp (.str (.text _)) (.var _)) _ _ => true
  | .get base (.str (.text _)) => staticReceiver base
  | _ => false

/-- An array literal with a spread of a resolved variable. -/
def variableSpread : Expr → Bool
  | .arr es => es.any fun | .spreadArg (.var _) => true | _ => false
  | _ => false

private def arrayReadShape : List Expr → Bool
  | [] => true
  | .arr inner :: rest => arrayReadShape inner && arrayReadShape rest
  | e :: rest => (e.allocOnly || memberRead e) && arrayReadShape rest
termination_by es => sizeOf es

/-- An object or array literal with member reads among keys and values that otherwise
only allocate: the projection may replace each read. -/
def nestedReads : Expr → Bool
  | .obj ps =>
    ps.any (fun | .init k v => memberRead k || memberRead v | _ => false) &&
      ps.all fun
        | .init k v => (k.propertyKey || memberRead k) && (v.allocOnly || memberRead v)
        | p => allocOnlyProps [p]
  | .arr es => !(Expr.arr es).allocOnly && arrayReadShape es
  | _ => false

end CoreJS.PrefixProjection
