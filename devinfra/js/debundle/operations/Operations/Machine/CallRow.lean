module

public import Operations.JointPlacementMachine
public import Operations.NullaryWriter
public import Operations.SingleArgumentCall
public import Operations.Machine.Capture
public import EsmSplit.CoreJS.BindingUpdate

public section

namespace EsmSplit.Approaches.Operations.CallRow

open CoreJS CoreJS.LinkedBehavior

/-- Resolve the callee in the reached store, then use its dispatch
proof with the actual argument list and exact cost of evaluating it. -/
private def budget {s : State World.probe} {id : Nat} {env : Env} {f : Name}
    {src dest : Addr} {x : Name} {fn value : Val} {mutable : Bool} {post : State World.probe}
    {es : List Expr} {vs : List Val} {cost ticks : Nat}
    (linked : env.vars.lookup f = some src) (live : s.cellAt src = some ⟨some fn, mutable⟩)
    (target : env.vars.lookup x = some dest) (minimum : 3 ≤ cost)
    (args : ∀ w d, SharedPrefix.Arguments (linkState w d {s with region := id+1}) env es vs ticks)
    (dispatch : ∀ w d k, Machine.call k fn .undef vs (linkState w d {s with region := id+1}) =
      if k < cost then .fuel else .ok value (linkState w d post)) :
    MachineDeclaration.Budget s (id, .decl .const x (.call (.var f) es), env) :=
  ⟨cost+ticks+5, {post.assign dest value with region := 0}, by
    intro fuel w _ d
    have run := SharedPrefix.callBudget (s := linkState w d {s with region := id+1}) minimum linked live (args w d) (dispatch w d) x fuel
    change Machine.execStmt fuel env _ {linkState w d s with region := id+1} = _ at run
    change inRegion id (Machine.execStmt fuel env (.decl .const x (.call (.var f) es))) (linkState w d s) = _
    rw [inRegion_result, run]
    by_cases low : fuel < cost+ticks+5 <;> simp only [low, ↓reduceIte, initVar, target] <;> rfl⟩

def check? (s : State World.probe) : (u : LinkedUnit) → Option (MachineDeclaration.Budget s u)
  | (id, .decl .const x (.call (.var f) es), env) => do
    let ⟨src, linked⟩ ← (env.vars.lookup f).attach
    let ⟨dst, target⟩ ← (env.vars.lookup x).attach
    match live : s.cellAt src with
    | some ⟨some fn, _⟩ =>
      let active := {s with region := id+1}
      match shape : es with
      | [] =>
        let h ← NullaryWriter.check? active fn
        return shape.symm ▸ budget (id := id) (es := []) (vs := []) (ticks := 1)
          (cost := h.machineCost) linked live target (by change 3 ≤ 16; decide)
          (fun _ _ => .empty) h.machine
      | [a] =>
        let .isTrue plain := decEq a.argument.1 false | none
        let input ← MachineProjection.derive? (fun _ => True) [] active env a
        -- Keep calls that hand out a closure or object on the ordered path.
        guard input.value.primitive?.isSome
        let h ← SingleArgumentCall.check? active fn input.value
        return shape.symm ▸ budget (id := id) (es := [a]) (vs := [input.value])
          (ticks := input.cost+4) linked live target h.minimum
          (fun w d => .single plain (input.derivation.replay (s := linkState w d active)
            (fun _ mem => by cases mem) (fun _ _ => rfl) (fun _ _ => rfl)))
          h.machine
      | _ => none
    | _ => none
  | _ => none

end EsmSplit.Approaches.Operations.CallRow

end
