module

public import EsmSplit.CoreJS.Footprint.HeapAccess

@[expose] public section

namespace CoreJS.CallIsolation

def outside (r : Nat) (node : HeapNode) : Bool :=
  node.addr.region != r

/-- For a direct call with undefined receiver, exclude the changed row
from the active region, handed objects, supplied cells, stored edges and
evaluated operands. The check needs no executable continuation. -/
def isolated {w : World} (s : State w) (a : Addr) (roots : List (Option Addr))
    (callee : Val) (args : List Val) : Bool :=
  a.region != 0 && s.region != a.region && accessOk s roots (outside a.region) &&
    callee.nodes.all (outside a.region) && args.all fun v => v.nodes.all (outside a.region)

theorem isolated.nonzero {w : World} {s : State w} {a : Addr} {roots : List (Option Addr)} {callee : Val}
    {args : List Val} (ok : isolated s a roots callee args) : a.region ≠ 0 := by
  simp only [isolated, Bool.and_eq_true, bne_iff_ne] at ok
  exact ok.1.1.1.1

end CoreJS.CallIsolation

end
