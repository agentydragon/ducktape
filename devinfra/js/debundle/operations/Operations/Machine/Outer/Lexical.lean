module

public import Operations.Machine.Outer.Prefix
public import Operations.Machine.Outer.Terminal

public section

namespace EsmSplit.Approaches.Operations.MachineOuter

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink

variable {p q : Program} {w : World} {d : Display} {dispatch : Nat → Call w}
  {n : Nat} {l : CheckedLink p w d} {u : LinkedUnit} {rest : List LinkedUnit}
  {s : State w} {site : TerminalCall}

/-- Resolve the operands in the state reached after all preceding replies.
The check also identifies the destination of the saved declaration frame. -/
theorem Prefix.lexical (before : Prefix dispatch (n+10) l (u :: rest) s)
    (checked : directInitializer? s u = some site) :
    ∃ (env : Env) (x : Name), env.vars.lookup x = some site.result ∧
      Hit dispatch (n+10) l ⟨site.id, ⟨.bindResult env x, site.callee, [site.argument]⟩, n, rest⟩
        {s with region := site.id + 1} := by
  unfold directInitializer? at checked
  split at checked <;> try contradiction
  next id x f arg env =>
    split at checked <;> try contradiction
    next callee value result fn input dest =>
      split at checked <;> try contradiction
      cases checked
      refine ⟨env, x, dest, before.hit ?_⟩
      exact inspectLexical (s := {s with region := id + 1}) (callee := callee) (value := value)
        (read_linked fn) (read_linked input) x n

/-- A successful reply advances both prefixes to the same untouched
suffix. Both complete linked schedules factor through the actual reply
even on a throw, stop or exhaustion. The suffix need not finish. -/
theorem Prefix.lexicalReplies (links : OrderedLinks p q) (r : CheckedLink q w d)
    (ok : (executableUnits l).all (fun row => supported row.stmt) = true)
    (before : Prefix dispatch (n+13) l (u :: rest) s)
    (checked : directInitializer? s u = some site) :
    let reply := dispatch (n+3) site.callee .undef [site.argument] {s with region := site.id + 1}
    let resume := fun v (t : State w) => {t.assign site.result v with region := 0}
    let finish := reply.bindM fun v t => run dispatch (n+13) rest (resume v t)
    (∀ v t, reply = .ok v t →
      Prefix dispatch (n+13) l rest (resume v t) ∧ Prefix dispatch (n+13) r rest (resume v t)) ∧
    linkedRun p d dispatch (n+13) = finish ∧ linkedRun q d dispatch (n+13) = finish := by
  intro reply resume finish
  obtain ⟨env, x, dest, hit⟩ := before.lexical (n := n+3) checked
  have moved := hit.transfer links r
  have target : (executableUnits r).all (fun row => supported row.stmt) = true := by
    rwa [← (aligned links l r).1]
  constructor
  · intro v t returned
    have stored : (Use.bindResult env x).accept v t = .ok .normal (t.assign site.result v) := by
      rw [Use.accept, initVar, dest]
      rfl
    have after := hit.returned (by change 3 ≤ n+3; omega) returned stored
    exact ⟨after, after.transfer links r⟩
  · rw [hit.linked ok, moved.linked target, and_self]
    rw [Pending.invoke, Pending.reply (by change 3 ≤ n+3; omega)]
    simp only [finish, reply, resume, Use.accept, initVar, dest, M.bind_apply]
    cases dispatch (n+3) site.callee .undef [site.argument] {s with region := site.id + 1} <;> rfl

end EsmSplit.Approaches.Operations.MachineOuter

end
