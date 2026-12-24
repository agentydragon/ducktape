module

public import EsmSplit.CoreJS.BindingFrame
public import EsmSplit.CoreJS.Machine.Machine

public section

namespace CoreJS.Machine

variable {W : World} {G : Nat → Prop} {r : Nat} {R : Addr → Prop}
  {cells : List (Option Addr)} {A : HeapNode → Prop}

/-- The roots that an await continuation will store alongside its promise. -/
@[expose] def SavedRoots (A : HeapNode → Prop) (stack : List Frame) : Prop :=
  ∀ node ∈ stack.flatMap CoreJS.Frame.nodes, A node

/-- The target determines the prefix in front of the suspended caller. -/
@[expose] def savedTarget (env : Env) (target : AwaitTarget) (stack : List Frame) : List Frame :=
  (match target with
    | .discard => [.exprStmt]
    | .assign y => [.assignPut env (.name y), .exprStmt]
    | .declare kind y => [.declStmt env kind y] : List Frame) ++ stack

theorem savedTarget_roots (env : Env) (safe : Env.Safe A env)
    (target : AwaitTarget) (stack : List Frame) (roots : SavedRoots A stack) :
    SavedRoots A (savedTarget env target stack) := by
  intro node hn
  cases target <;> simp only [savedTarget, List.cons_append, List.nil_append, List.flatMap_cons,
    CoreJS.Frame.nodes, Ref.nodes, List.append_nil, List.mem_append] at hn
  · exact roots node hn
  · exact hn.elim (safe node) (roots node)
  · exact hn.elim (safe node) (roots node)

end CoreJS.Machine

end
