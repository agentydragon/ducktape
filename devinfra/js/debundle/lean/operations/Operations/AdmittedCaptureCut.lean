module

public import Operations.CommonValidator
public import Operations.StableProjectionAudit
public import Operations.ReachedCallEffects

public section

namespace EsmSplit.Approaches.Operations.AdmittedCaptureCut

open CoreJS CoreJS.LinkedBehavior MachineIntrinsicBudget ScheduleFrontier ReachedCallEffects

/-- A declaration reads its projected inputs and writes its linked destination.
Including the destination as a read conservatively covers a var's access check. -/
def footprint (c : Capture ps s env x e kind) : Effect :=
  effect (c.dest :: c.source.cells) [c.dest]

/-- Supply the local pair law from a validated crossing at this reached state.
The descriptor and both access checks belong to the same effective promises
and store. Both interpreters retain their original fuel. -/
theorem pair {s : State World.probe} (a : Capture ps s env x e kind)
    (b : Capture ps s scope y rhs peerKind) (i j : Nat)
    (ind : Independent (footprint a) (footprint b))
    (w : World) (hw : HostPromise.Worlds ps w) (d : Display) (n : Nat) :
    let u : LinkedUnit := (i, .decl kind x e, env)
    let v : LinkedUnit := (j, .decl peerKind y rhs, scope)
    let t := linkState w d s
    runUnits n [u,v] t = runUnits n [v,u] t ∧
      Machine.runUnits n [u,v] t = Machine.runUnits n [v,u] t := by
  obtain ⟨reads,writes⟩ := apart ind
  have safe : MachineCapture.First ps s (i, .decl kind x e, env) (j, .decl peerKind y rhs, scope) :=
    .read a b (fun eq => (writes _ List.mem_cons_self).2 (eq ▸ List.mem_cons_self))
      (fun h => (writes _ List.mem_cons_self).1 (List.mem_cons_of_mem _ h))
      (fun h => reads _ (List.mem_cons_of_mem _ h) List.mem_cons_self)
  exact ⟨StableRead.firstRuns safe w hw d n, safe.machine w hw d n⟩

open ScalarSchedule CommonValidator

variable {p q : Program} {links : CheckedProbePair p q} {ps : List HostPromise}

private def effects (a b : Effect) : Nat → Effect
  | 0 => a
  | 1 => b
  | _ => none

/-- Only the leading pair can be inverted. While both rows are enabled
neither has run, and no barrier can have run ahead of them. -/
private def firstCuts {a b : Effect} (h : GuardedPlan.Witness links (effects a b))
    (run : List LinkedUnit → M w Unit) (s : State w)
    (swap : Independent a b → run [unitAt links 0, unitAt links 1] s =
      run [unitAt links 1, unitAt links 0] s) :
    ProjectedSchedule.Cuts h.plan (unitAt links) run s := by
  apply ArithmeticCuts.cuts h.ok _ _ _ (fun E t => E 0 ∨ E 1 ∨ t = s) (.inr (.inr rfl))
  · intro i _ E t u _ en _ _
    match i with
    | 0 => exact .inl (.inr rfl)
    | 1 => exact .inr (.inl (.inr rfl))
    | k+2 =>
      refine .inl (.inl (en.2 0 ⟨by omega, .inr ?_⟩))
      rintro ⟨_,_,_,bad,_⟩
      contradiction
  · intro i _ j _ lt _ ind E t _ ei ej live
    have bound : j < 2 := by
      obtain ⟨_,_,_,hit,_⟩ := ind
      cases j with
      | zero => decide
      | succ j => cases j <;> first | decide | contradiction
    have : i = 0 := by omega
    have : j = 1 := by omega
    subst i j
    have eq := (live.resolve_left ei.1).resolve_left ej.1
    exact eq.symm ▸ swap ind

/-- Check the two actual leading declarations in the common ready state.
Subsequent rows remain barriers even when their syntax is familiar. -/
def leading (ps : List HostPromise) (prep : PreparedSlots links) :
    Except String (ViewFor ps links) := do
  unless 2 ≤ prep.index.sourceKeys.size do throw "missing leading pair"
  let row := prep.rows.lookup ∘ ScheduleIndex.slot prep.index.sourceKeys
  have same : row = unitAt links := by
    dsimp only [row]
    rw [prep.rows.agrees, prep.exactIndex]
    rfl
  match u : row 0, v : row 1 with
  | (i, .decl k x e, env), (j, .decl l y rhs, scope) =>
    let some a := capture? ps links.before.ready env x e k | throw "unsupported first capture"
    let some b := capture? ps links.before.ready scope y rhs l | throw "unsupported second capture"
    return .guarded (effects (footprint a) (footprint b)) fun h => .ok ⟨by
      rw [same] at u v
      constructor
      · intro w hw d n
        refine ⟨firstCuts h _ _ ?_⟩
        intro ind
        rw [u,v]
        exact (pair a b i j ind w hw d n).1
      · intro w hw d n
        refine ⟨firstCuts h _ _ ?_⟩
        intro ind
        rw [u,v]
        exact (pair a b i j ind w hw d n).2⟩
  | _, _ => throw "expected two leading declarations"

end EsmSplit.Approaches.Operations.AdmittedCaptureCut

end
