module

public import EsmSplit.CoreJS.Modules.OrderedLinks

@[expose] public section

namespace CoreJS.HoistedFunctionLink

open LinkedBehavior

variable {w : World} {source : Program}

/-- One direct initializer `const x = f(arg)`, without its suffix. -/
structure TerminalCall where
  id : Nat
  callee : Val
  argument : Val
  result : Addr

def linkedValue (s : State w) (env : Env) (name : Name) : Option Val := do
  let cell ← env.vars.lookup name
  (← s.cellAt cell).value

/-- Resolve both operands in the current state, including writes by earlier calls. -/
def directInitializer? (s : State w) (u : LinkedUnit) : Option TerminalCall :=
  match u with
  | (id, .decl .const x (.call (.var f) [.var arg]), env) =>
    match linkedValue s env f, linkedValue s env arg, env.vars.lookup x with
    | some callee, some value, some result =>
      if s.cellAt result = some ⟨none, false⟩ then some ⟨id, callee, value, result⟩ else none
    | _, _, _ => none
  | _ => none

/-- Check only syntax and linker data. In particular a missing or still
uninitialized operand cannot pass by raising the same error on both sides. -/
def terminalCall? (linked : CheckedLink source World.probe []) : Option TerminalCall :=
  if linked.ready.region = 0 then
    match executableUnits linked with
    | [u] => directInitializer? linked.ready u
    | _ => none
  else none

theorem read_linked {s : State w} {env : Env} {x : Name} {v : Val}
    (ready : linkedValue s env x = some v) : readVar env x s = .ok v s := by
  unfold linkedValue at ready
  cases found : env.vars.lookup x with
  | none => simp [found] at ready
  | some a =>
    cases cell : s.cellAt a with
    | none => simp [found, cell] at ready
    | some binding =>
      obtain ⟨value, mutable⟩ := binding
      simp [found, cell] at ready
      subst value
      simp [readVar, found, M.bind_apply, getState, cell] <;> rfl

end CoreJS.HoistedFunctionLink

end
