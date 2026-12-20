module

public import Operations.Scalar.Schedule

@[expose] public section

namespace EsmSplit.Approaches.Operations.ArithmeticScan

open CoreJS CoreJS.LinkedBehavior ScheduleFrontier

/-- Candidate footprint only. A linked address does not prove a normal,
numeric read at a reached cut. Calls, other operators and missing bindings
are barriers, including when the other row has no reads. -/
def reads (env : Env) : Expr → Option (List Nat)
  | .num _ => some []
  | .var n => return [ScalarSchedule.key (← env.vars.lookup n)]
  | .binary .add l r | .binary .mul l r => return (← reads env l) ++ (← reads env r)
  | _ => none

def footprint : LinkedUnit → Effect
  | (_, .decl kind name rhs, env) => do
    guard (kind != .var)
    let dst := ScalarSchedule.key (← env.vars.lookup name)
    match rhs with
    | .assign (.var name) e =>
      let assigned := ScalarSchedule.key (← env.vars.lookup name)
      return ⟨← reads env e, [assigned, dst]⟩
    | _ => return ⟨← reads env rhs, [dst]⟩
  | _ => none

/-- Build the table once, with the same slot-to-row function as the semantic
plan. Looking up a slot outside the source never yields an access. -/
@[noinline] def effects (row : Nat → LinkedUnit) (n : Nat) : Nat → Effect :=
  let table := Array.ofFn (fun i : Fin n => ArithmeticScan.footprint (row i.val))
  fun i => (table[i]?).join

theorem hitRow {row n i acc} (hit : effects row n i = some acc) :
    ArithmeticScan.footprint (row i) = some acc := by
  by_cases h : i < n
  · simpa [effects, Array.getElem?_eq_getElem, h] using hit
  · simp [effects, h] at hit

/-- Check the candidate order only. Decode slots through source keys even
when the target is supplied in a different order. -/
def probe (rows : List LinkedUnit) (target : List Nat) : Bool :=
  let index := ScheduleIndex.ofKeys (AlignedScalarRows.ids rows) target
  let lookup := AlignedScalarRows.indexedRow (AlignedScalarRows.rowIndex rows)
  index.validate (effects (lookup ∘ ScheduleIndex.slot index.sourceKeys) index.sourceKeys.size)

end EsmSplit.Approaches.Operations.ArithmeticScan

end
