module

public import Operations.JointPlacementMachine
public import Operations.MachineCapture

public section

namespace EsmSplit.Approaches.Operations.PropertyRead

open CoreJS CoreJS.LinkedBehavior

structure Rows (ps : List HostPromise) (ready : State World.probe) (us vs : List LinkedUnit) : Prop where
  comparison : MachineCapture.Comparison ps ready us vs

/-- Publish the checked machine exchange of a direct property capture and a
literal lexical declaration. Numeric markers have their own earlier route. -/
def check? (ps : List HostPromise) (work : MachineFamily.Prepared p q)
    (boundary : Thunk (Option (PLift (MachineFamily.Boundary work.pair)))) :
    Option (JointPlacement.Saved (HostPromise.Worlds ps) work ×
      PLift (Rows ps work.pair.before.ready work.left work.right)) := do
  let ⟨comparison⟩ ← MachineCapture.comparedWith? (fun k e => !(k == .var && (e matches .num _))) ps
    work.pair.before.ready work.left work.right
  let saved ← JointPlacement.finishMachineFor (HostPromise.Worlds ps) work boundary comparison.machine
  return (saved, ⟨⟨comparison⟩⟩)

/-- Neither order of an installed var capture and constant marker can
publish this exact exchange after a write to the observed member. Other
routes may still publish a weaker result. -/
theorem check_after_member_write (ps : List HostPromise) {written : List HostRef}
    {binding owner key : String} {w : World} (hw : HostPromise.Worlds ps w)
    (receiver : w.StableRead (.binding binding) (.identity owner))
    (observed : observedHostProperty owner key = true) (hit : HostRef.property owner key ∈ written)
    (work : MachineFamily.Prepared p q)
    (boundary : Thunk (Option (PLift (MachineFamily.Boundary work.pair))))
    {i j : Nat} {x y : Name} {env scope : Env} {rhs : Expr}
    (order : let read : LinkedUnit := (i, .decl .var x (.get (.prim (.globalRef binding) []) (.str key)), env)
             let marker : LinkedUnit := (j, .decl .const y rhs, scope)
             work.left = [read, marker] ∨ work.left = [marker, read]) :
    check? (HostPromise.withoutReads written ps).1 work boundary = none := by
  cases check? (HostPromise.withoutReads written ps).1 work boundary with
  | none => rfl
  | some result =>
    obtain ⟨a, b, rows, seen, _⟩ := result.2.down.comparison.rows
    dsimp only at order
    rw [rows] at order
    rcases order with h | h <;> cases h <;> rcases seen with first | first <;> cases first
    all_goals
      rename_i capture literal marker apart
      exact (MachineIntrinsicBudget.noCapture_after_member_write ps hw receiver observed hit capture).elim

end EsmSplit.Approaches.Operations.PropertyRead

end
