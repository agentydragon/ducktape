module

public import Operations.IsolatedInitializer
public import Operations.Machine.Exchange

public section

namespace EsmSplit.Approaches.Operations.KeptCrossing

open CoreJS CoreJS.LinkedBehavior MachineExchange IsolatedInitializer

/-- Successful local rows can allocate objects as well as write bindings.
Only their own region changes, so previously established facts about a
different region survive at the very same budget. -/
theorem local_kept {w : World} {s t : State w} {r id fuel : Nat} {env : Env} {stmt : Stmt}
    (away : r ≠ id+1) (loc : Local (id+1) R (Machine.execStmt fuel env stmt : M w Flow))
    (ran : Machine.runUnits fuel [(id,stmt,env)] s = .ok () t) : Kept r s t := by
  simp only [Machine.runUnits, M.bind_apply] at ran
  cases eq : CoreJS.inRegion id (Machine.execStmt fuel env stmt) s with
  | ok f u =>
    rw [eq] at ran
    cases ran
    obtain ⟨H,C,rfl⟩ := loc.inRegion_put eq
    refine ⟨fun a h => ?_, fun a h => ?_⟩
    · change (s.put (id+1) H C).cellAt a = _
      simp [State.cellAt_put, h, away]
    · change (s.put (id+1) H C).objAt a = _
      simp [State.objAt_put, h, away]
  | _ => rw [eq] at ran <;> contradiction

private def tail? (r : Nat) : (us : List LinkedUnit) →
    Option (PLift (∀ w fuel (s t : State w), Machine.runUnits fuel us s = .ok () t → Kept r s t))
  | [] => some ⟨by intro w fuel s t ran; cases ran; exact ⟨fun _ _ => rfl, fun _ _ => rfl⟩⟩
  | u :: us => do
    if away : r ≠ u.id+1 then
      let ⟨loc⟩ ← MachineRegion.localFor? (r-1) u
      let ⟨tail⟩ ← tail? r us
      return ⟨by
        intro w fuel s t ran
        change Machine.runUnits fuel ([u] ++ us) s = _ at ran
        rw [append, M.bind_apply] at ran
        cases eq : Machine.runUnits fuel [u] s with
        | ok v mid =>
          cases v; rw [eq] at ran
          have first := local_kept away (loc w fuel) eq
          have last := tail w fuel mid t ran
          exact ⟨fun a h => (last.cells a h).trans (first.cells a h),
            fun a h => (last.objects a h).trans (first.objects a h)⟩
        | _ => rw [eq] at ran <;> contradiction⟩
    else none

def prefix? (snapshot : State World.probe) (hidden : Addr) : (pre : List LinkedUnit) →
    Option (PLift (∀ w d fuel t, Machine.runUnits fuel pre (linkState w d snapshot) = .ok () t →
      Kept hidden.region snapshot t))
  | [] => some ⟨by intro w d fuel t ran; cases ran; exact ⟨fun _ _ => rfl, fun _ _ => rfl⟩⟩
  | first :: rest => do
    let ⟨start⟩ ← IsolatedInitializer.check? snapshot hidden first
    let ⟨tail⟩ ← tail? hidden.region rest
    return ⟨by
      intro w d fuel t ran
      change Machine.runUnits fuel ([first] ++ rest) _ = _ at ran
      rw [append, M.bind_apply] at ran
      cases eq : Machine.runUnits fuel [first] (linkState w d snapshot) with
      | ok u mid =>
        cases u; rw [eq] at ran
        have a := start w d fuel mid eq
        have b := tail w fuel mid t ran
        exact ⟨fun c hc => (b.cells c hc).trans (a.cells c hc),
          fun c hc => (b.objects c hc).trans (a.objects c hc)⟩
      | _ => rw [eq] at ran <;> contradiction⟩

/-- Quantify over actual linked starts; the snapshot is used to resolve
the callee, never as the execution of the shared prefix. -/
abbrev At (snapshot : State World.probe) (pre : List LinkedUnit) (a b : LinkedUnit) :=
  ∀ w d fuel mid, Machine.runUnits fuel pre (linkState w d snapshot) = .ok () mid →
    Machine.runUnits fuel [a,b] mid = Machine.runUnits fuel [b,a] mid

private def callLeft? (snapshot : State World.probe) (pre : List LinkedUnit) :
    (a b : LinkedUnit) → Option (PLift (At snapshot pre a b))
  | (id, .decl .const x (.call (.var f) []), env), (j, .decl kind y rhs, other) => do
    let c ← SharedPrefix.callee? snapshot env f
    let ⟨dst,bound⟩ ← (env.vars.lookup x).attach
    let ⟨mark,peer⟩ ← (other.vars.lookup y).attach
    let ⟨v,lit⟩ ← rhs.literalValue?.attach
    if lex : kind ≠ .var then
      if sep : dst ≠ mark ∧ mark ∉ c.src :: c.summary.cells then
        if within : c.fn.region = c.src.region ∧ ∀ a ∈ c.summary.cells, a.region = c.src.region then
          let ⟨keep⟩ ← prefix? snapshot c.src pre
          return ⟨by
            intro w d fuel mid ran
            have k := keep w d fuel mid ran
            let l := Framed.constantCall c bound id mid (fun a h => k.cells a (by
              rcases List.mem_cons.mp h with eq | mem
              · exact eq ▸ rfl
              · exact within.2 a mem)) ((k.objects c.fn within.1).trans c.found)
            let p : MachineProjection.Projection mid other rhs :=
              ⟨[], v, 1, fun _ _ _ => MachineProjection.Reads.literal lit⟩
            let r := Framed.declaration (id := j) (kind := kind) p peer (fun h => (lex h).elim)
              (fun a h => (literalPrimitive lit a h).elim)
            apply l.commute r _ fuel
            refine ⟨sep.1, sep.2, ?_⟩
            change dst ∉ (if kind == .var then mark :: [] else [])
            simp [beq_iff_eq, lex]⟩
        else none
      else none
    else none
  | _, _ => none

private def pair? (snapshot : State World.probe) (pre : List LinkedUnit) (a b : LinkedUnit) :
    Option (PLift (At snapshot pre a b)) :=
  match a.stmt with
  | .decl .const _ (.call _ _) => callLeft? snapshot pre a b
  | _ => (callLeft? snapshot pre b a).map fun h => ⟨fun w d fuel mid ran => (h.down w d fuel mid ran).symm⟩

/-- A per-crossing producer for the linked-start predicate of the common
script checker. Keep the world, display, and fuel abstract. -/
def step? (snapshot : State World.probe) (pre : List LinkedUnit) (a b : LinkedUnit) :
    Option (PLift (∀ w n (s : State w), (∃ d, s = linkState w d snapshot) → ∀ mid,
      Machine.runUnits (n+2) pre s = .ok () mid →
      Machine.runUnits (n+2) [a,b] mid = Machine.runUnits (n+2) [b,a] mid)) := do
  let ⟨pair⟩ ← pair? snapshot pre a b
  return ⟨by
    intro w n s start mid ran
    obtain ⟨d, hs⟩ := start
    exact pair w d (n+2) mid (hs ▸ ran)⟩

end EsmSplit.Approaches.Operations.KeptCrossing
end
