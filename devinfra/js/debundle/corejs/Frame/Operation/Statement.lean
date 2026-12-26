module

public import CoreJS.Frame.Operation.Iterator
public import CoreJS.Runtime.FunctionOps
import CoreJS.Frame.Operation.Binding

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
