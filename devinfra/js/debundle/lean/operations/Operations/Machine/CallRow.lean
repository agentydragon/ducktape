module

public import Operations.JointPlacementMachine
public import Operations.NullaryWriter
public import Operations.NumericCall
public import Operations.Machine.Capture
public import EsmSplit.CoreJS.BindingUpdate

public section

namespace EsmSplit.Approaches.Operations.CallRow

open CoreJS CoreJS.LinkedBehavior

/-- Machine cost and full poststate of a declaration at the reached cut. -/
inductive Replayed (s : State World.probe) : LinkedUnit → State World.probe → Nat → Prop where
  | writer {id env f x src fn mutable dest}
      (linked : env.vars.lookup f = some src) (live : s.cellAt src = some ⟨some fn, mutable⟩)
      (target : env.vars.lookup x = some dest) (call : NullaryWriter.Checked {s with region := id+1} fn) :
      Replayed s (id, .decl .const x (.call (.var f) []), env)
        {call.post.assign dest call.value with region := 0} (call.machineCost+6)
  | numeric {id env f x arg src fn mutable dest}
      (linked : env.vars.lookup f = some src) (live : s.cellAt src = some ⟨some fn, mutable⟩)
      (target : env.vars.lookup x = some dest) (call : NumericCall.Checked {s with region := id+1} fn arg) :
      Replayed s (id, .decl .const x (.call (.var f) [.num arg]), env)
        {call.post.assign dest call.value with region := 0} (call.machineCost+10)

private def replay? (s : State World.probe) : (u : LinkedUnit) →
    Option ((t : State World.probe) × (m : Nat) × PLift (Replayed s u t m))
  | (id, .decl .const x (.call (.var f) []), env) => do
    let ⟨src, linked⟩ ← (env.vars.lookup f).attach
    let ⟨dst, target⟩ ← (env.vars.lookup x).attach
    match live : s.cellAt src with
    | some ⟨some fn, _⟩ =>
      let h ← NullaryWriter.check? {s with region := id+1} fn
      return ⟨_, _, ⟨.writer linked live target h⟩⟩
    | _ => none
  | (id, .decl .const x (.call (.var f) [.num arg]), env) => do
    let ⟨src, linked⟩ ← (env.vars.lookup f).attach
    let ⟨dst, target⟩ ← (env.vars.lookup x).attach
    match live : s.cellAt src with
    | some ⟨some fn, _⟩ =>
      let h ← NumericCall.check? {s with region := id+1} fn arg
      return ⟨_, _, ⟨.numeric linked live target h⟩⟩
    | _ => none
  | _ => none

private def Replayed.budget {s u t m} (h : Replayed s u t m) : MachineDeclaration.Budget s u :=
  ⟨m, t, by
    intro fuel w _ d
    cases h with
    | @writer id env f x src fn mutable dest linked live target call =>
      let active := linkState w d {s with region := id+1}
      have run := SharedPrefix.callBudget (s := active) (cost := call.machineCost) (by change 3 ≤ 16; decide) linked live
        (call.machine w d) x fuel
      change Machine.execStmt fuel env (.decl .const x (.call (.var f) []))
        {linkState w d s with region := id+1} = _ at run
      change inRegion id (Machine.execStmt fuel env (.decl .const x (.call (.var f) [])) ) (linkState w d s) = _
      rw [inRegion_result, run]
      by_cases low : fuel < call.machineCost+6 <;> simp only [low, ↓reduceIte, initVar, target] <;> rfl
    | @numeric id env f x arg src fn mutable dest linked live target call =>
      let active := linkState w d {s with region := id+1}
      have run := SharedPrefix.numericCallBudget (s := active) call.minimum linked live
        (call.machine w d) x fuel
      change Machine.execStmt fuel env (.decl .const x (.call (.var f) [.num arg]))
        {linkState w d s with region := id+1} = _ at run
      change inRegion id (Machine.execStmt fuel env (.decl .const x (.call (.var f) [.num arg])) ) (linkState w d s) = _
      rw [inRegion_result, run]
      by_cases low : fuel < call.machineCost+10 <;> simp only [low, ↓reduceIte, initVar, target] <;> rfl⟩

def check? (s : State World.probe) (u : LinkedUnit) : Option (MachineDeclaration.Budget s u) := do
  let ⟨_, _, ⟨hit⟩⟩ ← replay? s u
  return hit.budget

end EsmSplit.Approaches.Operations.CallRow

end
