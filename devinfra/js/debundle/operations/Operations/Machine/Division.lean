module

public import Operations.Machine.Collection

public section

namespace EsmSplit.Approaches.Operations.MachineDivision

open CoreJS CoreJS.LinkedBehavior CoreJS.Machine MachineRegion

variable {w : World} {env : Env} {r : Nat} {R : Addr → Prop} {d : StableIntrinsic}

/-- The completed read leaves the heap untouched. At smaller budgets
the machine can also stop between the binding and property reads. -/
theorem member (native : d.Satisfied w) (direct : d.DirectRead) :
    Operand w r R env d.readExpr := by
  intro k h cont n
  match n with
  | 0 | 1 | 2 | 3 => exact local_outOfFuel
  | 4 | 5 | 6 =>
    have early (n : Nat) :
        (Machine.run (n+4) (.expr env d.readExpr,k) : M w Ret) =
          Machine.run n (.ret (.val (.host d.binding.identity.handle)),.getBase env (.str d.property.key) :: k) := by
      funext s
      exact Evaluates.stableBinding native.1 direct.2.1 _ n
    rw [early]
    exact local_outOfFuel
  | n+7 =>
    have hit :
        (Machine.run (n+7) (.expr env d.readExpr,k) : M w Ret) =
          Machine.run n (.ret (.val d.property.value.val),k) := by
      funext s
      exact Evaluates.intrinsic native direct k n
    rw [hit]
    exact cont n _

theorem operand {e lhs : Expr} {denominator : Float} (shape : StableIntrinsic.ValueShape d e)
    (native : d.Satisfied w) (expr : e = .binary .div lhs (.num denominator)) :
    Operand w r R env e := by
  cases shape with
  | read _ => cases expr
  | registry _ _ _ => cases expr
  | divide direct _ num => exact Operand.binary (by decide) (member native direct) (Operand.literal (v := .num num) rfl)

def check? (ps : List HostPromise) (s : State World.probe) (env : Env) :
    (e : Expr) → Option (MachineCollection.Initializer ps s env e)
  | .binary .div lhs (.num num) => do
    let ⟨d,mem,shape⟩ ← StableIntrinsic.selectValue? (HostPromise.intrinsics ps) (.binary .div lhs (.num num))
    let hit := shape.result
    return ⟨hit.cost,hit.value,s,
      fun _ hw _ => operand shape (HostPromise.intrinsics_worlds hw d mem) rfl,
      fun w hw display => hit.read (HostPromise.intrinsics_worlds hw d mem) (linkState w display s) env⟩
  | _ => none

end EsmSplit.Approaches.Operations.MachineDivision

end
