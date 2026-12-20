module

public import EsmSplit.CoreJS.ObjectModel

@[expose] public section

namespace CoreJS

/-- A binding and an object can share an address but never an identity. -/
inductive HeapNode where
  | obj (addr : Addr)
  | cell (addr : Addr)
  deriving DecidableEq, Hashable, Repr

def HeapNode.addr : HeapNode → Addr
  | .obj a | .cell a => a

end CoreJS

end
