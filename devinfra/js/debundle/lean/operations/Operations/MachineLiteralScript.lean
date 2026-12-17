module

public import Operations.MachineLiteralPeer
public import EsmSplit.CoreJS.ExchangeScript

public section

namespace EsmSplit.Approaches.Operations.MachineLiteralScript

open CoreJS MachineLiteralPeer

/-- Nonempty consecutive discarded literals; every row receives the full fuel. -/
inductive Block : List LinkedUnit → Nat → Prop where
  | one : Complete u k → Block [u] k
  | cons : Complete u k → Block us j → Block (u :: us) (max k j)

private theorem row (h : Complete u k) (n : Nat) (s : State w) (tail : List LinkedUnit) :
    Machine.runUnits n (u :: tail) s = if n < k then .fuel else Machine.runUnits n tail {s with region := 0} := by
  change ((MachineReadWindow.step n u >>= fun _ => Machine.runUnits n tail) s) = _
  rw [M.bind_apply, h w s n]
  by_cases short : n < k <;> simp only [short, ↓reduceIte]

theorem Block.run (h : Block us k) (n : Nat) (s : State w) (tail : List LinkedUnit) :
    Machine.runUnits n (us ++ tail) s = if n < k then .fuel else Machine.runUnits n tail {s with region := 0} := by
  induction h generalizing s with
  | one cert => exact row cert n s tail
  | @cons u i rest j cert _ ih =>
    rw [List.cons_append, row cert, ih]
    have hmax : n < max i j ↔ n < i ∨ n < j := by omega
    by_cases short : n < i <;> simp [hmax, short]

theorem Block.cross (h : Block us k) (n : Nat) (pre tail : List LinkedUnit) (pivot : LinkedUnit)
    (initial : State w) (low : ∀ s, Machine.runUnits n pre initial = .ok () s → n < k →
      MachineReadWindow.step n pivot s = .fuel ∨ ∃ f t, MachineReadWindow.step n pivot s = .ok f t) :
    Machine.runUnits n (pre ++ (us ++ pivot :: tail)) initial =
      Machine.runUnits n (pre ++ pivot :: (us ++ tail)) initial := by
  apply MachineExchange.afterPrefix
  intro s ran
  rw [h.run]
  change (if n < k then .fuel else (MachineReadWindow.step n pivot >>= fun _ => Machine.runUnits n tail)
    {s with region := 0}) = ((MachineReadWindow.step n pivot >>= fun _ => Machine.runUnits n (us ++ tail)) s)
  have reset : MachineReadWindow.step n pivot {s with region := 0} = MachineReadWindow.step n pivot s := rfl
  have after {f t} (ok : MachineReadWindow.step n pivot s = .ok f t) :
      Machine.runUnits n (us ++ tail) t = if n < k then .fuel else Machine.runUnits n tail t := by
    obtain ⟨_, _, rfl⟩ := inRegion_ok_state ok
    exact h.run ..
  by_cases short : n < k
  · rcases low s ran short with exhausted | ⟨f, t, ok⟩
    · simp only [M.bind_apply, short, ↓reduceIte, exhausted]
    · simp only [M.bind_apply, short, ↓reduceIte, ok, after ok]
  · simp only [M.bind_apply, short, ↓reduceIte, reset]
    cases result : MachineReadWindow.step n pivot s with
    | ok f t => simp only [after result, short, ↓reduceIte]
    | _ => rfl

private def literal? : (u : LinkedUnit) → Option {k : Nat // Complete u k}
  | (id, .expr (.seq (.num a) (.num b)), env) => some ⟨7, comma env id a b⟩
  | (id, .expr e, env) => do
    let ⟨_, hit⟩ ← e.literalValue?.attach
    return ⟨4, literal env id hit⟩
  | _ => none

private def block? : (us : List LinkedUnit) → Option {k : Nat // Block us k}
  | [] => none
  | u :: us => do
    let ⟨i, cert⟩ ← literal? u
    match us with
    | [] => return ⟨i, .one cert⟩
    | v :: vs =>
      let ⟨j, rest⟩ ← block? (v :: vs)
      return ⟨max i j, .cons cert rest⟩

private def low? (pre : List LinkedUnit) (pivot : LinkedUnit) (n k : Nat) (initial : State w) :
    Option (PLift (∀ s, Machine.runUnits n pre initial = .ok () s → n < k →
      MachineReadWindow.step n pivot s = .fuel ∨ ∃ f t, MachineReadWindow.step n pivot s = .ok f t)) := do
  if enough : k ≤ n then return ⟨fun _ _ short => False.elim (by omega)⟩
  let .ok () reached := p : Machine.runUnits n pre initial | none
  match step : MachineReadWindow.step n pivot reached with
  | .fuel => return ⟨fun _ ok _ => by rw [p] at ok; cases ok; exact Or.inl step⟩
  | .ok f t => return ⟨fun _ ok _ => by rw [p] at ok; cases ok; exact Or.inr ⟨f, t, step⟩⟩
  | _ => none

/-- Check one contiguous insertion from a saved script after admission by the
schedule checker. Only the declaration shapes in the measured route qualify.
The final comparison includes the entire linked suffix and its captures. -/
def check? (initial : State w) (us vs : List LinkedUnit) (n : Nat) (script : Option (List Nat)) :
    Option (PLift (Machine.runUnits (n+2) us initial = Machine.runUnits (n+2) vs initial)) := do
  let some (i :: steps) := script | none
  let start := i - steps.length
  guard ((List.range (steps.length+1)).reverse.map (start+·) == i :: steps)
  let ⟨before, last, pivot, tail, cut⟩ ← ExchangeScript.position? us i
  let .decl .const _ e := pivot.stmt | none
  guard ((e matches .var _) || e.literalValue?.isSome)
  let pre := before.take start
  let rows := before.drop start ++ [last]
  let ⟨k, block⟩ ← block? rows
  let ⟨low⟩ ← low? pre pivot (n+2) k initial
  let ⟨ordered⟩ ← (MachineExchange.checkOrdered (pre ++ pivot :: (rows ++ tail)) vs).toOption
  have split : us = pre ++ (rows ++ pivot :: tail) := by
    rw [cut]
    simp [pre, rows, ← List.append_assoc]
  return ⟨by rw [split]; exact (block.cross (n+2) pre tail pivot initial low).trans (congrFun (ordered.runs w n) initial)⟩

end EsmSplit.Approaches.Operations.MachineLiteralScript
end
