module

public import EsmSplit.CoreJS.Host.HostPromise
public import EsmSplit.CoreJS.PrimitiveLiteral

@[expose] public section

namespace CoreJS

def iteratorExpr : Expr :=
  .get (.prim (.globalRef "Symbol") []) (.str "iterator")

end CoreJS

end
