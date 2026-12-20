module

public import Operations.Machine.LiteralPeer
public import Operations.Machine.Schedule
public import Operations.Machine.Prefix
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
  | [u] => do
    let ⟨i, cert⟩ ← literal? u
    return ⟨i, .one cert⟩
  | u :: v :: vs => do
    let ⟨i, cert⟩ ← literal? u
    let ⟨j, rest⟩ ← block? (v :: vs)
    return ⟨max i j, .cons cert rest⟩

private def low? (pre : List LinkedUnit) (pivot : LinkedUnit) (n k : Nat) (initial : State w) :
    Option (PLift (∀ s, Machine.runUnits n pre initial = .ok () s → n < k →
      MachineReadWindow.step n pivot s = .fuel ∨ ∃ f t, MachineReadWindow.step n pivot s = .ok f t)) := do
  if enough : k ≤ n then return ⟨fun _ _ short => False.elim (by omega)⟩
  match p : Machine.runUnits n pre initial with
  | .ok () reached =>
    match step : MachineReadWindow.step n pivot reached with
    | .fuel => return ⟨fun _ ok _ => by rw [p] at ok; cases ok; exact Or.inl step⟩
    | .ok f t => return ⟨fun _ ok _ => by rw [p] at ok; cases ok; exact Or.inr ⟨f, t, step⟩⟩
    | _ => none
  | _ => none

private structure Insertion (us vs : List LinkedUnit) where
  pre : List LinkedUnit
  rows : List LinkedUnit
  pivot : LinkedUnit
  tail : List LinkedUnit
  cost : Nat
  block : Block rows cost
  split : us = pre ++ (rows ++ pivot :: tail)
  ordered : MachineExchange.Ordered (pre ++ pivot :: (rows ++ tail)) vs

private def insertion? (us vs : List LinkedUnit) (script : Option (List Nat)) :
    Option (Insertion us vs) := do
  let some (i :: steps) := script | none
  let start := i - steps.length
  guard ((List.range (steps.length+1)).reverse.map (start+·) == i :: steps)
  let ⟨before, last, pivot, tail, cut⟩ ← ExchangeScript.position? us i
  let .decl .const _ e := pivot.stmt | none
  guard ((e matches .var _) || e.literalValue?.isSome)
  let pre := before.take start
  let rows := before.drop start ++ [last]
  let ⟨k, block⟩ ← block? rows
  let ⟨ordered⟩ ← (MachineExchange.checkOrdered (pre ++ pivot :: (rows ++ tail)) vs).toOption
  have split : us = pre ++ (rows ++ pivot :: tail) := by
    rw [cut]
    change before ++ last :: pivot :: tail = before.take start ++ ((before.drop start ++ [last]) ++ pivot :: tail)
    rw [List.append_assoc, ← List.append_assoc, List.take_append_drop]
    rfl
  return ⟨pre, rows, pivot, tail, k, block, split, ordered⟩

private theorem Insertion.runs (m : Insertion us vs) (n : Nat) (s : State w)
    (low : ∀ t, Machine.runUnits (n+2) m.pre s = .ok () t → n+2 < m.cost →
      MachineReadWindow.step (n+2) m.pivot t = .fuel ∨ ∃ f t', MachineReadWindow.step (n+2) m.pivot t = .ok f t') :
    Machine.runUnits (n+2) us s = Machine.runUnits (n+2) vs s := by
  rw [m.split]
  exact (m.block.cross (n+2) m.pre m.tail m.pivot s low).trans (congrFun (m.ordered.runs w n) s)

/-- Adjacent swaps are self-inverse. A rightward insertion gives a leftward
insertion on the target when the same positions are replayed last-to-first.
Both orientations still check the reconstructed rows against the other link. -/
private def eitherDirection? {R : List LinkedUnit → List LinkedUnit → Prop}
    (symm : ∀ {a b}, R a b → R b a)
    (left : (a b : List LinkedUnit) → Option (List Nat) → Option (PLift (R a b)))
    (us vs : List LinkedUnit) (script : Option (List Nat)) : Option (PLift (R us vs)) :=
  left us vs script <|> (do
    let ⟨rev⟩ ← left vs us (script.map List.reverse)
    return ⟨symm rev⟩)

/-- Replay a supplied insertion at one reached bound. -/
def check? (initial : State w) (us vs : List LinkedUnit) (n : Nat) (script : Option (List Nat)) :
    Option (PLift (Machine.runUnits (n+2) us initial = Machine.runUnits (n+2) vs initial)) := do
  eitherDirection? (R := fun a b => Machine.runUnits (n+2) a initial = Machine.runUnits (n+2) b initial)
    Eq.symm (fun a b steps => do
      let m ← insertion? a b steps
      let ⟨low⟩ ← low? m.pre m.pivot (n+2) m.cost initial
      return ⟨m.runs n initial low⟩) us vs script

/-- Check the already oriented insertion, including the actual target captures. -/
def preparedLeft? (ready : State World.probe) (a b : List LinkedUnit) (steps : Option (List Nat)) :
    Option (PLift (MachineFamily.PrefixRuns (fun _ => True) ready a b)) := do
  let m ← insertion? a b steps
  let pre ← MachinePrefix.prefixBudget? ready m.pre false
  let decl ← MachineDeclaration.scalar? pre.next m.pivot
  return ⟨by
    intro w _ d n
    apply m.runs
    intro t ok _
    rw [pre.run _ _ trivial] at ok
    split at ok <;> cases ok
    have ran := decl.run (n+2) w trivial d
    split at ran
    · exact Or.inl ran
    · exact Or.inr ⟨_, _, ran⟩⟩

/-- The first crossed pair determines which side contains the declaration.
A rejected insertion cannot try the positions again in reverse. -/
def prepared? (work : MachineFamily.Prepared p q) (plan : Thunk (Option (List Nat))) :
    Option (PLift (MachineFamily.PrefixRuns (fun _ => True) work.pair.before.ready work.left work.right)) := do
  let some (i :: steps) := plan.get | none
  let u ← work.left[i]?
  if u.stmt matches .expr .. then
    preparedLeft? work.pair.before.ready work.left work.right (some (i :: steps))
  else
    let ⟨rev⟩ ← preparedLeft? work.pair.before.ready work.right work.left (some (i :: steps).reverse)
    return ⟨fun w hw d n => (rev w hw d n).symm⟩

/-- Lift a comparison of the actual prepared prefixes across their checked
common suffix. This proves only the requested pre-job checkpoint. -/
theorem before (work : MachineFamily.Prepared p q) (suffix : MachineFamily.Schedule work.pair work.count)
    (runs : MachineFamily.PrefixRuns (fun _ => True) work.pair.before.ready work.left work.right)
    (w : World) (d : Display) (n : Nat) :
    beforeJobs w d (n+2) p = beforeJobs w d (n+2) q := by
  apply suffix.activeBefore
  rw [← work.left_active, ← work.right_active]
  exact runs w trivial d n

end EsmSplit.Approaches.Operations.MachineLiteralScript
end
