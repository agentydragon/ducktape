module

public import Operations.IndexedCopySuffix
public import Operations.LiteralChain
public import Operations.LinkedSeedCopies

public section

namespace EsmSplit.Approaches.Operations.SeededSchedule

open CoreJS CoreJS.LinkedBehavior ScalarFrames IndexedCopySuffix ScheduleFrontier

private structure Both (us vs : List LinkedUnit) (s : State World.probe) : Prop where
  eval : ∀ w d n, runUnits n us (linkState w d s) = runUnits n vs (linkState w d s)
  mach : ∀ w d n, Machine.runUnits n us (linkState w d s) = Machine.runUnits n vs (linkState w d s)

private def seedValue? (s : State World.probe) (a : Addr) :
    Option { v : Val // s.cellAt a = some ⟨some v, false⟩ } :=
  match s.cellAt a with
  | some ⟨some v, false⟩ => some ⟨v, rfl⟩
  | _ => none

private def guarded (u : LinkedUnit) (s : State World.probe) (src : Addr) : Bool :=
  match resolve u with
  | none => false
  | some c => decide (c.binding.src = src) && match s.cellAt c.binding.dest with
    | some ⟨some _, true⟩ => true
    | _ => false

private theorem sound {u : LinkedUnit} {s : State World.probe} {src v}
    (seed : s.cellAt src = some ⟨some v, false⟩) (ok : guarded u s src = true) :
    ∃ c : Copy u, resolve u = some c ∧ c.binding.src = src ∧ GuardedSeed.Guard c.binding s v := by
  unfold guarded at ok
  cases h : resolve u with
  | none => simp [h] at ok
  | some c =>
    simp only [h, Bool.and_eq_true, decide_eq_true_eq] at ok
    obtain ⟨same, dest⟩ := ok
    refine ⟨c, rfl, same, by rw [same]; exact seed, ?_⟩
    split at dest
    · exact ⟨_, by assumption⟩
    · contradiction

/-- All guards must hold after the literal prefix. Check them before the
schedule so a later bad binding takes priority over any inversion. -/
private def suffix (xs ys : List Nat) (row : Nat → LinkedUnit)
    (s : State World.probe) (src : Addr) :
    Except String (PLift (Both (xs.map row) (ys.map row) s)) := do
  let some ⟨v, seed⟩ := seedValue? s src | throw "seed not live"
  let idx := ScheduleIndex.ofKeys xs ys
  let .isTrue all := (inferInstance : Decidable
    (∀ i ∈ idx.source, guarded (rowAt idx row i) s src = true))
    | throw "expected copies of the producer"
  have ready : Ready idx row src v s := fun i hi => sound seed (all i hi)
  have actual (w : World) (d : Display) : Ready idx row src v (linkState w d s) := by
    intro i hi
    obtain ⟨c, found, shared, g⟩ := ready i hi
    exact ⟨c, found, shared, g.ofBindings rfl rfl⟩
  have keep (w : World) : Keep w := by
    intro e f x y p q a b t value ga gb share
    exact GuardedSeedPair.preserve ga gb share
  if ok : idx.validate (effects idx row) then
    return ⟨⟨fun w d n => by
      simpa [idx, ScheduleIndex.ofKeys] using IndexedCopySuffix.evaluator ok (actual w d) (keep w) n,
      fun w d n => by
      simpa [idx, ScheduleIndex.ofKeys] using IndexedCopySuffix.machine ok (actual w d) (keep w) n⟩⟩
  else throw "conflicting copy schedule"

/-- Transport the entire ordered prefix, so each indexed copy sees the
same source and destination records checked at the probe cut. -/
theorem post_linkState {us} (chain : LiteralChain.Writes us) (s : State World.probe)
    (w : World) (d : Display) :
    chain.post (linkState w d s) = linkState w d (chain.post s) := by
  induction chain generalizing s with
  | nil => rfl
  | cons x xs ih => exact ih {s.assign x.cell x.value with region := 0}

private def rows (s : State World.probe) (row : Nat → LinkedUnit)
    (pre : List Nat) (producer : Nat) (xs ys : List Nat) :
    Except String (PLift (Both ((pre ++ xs).map row) ((pre ++ ys).map row) s)) := do
  let some chain := LiteralChain.check? (pre.map row) | throw "nonliteral prefix"
  let some write := Write.check? (row producer) | throw "missing producer"
  let ⟨a⟩ ← suffix xs ys row (chain.post s) write.cell
  return ⟨⟨by
    intro w d n
    have app := OrderedRows.append (runUnits n (W := w)) (execStmt n) (fun _ _ => rfl) rfl
    rw [List.map_append, List.map_append, app, app, M.bind_apply, M.bind_apply, LiteralChain.evaluator chain]
    by_cases low : n < 2 ∧ (pre.map row).isEmpty = false
    · rw [ite_eq_left low]
    rw [ite_eq_right low, post_linkState chain]
    exact a.eval w d n, by
    intro w d n
    have app := OrderedRows.append (Machine.runUnits n (W := w)) (Machine.execStmt n) (fun _ _ => rfl) rfl
    rw [List.map_append, List.map_append, app, app, M.bind_apply, M.bind_apply, LiteralChain.machine chain]
    by_cases low : n < 4 ∧ (pre.map row).isEmpty = false
    · rw [ite_eq_left low]
    rw [ite_eq_right low, post_linkState chain]
    exact a.mach w d n⟩⟩

open AlignedScalarRows

/-- Supply the common prefix before the producer. All remaining units must copy its cell. -/
def certifyPair (pair : CheckedProbePair p q) (prior : List Nat) (producer : Nat) :
    Except String (PLift (LinkedSeedCopies.Certificate p q)) := do
  let ⟨align⟩ ← AlignedScalarRows.check pair
  let pre := prior ++ [producer]
  let xs := (source pair).drop pre.length
  let ys := (target pair).drop pre.length
  let .isTrue l := decEq (source pair) (pre ++ xs) | throw "source prefix"
  let .isTrue r := decEq (target pair) (pre ++ ys) | throw "candidate prefix"
  let ⟨ex⟩ ← rows pair.before.ready (row pair) pre producer xs ys
  return ⟨⟨by
    intro w d n
    simp only [runProgram, M.bind_apply, link_from_probe pair.before w d, link_from_probe pair.after w d, ← align.ready]
    apply (congrFun (align.left.eval n) _).trans
    refine Eq.trans ?_ (congrFun (align.right.eval n) _).symm
    change runUnits n ((source pair).map (row pair)) _ = runUnits n ((target pair).map (row pair)) _
    rw [l, r]
    exact ex.eval w d n, by
    intro w d n
    simp only [beforeJobs, M.bind_apply, link_from_probe pair.before w d, link_from_probe pair.after w d, ← align.ready]
    apply (align.left.machine n _).trans
    refine Eq.trans ?_ (align.right.machine n _).symm
    change Machine.runUnits n ((source pair).map (row pair)) _ =
      Machine.runUnits n ((target pair).map (row pair)) _
    rw [l, r]
    exact ex.mach w d n⟩⟩

def check (p q : Program) (prior : List Nat) (producer : Nat) :
    Except String (PLift (LinkedSeedCopies.Certificate p q)) := do
  certifyPair (← checkProbePair p q) prior producer

end EsmSplit.Approaches.Operations.SeededSchedule

end
