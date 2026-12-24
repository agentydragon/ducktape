module

public import Checker.Machine.Declaration
public import EsmSplit.CoreJS.GuardedPropertyWrite
import EsmSplit.CoreJS.Machine.MachineExpression
import EsmSplit.CoreJS.RegionLocal
import EsmSplit.CoreJS.SuspendingFuel

public section

namespace Debundle.Checker.MachineOwnWrite

open CoreJS CoreJS.Machine CoreJS.LinkedBehavior

/-- PutValue runs after both operands. Entering and discarding the
assignment takes three further transitions, including the final return. -/
theorem budget {w : World} {s t : State w} {env : Env} {base rhs : Expr} {key : String}
    {i j : Nat} {a : Addr} {v : Val} {id : Nat}
    (receiver : MachineProjection.Reads {s with region := id+1} env base i (.obj a))
    (value : MachineProjection.Reads {s with region := id+1} env rhs j v)
    (put : ∀ n, setProp (call n) (.obj a) (.str key) v {s with region := id+1} = .ok () t)
    (fuel : Nat) :
    inRegion id (execStmt fuel env (.expr (.assign (.member base (.str key)) rhs))) s =
      if fuel < i+j+7+3 then .fuel else .ok .normal {t with region := 0} := by
  have assigned := Evaluates.assignMember receiver value put
  apply Suspending.resultAtBoundary (k := i+j+7+2)
    (fun le => Suspending.unitStep_le le id env _ s)
  · rw [inRegion_result]
    have short : execStmt (i+j+7+2) env (.expr (.assign (.member base (.str key)) rhs))
        {s with region := id+1} = .fuel := by
      rw [show i+j+7+2 = 1+(i+j+7)+1 by omega]
      change (Machine.run (1+(i+j+7)) (.expr env (.assign (.member base (.str key)) rhs), [.exprStmt])
        >>= Ret.flow?) {s with region := id+1} = _
      rw [M.bind_apply,assigned]
      rfl
    rw [short]
  · apply inRegion_of
    rw [show i+j+7+2+1 = 2+(i+j+7)+1 by omega]
    change (Machine.run (2+(i+j+7)) (.expr env (.assign (.member base (.str key)) rhs), [.exprStmt])
      >>= Ret.flow?) {s with region := id+1} = _
    rw [M.bind_apply,assigned]
    rfl

/-- Re-resolve both operands at the reached state. The object address,
not the spelling of the receiver, determines the heap update. -/
def check? (s : State World.probe) : (u : LinkedUnit) → Option (MachineDeclaration.Budget s u)
  | (id,.expr (.assign (.member base (.str (.text key))) rhs),env) => do
    let receiver ← MachineProjection.derive? (MachineDeclaration.Readable fun _ => false) [] s env base
    let ⟨.obj a,address⟩ := (⟨receiver.value,rfl⟩ : {v // receiver.value = v}) | none
    let ⟨o,found⟩ ← (s.objAt a).attach
    if ok : a.region ≠ 0 ∧ o.proxy = none ∧ o.array = false ∧ o.integerView = none then
      match field : o.props.lookup (.str key) with
      | some (.data _ true e c) =>
        let value ← MachineProjection.derive? (MachineDeclaration.Readable fun _ => false) [] s env rhs
        let heap := s.heap.modify a.region (·.modify a.index (Obj.withWrite (Obj.replaceData key value.value e c)))
        return ⟨receiver.cost+value.cost+7+3, {s with heap, region := 0}, by
          intro fuel w _ d
          let start := {linkState w d s with region := id+1}
          have read := receiver.derivation.replay (s := start) (by simp [StableIntrinsic.Worlds])
            (fun _ _ => rfl) (fun f _ => f.same fun _ => rfl)
          rw [address] at read
          have result := value.derivation.replay (s := start) (by simp [StableIntrinsic.Worlds])
            (fun _ _ => rfl) (fun f _ => f.same fun _ => rfl)
          refine budget (id := id) (s := linkState w d s) (t := {start with heap}) read result ?_ fuel
          intro n
          have obj : start.objAt a = some o := found
          rw [setProp_ownWritable _ _ _ obj ok.2.1 ok.2.2.1 ok.2.2.2 field,writeObj_of_region ok.1]
          rfl⟩
      | _ => none
    else none
  | _ => none

end Debundle.Checker.MachineOwnWrite
end
