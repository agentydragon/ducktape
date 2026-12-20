module

public import EsmSplit.CoreJS.Footprint.HeapNode

@[expose] public section

namespace CoreJS

/-- Everything outside the alias region is accessible except its source
binding. Objects allocated alongside that binding may be passed to a call. -/
def readArgumentAllowed (r : Nat) (source : Addr) (node : HeapNode) : Bool :=
  node.addr.region != r && node != .cell source

abbrev ArgumentEnvelope (r : Nat) (source : Addr) (node : HeapNode) : Prop :=
  readArgumentAllowed r source node = true

end CoreJS

end
