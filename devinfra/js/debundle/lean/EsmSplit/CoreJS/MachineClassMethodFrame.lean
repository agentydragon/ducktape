module

public import EsmSplit.CoreJS.ClassMethodFrame
public import EsmSplit.CoreJS.Machine

public section

namespace CoreJS.Machine

variable {W : World}

/-- Install a method on the constructor or prototype. Both objects and the
lexical scope are retained while the machine processes the remaining members.
Methods contribute no field key to the pending initializer plan. -/
theorem resumeMethodKey_frame {r source} (nz : r ≠ 0) (h : Hooks W)
    (env : Env) (safe : Env.Safe (ArgumentEnvelope r source) env)
    (proto c : Addr) (hp : ArgumentEnvelope r source (.obj proto))
    (hc : ArgumentEnvelope r source (.obj c))
    (static : Bool) (key : Expr) (f : Func) (anon : f.self = false)
    (rest : List ClassMember) (v : Val) :
    ReachFrame (fun _ => True) r (· = source) [] (ArgumentEnvelope r source)
      (fun next => Env.Safe (ArgumentEnvelope r source) env ∧
        ArgumentEnvelope r source (.obj proto) ∧ ArgumentEnvelope r source (.obj c) ∧
        next = (.members env proto c rest, [.membersCons none]))
      (resume h (.val v) (.memberKey env proto c (.method static key f) rest)) := by
  let home := if static then c else proto
  have hh : ArgumentEnvelope r source (.obj home) := by cases static <;> assumption
  apply (reachFrame_toKey r (· = source) [] (ArgumentEnvelope r source) v).bind
  intro k _
  have install := classMethod_frame (W := W) nz env safe home hh k f anon
  apply install.bind
  intro _ _
  exact reachFrame_pure _ _ _ _ _ ⟨safe, hp, hc, rfl⟩

/-- A throw while evaluating the key skips method creation and definition.
The caller sees exactly the original exception, state and remaining stack. -/
theorem stepMemberKey_raise (h : Hooks W) (env : Env) (proto c : Addr) (member : ClassMember)
    (rest : List ClassMember) (v : Val) (stack : List Frame) (s : State W) :
    step h (.raise v, .memberKey env proto c member rest :: stack) s = .ok (.raise v, stack) s := by
  rfl

end CoreJS.Machine

end
