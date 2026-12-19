module

public import Operations.MachineExchange
import EsmSplit.CoreJS.SuspendingFuel

public section

namespace EsmSplit.Approaches.Operations.MachineLiveBindings

open CoreJS CoreJS.LinkedBehavior MachineExchange

/-- A successful assignment certifies the mutable cell it wrote. An unknown
row forgets the facts: even a compiled call may write before it suspends. -/
abbrev Live (cs : List Addr) (s : State w) :=
  ∀ c ∈ cs, ∃ v, s.cellAt c = some ⟨some v, true⟩

private structure Transfer (u : LinkedUnit) (before : List Addr) where
  after : List Addr
  holds : ∀ {w} (fuel : Nat) (s t : State w), Live before s →
    Machine.runUnits fuel [u] s = .ok () t → Live after t

private theorem assigned {s t : State w} {env : Env} {name : Name} {c : Addr} {e : Expr} {v : Val}
    (bound : env.vars.lookup name = some c) (lit : e.literalValue? = some v) (id fuel : Nat)
    (done : Machine.runUnits fuel [(id,.decl .var name e,env)] s = .ok () t) :
    ∃ old, s.cellAt c = some ⟨some old,true⟩ ∧ t = {s.assign c v with region := 0} := by
  have more := Machine.Suspending.runUnits_le (Nat.le_add_right fuel 5) [(id,.decl .var name e,env)] s
  rw [done] at more
  have ran := (more.resolve_left (by simp)).symm
  have step := OrderedMachine.literalTwo (w := w) lit env .var name (fuel+3)
  rw [SharedPrefix.finish] at step
  simp only [Machine.runUnits, CoreJS.inRegion, M.bind_apply, modifyState, step,
    BEq.rfl, ↓reduceIte, writeVar, bound, getState] at ran
  have cell : ({s with region := id+1} : State w).cellAt c = s.cellAt c := rfl
  rw [cell] at ran
  cases h : s.cellAt c with
  | none => rw [h] at ran; contradiction
  | some b =>
    obtain ⟨value, mutable⟩ := b
    cases value <;> cases mutable <;> rw [h] at ran <;> try contradiction
    exact ⟨_, rfl, (Res.ok.inj ran).2.symm⟩

private def forget (known : List Addr) (u : LinkedUnit) : Transfer u known := ⟨[], by simp [Live]⟩

private def transfer (known : List Addr) : (u : LinkedUnit) → Transfer u known
  | (id,.decl .var x e,env) => Id.run do
    let some ⟨c,bound⟩ := (env.vars.lookup x).attach | return forget known _
    let some ⟨v,lit⟩ := e.literalValue?.attach | return forget known _
    return ⟨c :: known, by
      intro w fuel s t prev done a mem
      obtain ⟨old,live,rfl⟩ := assigned bound lit id fuel done
      by_cases same : a = c
      · subst a
        exact ⟨v, (s.cellAt_assign_self c v).trans (by rw [live]; rfl)⟩
      · obtain ⟨z, hz⟩ := prev a ((List.mem_cons.mp mem).resolve_left same)
        exact ⟨z, (s.cellAt_assign_other c v a same).trans hz⟩⟩
  | u => forget known u

private structure Prefix (us : List LinkedUnit) (before : List Addr) where
  after : List Addr
  holds : ∀ {w} (fuel : Nat) (s t : State w), Live before s →
    Machine.runUnits fuel us s = .ok () t → Live after t

private def scan (before : List Addr) : (us : List LinkedUnit) → Prefix us before
  | [] => ⟨before, by intro w f s t h ok; cases ok; exact h⟩
  | u :: us =>
    let step := transfer before u
    let tail := scan step.after us
    ⟨tail.after, by
      intro w f s t h ok
      change Machine.runUnits f ([u] ++ us) s = _ at ok
      rw [MachineExchange.append, M.bind_apply] at ok
      cases eq : Machine.runUnits f [u] s with
      | ok unit mid => cases unit; rw [eq] at ok; exact tail.holds f mid t (step.holds f s mid h eq) ok
      | _ => rw [eq] at ok; contradiction⟩

private structure Row (known : List Addr) (u : LinkedUnit) where
  cell : Addr
  reads : List Addr
  frame : ∀ {w} (s : State w), Live known s →
    ∃ x : Framed u s, x.cell = cell ∧ x.reads = reads

private def row? (known : List Addr) : (u : LinkedUnit) → Option (Row known u)
  | (id,.decl kind x e,env) => do
    let ⟨dst,bound⟩ ← (env.vars.lookup x).attach
    if writable : kind ≠ .var ∨ dst ∈ known then
      let destReads := if kind == .var then [dst] else []
      have live {w} (s : State w) (h : Live known s) (var : kind = .var) :=
        h dst (writable.resolve_left (fun ne => ne var))
      match shape : e with
      | .var y =>
        let ⟨src,linked⟩ ← (env.vars.lookup y).attach
        if mem : src ∈ known then
          return ⟨dst, destReads ++ [src], by
            intro w s h
            subst e
            obtain ⟨v,hv⟩ := h src mem
            let p : MachineProjection.Projection s env (.var y) :=
              ⟨[src], v, 1, fun t same _ => MachineProjection.Reads.named (by
                simp only [readVar, linked, M.bind_apply, getState, (same src (by simp)).trans hv]
                rfl)⟩
            refine ⟨Framed.declaration (id := id) p bound (live s h) ?_, rfl, ?_⟩
            · intro a ha; exact ⟨src, by simp [p], by change v = .obj a at ha; simp [hv, ha]⟩
            · cases kind <;> rfl⟩
        else none
      | rhs =>
        let ⟨v,lit⟩ ← rhs.literalValue?.attach
        return ⟨dst, destReads, by
          intro w s h
          subst rhs
          let p : MachineProjection.Projection s env e :=
            ⟨[], v, 1, fun _ _ _ => MachineProjection.Reads.literal lit⟩
          refine ⟨Framed.declaration (id := id) p bound (live s h) ?_, rfl, ?_⟩
          · intro a ha; exact (literalPrimitive lit a ha).elim
          · cases kind <;> rfl⟩
    else none
  | _ => none

private def step? (pre : List LinkedUnit) (a b : LinkedUnit) (tail : List LinkedUnit) :
    Option (PLift (EqualRuns (pre ++ a :: b :: tail) (pre ++ b :: a :: tail))) := do
  let facts := scan [] pre
  let x ← row? facts.after a
  let y ← row? facts.after b
  if safe : x.cell ≠ y.cell ∧ y.cell ∉ x.reads ∧ x.cell ∉ y.reads then
    return ⟨fun w n => funext fun s => afterPrefix (n+2) s pre _ _ (by
      intro mid ran
      have h := facts.holds _ s mid (by simp [Live]) ran
      obtain ⟨l,lcell,lreads⟩ := x.frame mid h
      obtain ⟨r,rcell,rreads⟩ := y.frame mid h
      have same := l.commute r (by simpa only [Framed.Independent,lcell,rcell,lreads,rreads] using safe) (n+2)
      change Machine.runUnits _ ([a,b] ++ tail) mid = Machine.runUnits _ ([b,a] ++ tail) mid
      rw [append, append, M.bind_apply, M.bind_apply, same])⟩
  else none

def check? (us vs : List LinkedUnit) (plan : Option (List Nat)) :=
  MachineExchange.checkSteps? step? us vs plan

end EsmSplit.Approaches.Operations.MachineLiveBindings
end
