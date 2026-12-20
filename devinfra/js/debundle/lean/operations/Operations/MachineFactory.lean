module

public import Operations.MachineNestedArray
public import EsmSplit.CoreJS.FactoryScope
import EsmSplit.CoreJS.MachineCall

public section

namespace EsmSplit.Approaches.Operations.MachineFactory

open CoreJS CoreJS.Machine CoreJS.LinkedBehavior MachinePathArray MachineNestedArray

variable {peer r : Nat} {s : State World.probe} {env : Env}

structure Body (peer r : Nat) (s : State World.probe) (env : Env) (body : List Stmt) where
  ticks : Nat
  value : Val
  next : State World.probe
  inside : next.region = r
  writes : ∀ w, M w Unit
  own : ∀ w, Local r (fun _ => False) (writes w)
  run : ∀ w d, writes w (linkState w d s) = .ok () (linkState w d next)
  replay : ∀ w (_d : Display) (t : State w), Preserved peer s t → t.region = r →
    ∃ z, writes w t = .ok () z ∧ Preserved peer next z ∧ z.region = r ∧ ∀ n,
      ((Machine.run (n+ticks) (.stmts env body,[]) >>= Ret.flow?) >>= Flow.functionResult) t =
        .ok value z

/-- Function declarations have already been installed by block entry.
Executing a declaration still takes three machine steps. -/
def body? (peer r : Nat) (env : Env) (away : r ≠ 0 ∧ r ≠ peer+1)
    (s : State World.probe) (reg : s.region = r) : (body : List Stmt) → Option (Body peer r s env body)
  | [.ret e] => do
    let ⟨v,h⟩ ← element? peer r env away s reg e
    return ⟨3+h.ticks+2,v,h.next,h.inside,h.writes,h.own,h.run,by
      intro w d t holds inside
      obtain ⟨z,done,kept,ok,read⟩ := h.replay w d t holds inside
      refine ⟨z,done,kept,ok,?_⟩
      intro n
      rw [show n+(3+h.ticks+2) = n+3+h.ticks+2 by omega]
      change ((Machine.run (n+3+h.ticks) (.expr env e,[.retStmt,.stmtsRest env []]) >>=
        Ret.flow?) >>= Flow.functionResult) t = _
      simp only [M.bind_apply,read (n+3)]
      rfl⟩
  | .funDecl _ :: tail => do
    let b ← body? peer r env away s reg tail
    return ⟨b.ticks+3,b.value,b.next,b.inside,b.writes,b.own,b.run,by
      intro w d t holds inside
      obtain ⟨z,done,kept,ok,read⟩ := b.replay w d t holds inside
      refine ⟨z,done,kept,ok,?_⟩
      intro n
      rw [← Nat.add_assoc]
      exact read n⟩
  | _ => none

end EsmSplit.Approaches.Operations.MachineFactory
