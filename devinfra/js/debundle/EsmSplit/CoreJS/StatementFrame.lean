module

public import EsmSplit.CoreJS.IteratorFrame
public import EsmSplit.CoreJS.Runtime.FunctionOps
import EsmSplit.CoreJS.BindingFrame

@[expose] public section

/-! Reachability of statement results and iterator consumers. The caller supplies the
binding and loop body frames, including safe values for thrown completions. -/

namespace CoreJS

variable {W : World}

def FlowSafe (A : HeapNode → Prop) (flow : Flow) : Prop :=
  ∀ v, flow = .ret v → SafeVal A v

theorem FlowSafe.normal (A : HeapNode → Prop) : FlowSafe A .normal := fun _ h => by cases h

end CoreJS

end
