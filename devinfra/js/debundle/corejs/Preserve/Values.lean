module

public import CoreJS.Preserve.Constructors

@[expose] public section

/-! # `Visible` for each constructor of the values the machine stores -/

namespace CoreJS

local macro "nodes" : tactic =>
  `(tactic| simp [Visible, HasVisible.visible, HeapNode.addr, or_imp, forall_and, and_assoc, Val.nodes, Env.nodes,
      Flow.nodes, Ref.nodes, IteratorCursor.nodes, Code.nodes, Property.nodes, PromiseCapability.nodes,
      PromiseReaction.nodes, PromiseSlot.nodes, ProxySlots.nodes, SuspendedStart.nodes, Frame.nodes])

visible_constructors Val by nodes
visible_constructors Property by nodes
visible_constructors Flow by nodes
visible_constructors Ref by nodes
visible_constructors IteratorCursor by nodes
visible_constructors ProxySlots by nodes
visible_constructors Env by nodes <;> grind
visible_constructors PromiseCapability by nodes
visible_constructors Binding by simp [Visible, HasVisible.visible, Binding.nodes] <;> grind
visible_constructors SuspendedStart by nodes <;> grind
visible_constructors PromiseReaction by nodes <;> grind
visible_constructors PromiseSlot by nodes <;> grind
visible_constructors Machine.Frame by nodes <;> grind
visible_constructors Code by nodes <;> grind

end CoreJS

end
