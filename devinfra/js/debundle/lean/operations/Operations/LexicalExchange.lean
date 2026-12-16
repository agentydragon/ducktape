module

public import Operations.EffectBridge
public import EsmSplit.CoreJS.ExactProjectedSwap

public section

namespace EsmSplit.Approaches.Operations.LexicalExchange

open CoreJS CoreJS.LinkedBehavior

variable {w : World}

/-- A lexical initializer that copies a cell or writes a primitive literal.
At low fuel it cannot even finish the RHS. Otherwise its entire update is
determined by its declared inputs, including when copying a reference. -/
structure Step (u : LinkedUnit) where
  dest : Addr
  reads : List Addr
  short : ∀ {w} n (s : State w), n < 2 → unitStep n u s = .fuel
  finish : ∀ {w} n (s : State w),
    (∀ a ∈ reads, ∃ v, (s.cellAt a).bind Binding.value = some v) →
    ∃ v, ∀ t : State w, CellsAgree (· ∈ reads) t s →
      unitStep (n+2) u t = .ok .normal {t.assign dest v with region := 0}

private def step? : (u : LinkedUnit) → Option (Step u)
  | (id, .decl kind x e, env) => do
    if lexical : kind ≠ .var then
      match target : env.vars.lookup x with
      | none => none
      | some dest =>
        have small : ∀ {w} n (s : State w), n < 2 →
            unitStep n (id, .decl kind x e, env) s = .fuel := by
          intro w n s hn
          match n with
          | 0 => rfl
          | 1 => cases kind <;> rfl
          | n+2 => omega
        match lit : e.literalValue? with
        | some v => return ⟨dest, [], small, by
            intro w n s _
            refine ⟨v, fun t _ => ?_⟩
            cases kind with
            | var => contradiction
            | let_ | «const» =>
              simp only [unitStep, LinkedUnit.id, LinkedUnit.env, runUnit, CoreJS.inRegion,
                execStmt, evalExpr_literalValue lit, pure_bind, initVar, target]
              rfl⟩
        | none =>
          match he : e with
          | .var input =>
            match source : env.vars.lookup input with
            | none => none
            | some src => return ⟨dest, [src], small, by
                subst e
                intro w n s live
                obtain ⟨v, hv⟩ := live src (by simp)
                refine ⟨v, fun t same => ?_⟩
                have read : readVar env input {t with region := id+1} =
                    .ok v {t with region := id+1} := by
                  obtain ⟨⟨val, mutable⟩, found, value⟩ := Option.bind_eq_some_iff.mp hv
                  cases val with
                  | none => contradiction
                  | some a =>
                    cases value
                    have current := (same src (by simp)).trans found
                    simp [readVar, source, getState, M.bind_apply, State.cellAt] at current ⊢
                    rw [current]
                    rfl
                cases kind with
                | var => contradiction
                | let_ | «const» =>
                  simp only [unitStep, LinkedUnit.id, LinkedUnit.env, runUnit,
                    CoreJS.inRegion, execStmt, evalExpr, M.bind_apply, modifyState, read, initVar, target]
                  rfl⟩
          | _ => none
    else none
  | _ => none

def Live (s : State w) (xs : List Addr) : Prop :=
  ∀ a ∈ xs, ∃ v, (s.cellAt a).bind Binding.value = some v

variable {a b : LinkedUnit}

/-- Equal updates also preserve the allocation region reset. -/
theorem commute (x : Step a) (y : Step b)
    (safe : x.dest ≠ y.dest ∧ y.dest ∉ x.reads ∧ x.dest ∉ y.reads)
    (n : Nat) (s : State w) (left : Live s x.reads) (right : Live s y.reads) :
    runUnits n [a,b] s = runUnits n [b,a] s := by
  rw [runUnits_cons_apply, runUnits_cons_apply n b]
  match n with
  | 0 => rw [x.short 0 s (by decide), y.short 0 s (by decide)]
  | 1 => rw [x.short 1 s (by decide), y.short 1 s (by decide)]
  | n+2 =>
    obtain ⟨v, hx⟩ := x.finish n s left
    obtain ⟨u, hy⟩ := y.finish n s right
    have kept (reads : List Addr) (cell : Addr) (value : Val) (free : cell ∉ reads) :
        CellsAgree (· ∈ reads) {s.assign cell value with region := 0} s := by
      intro addr member
      exact State.cellAt_assign_other s cell value addr (fun h => free (h ▸ member))
    have states :
        {({s.assign x.dest v with region := 0}).assign y.dest u with region := 0} =
          {({s.assign y.dest u with region := 0}).assign x.dest v with region := 0} := by
      simpa only [State.assign] using
        congrArg (fun t : State w => {t with region := 0}) (s.assign_comm x.dest y.dest v u safe.1)
    simp only [hx s (.refl _ _), hy s (.refl _ _), runUnits_cons_apply,
      hy _ (kept _ _ v safe.2.2), hx _ (kept _ _ u safe.2.1), states]

private def Tracks (ready : State World.probe) (known : List Addr) (s : State w) : Prop :=
  (∀ c, (ready.cellAt c).isSome → (s.cellAt c).isSome) ∧ Live s known

private theorem advance {ready : State World.probe} {known : List Addr}
    {s : State w} (h : Tracks ready known s) {c : Addr} (present : (ready.cellAt c).isSome)
    (v : Val) : Tracks ready (c :: known) {s.assign c v with region := 0} := by
  have cell := h.1 c present
  obtain ⟨b, hb⟩ := Option.isSome_iff_exists.mp cell
  constructor
  · intro a ha
    change ((s.assign c v).cellAt a).isSome = true
    by_cases same : a = c
    · subst a; simp [State.cellAt_assign_self, hb]
    · rw [State.cellAt_assign_other _ _ _ _ same]; exact h.1 a ha
  · intro a ha
    change ∃ value, ((s.assign c v).cellAt a).bind Binding.value = some value
    by_cases same : a = c
    · subst a; exact ⟨v, by rw [State.cellAt_assign_self, hb]; rfl⟩
    · rw [State.cellAt_assign_other _ _ _ _ same]
      exact h.2 a ((List.mem_cons.mp ha).resolve_left same)

/-- The current prefix, not the original order, establishes all lexical
inputs. A stopped prefix never has to establish a postcondition. -/
private def scan? (ready : State World.probe) (known : List Addr) :
    (pre : List LinkedUnit) → Option (Σ out : List Addr, PLift
      (∀ {w} n (s t : State w), Tracks ready known s →
        runUnits n pre s = .ok () t → Tracks ready out t))
  | [] => some ⟨known, ⟨by intro w n s t h run; cases run; exact h⟩⟩
  | u :: tail => do
    let x ← step? u
    if ok : (ready.cellAt x.dest).isSome ∧ ∀ a ∈ x.reads, a ∈ known then
      let ⟨out, ⟨more⟩⟩ ← scan? ready (x.dest :: known) tail
      return ⟨out, ⟨by
        intro w n s t track run
        rw [runUnits_cons_apply] at run
        match n with
        | 0 => rw [x.short 0 s (by decide)] at run; contradiction
        | 1 => rw [x.short 1 s (by decide)] at run; contradiction
        | n+2 =>
          obtain ⟨v, step⟩ := x.finish n s (fun a ha => track.2 a (ok.2 a ha))
          rw [step s (.refl _ _)] at run
          exact more _ _ _ (advance track ok.1 v) run⟩⟩
    else none

/-- Validate both footprints and discharge the TDZ obligations from the
current schedule. The equal result includes the prefix's abrupt states. -/
def check? (ready : State World.probe) (pre : List LinkedUnit) (a b : LinkedUnit) :
    Option (PLift (ExactProjectedSwap.EqualRuns ready (pre ++ [a,b]) (pre ++ [b,a]))) := do
  let left ← EffectBridge.derive? a.stmt
  let right ← EffectBridge.derive? b.stmt
  let x ← step? a
  let y ← step? b
  let ⟨safe⟩ ← EffectBridge.check? [left,right] 0 1 a b x.dest y.dest x.reads y.reads
  let ⟨known, ⟨scan⟩⟩ ← scan? ready [] pre
  if live : (∀ c ∈ x.reads, c ∈ known) ∧ (∀ c ∈ y.reads, c ∈ known) then
    return ⟨by
      intro w display n
      simp only [runUnits_append, M.bind_apply]
      cases ran : runUnits n pre (linkState w display ready) with
      | ok _ s =>
        have track := scan n (linkState w display ready) s ⟨fun _ h => h, by simp [Live]⟩ ran
        exact commute x y safe n s (fun c h => track.2 _ (live.1 c h))
          (fun c h => track.2 _ (live.2 c h))
      | _ => rfl⟩
  else none

end EsmSplit.Approaches.Operations.LexicalExchange

end
