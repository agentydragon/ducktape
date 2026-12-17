module

public import Operations.JointPlacementMachine
public import Operations.MachineCapture

public section

namespace EsmSplit.Approaches.Operations.PropertyRead

open CoreJS CoreJS.LinkedBehavior

structure Rows (ps : List HostPromise) (ready : State World.probe) (us vs : List LinkedUnit) : Prop where
  comparison : MachineCapture.Comparison ps ready us vs

/-- Publish the checked machine exchange of a direct property capture and a
literal lexical declaration. Leave conditional pairs to the earlier route. -/
def check? (ps : List HostPromise) (work : MachineFamily.Prepared p q)
    (boundary : Thunk (Option (PLift (MachineFamily.Boundary work.pair)))) :
    Option (JointPlacement.Saved (HostPromise.Worlds ps) work ×
      PLift (Rows ps work.pair.before.ready work.left work.right)) := do
  let ⟨comparison⟩ ← MachineCapture.comparedWith? (fun k e rhs => !MachineCapture.useConditional k e rhs) ps
    work.pair.before.ready work.left work.right
  let saved ← JointPlacement.finishMachineFor (HostPromise.Worlds ps) work boundary comparison.machine
  return (saved, ⟨⟨comparison⟩⟩)

private theorem check_of_noCapture (ps : List HostPromise) {e : Expr}
    (work : MachineFamily.Prepared p q)
    (boundary : Thunk (Option (PLift (MachineFamily.Boundary work.pair))))
    {i j : Nat} {x y : Name} {env scope : Env} {rhs : Expr} {kind : DeclKind}
    (notLiteral : e.literalValue? = none)
    (absent : MachineIntrinsicBudget.Capture ps work.pair.before.ready i env x e kind → False)
    (order : let read : LinkedUnit := (i, .decl kind x e, env)
             let marker : LinkedUnit := (j, .decl .const y rhs, scope)
             work.left = [read, marker] ∨ work.left = [marker, read]) :
    check? ps work boundary = none := by
  cases check? ps work boundary with
  | none => rfl
  | some result =>
    obtain ⟨capture⟩ := result.2.down.comparison.capture notLiteral order
    exact (absent capture).elim

/-- Replacing the binding rules out the exchange even for constant properties. -/
theorem check_after_binding_write (ps : List HostPromise) {written : List HostRef}
    {binding : String} {key : JSString} (hit : HostRef.binding binding ∈ written)
    (work : MachineFamily.Prepared p q)
    (boundary : Thunk (Option (PLift (MachineFamily.Boundary work.pair))))
    {i j : Nat} {x y : Name} {env scope : Env} {rhs : Expr} {kind : DeclKind}
    (order : let read : LinkedUnit := (i, .decl kind x (.get (.prim (.globalRef binding) []) (.str key)), env)
             let marker : LinkedUnit := (j, .decl .const y rhs, scope)
             work.left = [read, marker] ∨ work.left = [marker, read]) :
    check? (HostPromise.withoutReads written ps).1 work boundary = none := by
  exact check_of_noCapture (e := .get (.prim (.globalRef binding) []) (.str key)) _ work boundary rfl
    (MachineIntrinsicBudget.noCapture_after_write ps hit) order

/-- Neither order of an installed capture and constant marker can
publish this exact exchange after a write to the observed member. Other
routes may still publish a weaker result. -/
theorem check_after_member_write (ps : List HostPromise) {written : List HostRef}
    {binding owner key : String} {w : World} (hw : HostPromise.Worlds ps w)
    (receiver : w.StableRead (.binding binding) (.identity owner))
    (observed : observedHostProperty owner key = true) (hit : HostRef.property owner key ∈ written)
    (work : MachineFamily.Prepared p q)
    (boundary : Thunk (Option (PLift (MachineFamily.Boundary work.pair))))
    {i j : Nat} {x y : Name} {env scope : Env} {rhs : Expr} {kind : DeclKind}
    (order : let read : LinkedUnit := (i, .decl kind x (.get (.prim (.globalRef binding) []) (.str key)), env)
             let marker : LinkedUnit := (j, .decl .const y rhs, scope)
             work.left = [read, marker] ∨ work.left = [marker, read]) :
    check? (HostPromise.withoutReads written ps).1 work boundary = none := by
  exact check_of_noCapture (e := .get (.prim (.globalRef binding) []) (.str key)) _ work boundary rfl
    (MachineIntrinsicBudget.noCapture_after_member_write ps hw receiver observed hit) order

end EsmSplit.Approaches.Operations.PropertyRead

end
