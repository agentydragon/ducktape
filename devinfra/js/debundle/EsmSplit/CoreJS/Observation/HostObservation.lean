module

public import EsmSplit.CoreJS.Footprint.HeapGraph

@[expose] public section

/-! Shared observations of exits, host effects and heap reachable by the host or queued jobs. -/

namespace CoreJS

variable {W : World}

def Job.nodes : Job → List HeapNode
  | .reaction _ capability handler argument =>
    capability.toList.flatMap PromiseCapability.nodes ++ handler.toList.flatMap Val.nodes ++ argument.nodes
  | .resolveThenable promise thenable then_ => .obj promise :: (thenable.nodes ++ then_.nodes)
  | .microtask callback => callback.nodes

namespace LinkedBehavior

/-- What a heap node holds. -/
def content (s : State W) : HeapNode → Option (Obj ⊕ Binding)
  | .obj a => (s.objAt a).map .inl
  | .cell a => (s.cellAt a).map .inr

/-- The nodes any later code can reach after an uncaught `v`: the built-ins and
the global object (heap region 0), the handed objects, the thrown value, and
everything they point to. A callback installed on a prototype stays callable. -/
inductive Exposed (s : State W) (v : Val) : HeapNode → Prop where
  | realm {node : HeapNode} : node.addr.region = 0 → Exposed s v node
  | handed {a} : a ∈ s.world.handed → Exposed s v (.obj a)
  | thrown {node} : node ∈ v.nodes → Exposed s v node
  | edge {a b} : Exposed s v a → Edge s a b → Exposed s v b

open Classical in
/-- The heap as the host can observe it after an uncaught `v`. -/
noncomputable def View (s : State W) (v : Val) (node : HeapNode) : Option (Obj ⊕ Binding) :=
  if Exposed s v node then content s node else none

end LinkedBehavior
end CoreJS

end
