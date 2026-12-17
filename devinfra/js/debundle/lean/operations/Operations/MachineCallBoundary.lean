module

public import Operations.MachineSites

@[expose] public section

namespace EsmSplit.Approaches.Operations.MachineCallBoundary

open CoreJS CoreJS.Machine

variable {w : World}

/-- Stop after evaluating all arguments. Requiring the entire frame stack
keeps a nested call inside an operand from becoming the open request. -/
structure Request (w : World) where
  env : Env
  dest : Name
  callee : Val
  args : List Val
  state : State w
  spare : Nat

def Request.config (a : Request w) : Config :=
  (.ret (.vals a.args), [.callArgs a.callee .undef, .declStmt a.env .const a.dest])

def Request.dispatch (a : Request w) : M w Val :=
  Machine.call (a.spare + 3) a.callee .undef a.args

/-- Each step uses the remaining bound, including nested calls. -/
inductive Reached (a : Request w) : Nat → Config → State w → Prop where
  | here : Reached a (a.spare + 4) a.config a.state
  | next {n : Nat} {c c' : Config} {s t : State w}
      (running : c.stop? = (none : Option (M w Ret)))
      (moved : step (Machine.hooks w n) c s = .ok c' t)
      (later : Reached a n c' t) : Reached a (n + 1) c s

variable {a : Request w} {fuel : Nat} {cfg : Config} {s : State w}

theorem Reached.run (h : Reached a fuel cfg s) :
    Machine.run fuel cfg s = Machine.run (a.spare + 4) a.config a.state := by
  induction h with
  | here => rfl
  | @next n c _ start _ running moved _ ih =>
    rw [Machine.run, running]
    change (step (Machine.hooks w n) c >>= Machine.run n) start = _
    simp only [M.bind_apply, moved]
    exact ih

theorem Reached.initializer {env : Env} {x : Name} {f : Expr} {args : List Expr}
    (h : Reached a fuel (.stmt env (.decl .const x (.call f args)), []) s) :
    Machine.execStmt fuel env (.decl .const x (.call f args)) s =
      (a.dispatch >>= fun v => initVar a.env a.dest v >>= fun _ => pure .normal) a.state := by
  have cut : Machine.execStmt fuel env (.decl .const x (.call f args)) s =
      (Machine.run (a.spare + 4) a.config >>= Ret.flow?) a.state := by
    simp only [Machine.execStmt, M.bind_apply, h.run]
  -- A singleton argument list can also precede an await. Here the next
  -- frame is callArgs, so the machine always takes the dispatch step.
  have running : a.config.stop? = (none : Option (M w Ret)) := by
    unfold Request.config
    cases a.args with
    | nil => rfl
    | cons _ rest => cases rest <;> rfl
  refine cut.trans ?_
  rw [Machine.run, running]
  exact congrFun (MachineSites.applyCall a.env a.dest a.dispatch a.spare) a.state

def boundary : (n : Nat) → (c : Config) → (s : State w) →
    Option { a : Request w // Reached a n c s }
  | n + 4, (.ret (.vals args), [.callArgs callee .undef, .declStmt env .const x]), t =>
    some ⟨⟨env, x, callee, args, t, n⟩, .here⟩
  | _, _, _ => none

def locate : (n : Nat) → (c : Config) → (s : State w) →
    Except String { a : Request w // Reached a n c s }
  | 0, _, _ => throw "initializer exhausted fuel"
  | n + 1, c, t => do
    if let some hit := boundary (n + 1) c t then return hit
    match running : c.stop? (W := w) with
    | some _ => throw "initializer stopped before dispatch"
    | none =>
      match moved : step (Machine.hooks w n) c t with
      | .ok c' u =>
        let ⟨found, later⟩ ← locate n c' u
        return ⟨found, .next running moved later⟩
      | _ => throw "initializer step failed"

end EsmSplit.Approaches.Operations.MachineCallBoundary

end
