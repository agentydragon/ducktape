module

public import Operations.MachineScopeCheck
public import Operations.MachineSites
public import EsmSplit.CoreJS.MachineArgumentRead

@[expose] public section

namespace EsmSplit.Approaches.Operations.MachineReadArgument

open CoreJS CoreJS.Machine MachineScope

variable {w : World} {env closed : Env} {fn x : Name} {tail : List Expr}
  {r : Nat} {source : Addr} {s : State w}

/-- The tail runs with the exact budget left by the reads. Even an
exception sees the original continuation and the state of its last effect. -/
theorem arguments (args : Args tail) (agree : Agree (freeExprs tail) closed env)
    (k : List Frame) (n : Nat) :
    (Machine.run n (.args env tail, k) : M w Ret) = Machine.run n (.args closed tail, k) :=
  (args.eval agree (k := k) (l := k) ⟨fun _ _ => rfl, fun _ _ => rfl⟩ n).symm

/-- Three steps resolve the callee and three more save the first value.
Do not capture the original callee or argument binding in the tail. -/
theorem enter {f v : Val} (callee : readVar env fn s = .ok f s)
    (first : readVar env x s = .ok v s) (args : Args tail)
    (agree : Agree (freeExprs tail) closed env) (k : List Frame) (n : Nat) :
    Machine.run (n+6) (.expr env (.call (.var fn) (.var x :: tail)), k) s =
      Machine.run n (.args closed tail, .argTail [v] :: .callArgs f .undef :: k) s := by
  change ((Next.over (.callCallee env (.var x :: tail) :: k) <$>
    guarded (do give (.val (← readVar env fn)))) >>= Machine.run (n+4)) s = _
  rw [M.bind_apply, MachineSites.read_ok callee]
  change Machine.run (n+3) (.args env (.var x :: tail), .callArgs f .undef :: k) s = _
  rw [Machine.captureArgument first, arguments args agree]

/-- The same reached-state gate as ReadArgumentFrame, with a machine
scope witness for the remaining operands. Await may expose saved frames. -/
structure Checked (s : State w) (r : Nat) (source : Addr) (env : Env)
    (fn x : Name) (tail : List Expr) where
  site : ArgumentSite s r source env fn x tail
  args : Args tail

def check (s : State w) (r : Nat) (source : Addr) (env : Env)
    (fn x : Name) (tail : List Expr) : Option (Checked s r source env fn x tail) := do
  let site ← argumentSite? s r source env fn x tail
  let ⟨args⟩ ← Args.check tail
  return ⟨site, args⟩

variable (hit : Checked s r source env fn x tail)

def Checked.rest (closed : Env) (k : List Frame) (n : Nat) : M w Ret :=
  Machine.run n (.args closed tail, .argTail [hit.site.first] :: .callArgs hit.site.callee .undef :: k)

theorem Checked.run (agree : Agree (freeExprs tail) closed env) (k : List Frame) (n : Nat) :
    Machine.run (n+6) (.expr env (.call (.var fn) (.var x :: tail)), k) s =
      hit.rest closed k n s :=
  enter hit.site.fnRead.live hit.site.firstRead.live hit.args agree k n

theorem Checked.raised (agree : Agree (freeExprs tail) closed env) (k : List Frame) (n : Nat)
    {err : Val} {t : State w} (raised : hit.rest closed k n s = .throw err t) :
    Machine.run (n+6) (.expr env (.call (.var fn) (.var x :: tail)), k) s = .throw err t :=
  (hit.run agree k n).trans raised

theorem Checked.frame (agree : Agree (freeExprs tail) closed env) (k : List Frame) (n : Nat)
    (rest : FramesAt r (· = source) (hit.rest closed k n) s) :
    FramesAt r (· = source)
      (Machine.run (n+6) (.expr env (.call (.var fn) (.var x :: tail)), k)) s := by
  constructor
  · intro H C
    rw [enter (hit.site.fnRead.put H C) (hit.site.firstRead.put H C) hit.args agree, hit.run agree]
    exact rest.replace H C
  · rw [hit.run agree]
    exact rest.preserves

end EsmSplit.Approaches.Operations.MachineReadArgument

end
