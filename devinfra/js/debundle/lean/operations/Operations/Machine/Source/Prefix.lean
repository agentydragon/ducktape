module

public import Operations.Machine.CallBoundary
public import Operations.Machine.Source.CallFrame

@[expose] public section

namespace EsmSplit.Approaches.Operations.SourceCallFrame

open CoreJS SourceReadFrame

variable {W : World} {s : State W}

/-- Both argument forms spend ten steps reaching the call hook. A lexical
argument must already have a value in the current state. -/
def machineArgument? {env : Env} {f : Name} {callee : Val} (read : readVar env f s = .ok callee s)
    (x : Name) (arg : Expr) (n : Nat) :
    Option {v // Machine.execStmt (n + 15) env (.decl .const x (.call (.var f) [arg])) s =
      (Machine.call (n + 5) callee .undef [v] >>= fun y => initVar env x y >>= fun _ => pure .normal) s} := do
  match shape : arg with
  | .num a =>
    return ⟨.num a, by
      rw [shape]
      exact (MachineCallBoundary.Reached.number read x a (n + 2)).initializer⟩
  | .var a =>
    match input : readVar env a s with
    | .ok v t =>
      return ⟨v, by
        rw [readVar_success_state input] at input
        rw [shape]
        exact MachineSites.initializer (n := n) (k := .lexical) (x := x) (f := f) (arg := a) read input⟩
    | _ => none
  | _ => none

/-- The helper runs in the unit's allocation region, and its result goes
to the cell found in the declaration's environment. Check both writes. -/
def machineStep? (rows : List Nat) (n : Nat) (s : State W) (u : LinkedUnit) :
    Option (PLift (Bounded rows s (inRegion u.id (Machine.execStmt (n + 15) u.env u.stmt)))) := do
  if outside : u.id + 1 ∉ rows then
    if let some ⟨frame⟩ := MachineRegion.local? W (n + 7) u.id u then
      return ⟨fun _ _ ran => Kept.inRegion outside frame ran⟩
    match shape : u.stmt with
    | .decl .const x (.call (.var f) [arg]) =>
      match slot : u.env.vars.lookup x with
      | some dest =>
        if away : dest.region ∉ rows then
          let start := {s with region := u.id + 1}
          match read : readVar u.env f start with
          | .ok (.obj a) t =>
            have callee : readVar u.env f start = .ok (.obj a) start := by
              rw [readVar_success_state read] at read
              exact read
            let ⟨v, eq⟩ ← machineArgument? callee x arg n
            let ⟨call⟩ ← machineCall? rows start a [v]
            return ⟨by
              intro flow after ran
              obtain ⟨_, exec, rfl⟩ := inRegion_ok_state ran
              rw [shape, eq] at exec
              obtain ⟨value, mid, called, rest⟩ := bind_ok exec
              obtain ⟨_, _, stored, done⟩ := bind_ok rest
              cases done
              have kept := (call (n + 5) value mid called).trans (init_kept slot away stored)
              exact ⟨kept.cell, kept.obj, kept.display⟩⟩
          | _ => none
        else none
      | none => none
    | _ => none
  else none

/-- Certify each reached unit before running it. A later helper may use
an alias introduced by any preceding declaration. Return the actual
successor together with its execution and preservation evidence. -/
def machinePrefix? (rows : List Nat) (n : Nat) (s : State W) : (xs : List LinkedUnit) →
    Option {t // Machine.runUnits (n + 15) xs s = .ok () t ∧ Kept rows s t}
  | [] => some ⟨s, rfl, fun _ _ => rfl, fun _ _ => rfl, rfl⟩
  | u :: us => do
    let ⟨head⟩ ← machineStep? rows n s u
    match ran : inRegion u.id (Machine.execStmt (n + 15) u.env u.stmt) s with
    | .ok flow mid =>
      let ⟨t, tail, kept⟩ ← machinePrefix? rows n mid us
      return ⟨t, by
        change (inRegion u.id (Machine.execStmt (n + 15) u.env u.stmt) >>= fun _ =>
          Machine.runUnits (n + 15) us) s = _
        rw [M.bind_apply, ran]
        exact tail, (head flow mid ran).trans kept⟩
    | _ => none

end EsmSplit.Approaches.Operations.SourceCallFrame

end
