module

public import Operations.MachineInitializer
public import Operations.OrderedMachine
public import EsmSplit.CoreJS.LinkWorld
public import EsmSplit.CoreJS.Reachability

public section

namespace EsmSplit.Approaches.Operations.SharedPrefix

open CoreJS CoreJS.Machine CoreJS.LinkedBehavior

/-- For the supported lexical initializers, evaluating the binding identifier
and initializing the cell depend only on the linked heap and bindings.
The world and display are parameters, not observations. -/
private def Step (s : State World.probe) (n id : Nat) (env : Env) (stmt : Stmt)
    (next : State World.probe) : Prop :=
  ∀ w d, inRegion id (Machine.execStmt (n+8) env stmt) (linkState w d s) =
    .ok .normal (linkState w d next)

private def step? (s : State World.probe) (n id : Nat) (env : Env) (x : Name) (e : Expr) :
    Option {next // Step s n id env (.decl .const x e) next} := do
  match bound : env.vars.lookup x with
  | none => none
  | some dest =>
    let write := fun v => {s.assign dest v with region := 0}
    match he : e with
    | .var f =>
      match linked : env.vars.lookup f with
      | some src =>
        match cell : s.cellAt src with
        | some ⟨some v, mutable⟩ =>
          return ⟨write v, by
            intro w d
            rw [he]
            let localState := {linkState w d s with region := id + 1}
            have live : readVar env f localState = .ok v localState := by
              have stored : localState.cellAt src = some ⟨some v, mutable⟩ := cell
              simp only [readVar, linked, M.bind_apply, getState, stored]
              rfl
            unfold CoreJS.inRegion
            simp only [M.bind_apply, modifyState]
            rw [aliasInitializer live .const x n]
            simp only [initVar, bound]
            rfl⟩
        | _ => none
      | none => none
    | .call (.var f) [] =>
      match linked : env.vars.lookup f with
      | some src =>
        match cell : s.cellAt src with
        | some ⟨some (.obj a), _⟩ =>
          match found : s.objAt a with
          | some o =>
            match plain : o.proxy, code : o.code with
            | none, some (.closure (.mk _ .normal _ [] [.ret (.num value)] _) _ []) =>
              if enough : 8 ≤ n then
                return ⟨write (.num value), by
                  intro w d
                  rw [he]
                  let localState := {linkState w d s with region := id + 1}
                  have call := constantInitializer (s := localState) linked cell found plain code x (n-8)
                  rw [show n-8+16 = n+8 by omega] at call
                  unfold CoreJS.inRegion
                  simp only [M.bind_apply, modifyState]
                  rw [call]
                  simp only [initVar, bound]
                  rfl⟩
              else none
            | _, _ => none
          | _ => none
        | _ => none
      | _ => none
    | other =>
      match lit : other.literalValue? with
      | some v =>
        return ⟨write v, by
          intro w d
          rw [he, OrderedMachine.literal lit, finish env .const x v (n+3)]
          simp only [initVar, bound]
          rfl⟩
      | _ => none

/-- Construct a single post-state that describes the machine run for
every instantiation of a link snapshot. Check each read in the state left
by its predecessors, including writes to a callee's binding. -/
def check? (s : State World.probe) (n : Nat) (us : List LinkedUnit) :
    Option {next : State World.probe // ∀ w d,
      Machine.runUnits (n+8) us (linkState w d s) = .ok () (linkState w d next)} :=
  match us with
  | [] => some ⟨s, fun _ _ => rfl⟩
  | (id, .decl .const x e, env) :: tail => do
    let ⟨mid, first⟩ ← step? s n id env x e
    let ⟨last, rest⟩ ← check? mid n tail
    return ⟨last, by
      intro w d
      simp only [Machine.runUnits, M.bind_apply, first w d]
      exact rest w d⟩
  | _ => none

end EsmSplit.Approaches.Operations.SharedPrefix

end
