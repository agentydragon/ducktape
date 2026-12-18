module

public import EsmSplit.CoreJS.BindingUpdate
public import EsmSplit.CoreJS.ExactProjectedSwap
public import EsmSplit.CoreJS.LinkWorld
public import EsmSplit.CoreJS.LinkedImage
public import EsmSplit.CoreJS.LinkedPivotCheck
public import EsmSplit.CoreJS.ReachedStringEval
public import EsmSplit.CoreJS.AppendExchange

public section

namespace CoreJS.AppendExchange

open LinkedBehavior StringAppendSwap

variable {w : World} {c : Addr} {v : Option Val}

/-- A local initializer can capture the cell, but a successful step
replaces only its own region. -/
private theorem keep {u : LinkedUnit} (ok : localPivotOk u = true)
    (away : c.region ≠ u.id + 1) {s t : State w} {n : Nat} {f : Flow}
    (before : Has s c v) (ran : runUnit n u.env u.id u.stmt s = .ok f t) : Has t c v := by
  obtain ⟨mid, done, rfl⟩ := runUnit_ok ran
  obtain ⟨h, cells, rfl, _⟩ := localPivotOk_sound ok n _ _ _ _ (Sees.refl rfl) done
  change (State.put {s with region := u.id + 1} (u.id + 1) h cells).cellAt c = _
  simp only [State.cellAt_put, away, ↓reduceIte]
  exact before

private theorem initialized {env : Env} {x : Name} {k : DeclKind} {a : JSString}
    (linked : env.vars.lookup x = some c) {s t : State w} {n id : Nat} {f : Flow}
    (before : Has s c v) (ran : runUnit n env id (.decl k x (.str a)) s = .ok f t) :
    Has t c (some (.str a)) := by
  match n with
  | 0 | 1 => cases k <;> contradiction
  | n + 2 =>
    have assigned : t = {s.assign c (.str a) with region := 0} := by
      have active : ({s with region := id + 1} : State w).cellAt c = some ⟨v, true⟩ := before
      cases k <;> cases v <;>
        simp only [runUnit, inRegion_result, execStmt, evalExpr, pure_bind, initVar, writeVar,
          linked, M.bind_apply, getState, active] at ran <;> cases ran <;> rfl
    rw [assigned]
    change (s.assign c (.str a)).cellAt c = _
    rw [State.cellAt_assign_self, show s.cellAt c = _ from before]
    rfl

private def appendUnit (id : Nat) (env : Env) (x : Name) (b : String) : LinkedUnit :=
  (id, .expr (.assignOp (.var x) .add (.str (.text b))), env)

private theorem appendRun {env : Env} {x : Name} {a : String} {s : State w}
    (reached : ReachedString s env x c a) (b : String) (id n : Nat) :
    unitStep n (appendUnit id env x b) s =
      if n < 3 then .fuel else .ok .normal {s.assign c (.str (.text (a ++ b))) with region := 0} := by
  match n with
  | 0 | 1 | 2 => rfl
  | k+3 =>
    rw [ite_eq_right (show ¬k+3 < 3 by omega)]
    have hit := (reached.atState {s with region := id+1} rfl).eval b k
    simp only [appendUnit, unitStep, LinkedUnit.id, LinkedUnit.env, LinkedUnit.stmt, runUnit,
      inRegion_result, execStmt, M.bind_apply, hit]
    rfl

abbrev EqualRuns (ready : State World.probe) (us vs : List LinkedUnit) :=
  ∀ w display n, runUnits n us (linkState w display ready) = runUnits n vs (linkState w display ready)

private abbrev Reached (n : Nat) (start s : State w) :=
  ∃ pre, runUnits n pre start = .ok () s

private theorem reachedStep {start s t : State w} (u : LinkedUnit) {n : Nat} {f : Flow}
    (seen : Reached n start s) (ran : unitStep n u s = .ok f t) : Reached n start t := by
  obtain ⟨pre, atPre⟩ := seen
  refine ⟨pre ++ [u], ?_⟩
  rw [runUnits_append, M.bind_apply, atPre]
  change runUnits n [u] s = _
  rw [runUnits_cons_apply, ran]
  rfl

/-- Commute the real write at a reached state. A uniform exhausted pivot
also exhausts after a successful append; a successful pivot changes only
its own region, so it preserves the foreign text and commutes with its write. -/
private theorem direct {ready : State World.probe} {env : Env} {x : Name} {a : String}
    {id : Nat} (b : String) {pivot : LinkedUnit} (locality : localPivotOk pivot = true)
    (away : c.region ≠ pivot.id+1)
    (uniform : UniformUnit (fun w d => linkState w d ready) pivot)
    {s : State w} {display : Display} {n : Nat} (seen : Reached n (linkState w display ready) s)
    (text : ReachedString s env x c a) :
    runUnits n [appendUnit id env x b, pivot] s = runUnits n [pivot, appendUnit id env x b] s := by
  let app := appendUnit id env x b
  let value := Val.str (.text (a ++ b))
  have first := appendRun text b id n
  change unitStep n app s = if n < 3 then .fuel else .ok .normal {s.assign c value with region := 0} at first
  change runUnits n [app,pivot] s = runUnits n [pivot,app] s
  obtain ⟨pre, ran⟩ := seen
  rcases uniform w n with stop | done
  · have short := stop display pre s ran
    by_cases low : n < 3
    · rw [ite_eq_left low] at first
      simp only [runUnits_cons_apply, first, short]
    · rw [ite_eq_right low] at first
      obtain ⟨later, after⟩ := reachedStep app (start := linkState w display ready) ⟨pre, ran⟩ first
      simp only [runUnits_cons_apply, first, short, stop display later _ after]
  · obtain ⟨f, t, pivotRun⟩ := done display pre s ran trivial
    have kept := keep (c := c) locality away text.live pivotRun
    have last := appendRun (text.atState t (kept.trans text.live.symm)) b id n
    change unitStep n app t = if n < 3 then .fuel else .ok .normal {t.assign c value with region := 0} at last
    by_cases low : n < 3
    · rw [ite_eq_left low] at first last
      simp only [runUnits_cons_apply, first, pivotRun, last]
    · rw [ite_eq_right low] at first last
      obtain ⟨mid, hit, rfl⟩ := runUnit_ok pivotRun
      have sees : Sees (pivot.id+1) (fun _ => False)
          {s with region := pivot.id+1} {s.assign c value with region := pivot.id+1} := by
        refine ⟨rfl, rfl, rfl, ?_, nofun⟩
        simp only [State.assign, Array.getElem?_modify, away, ↓reduceIte]
      obtain ⟨H, C, rfl, moved⟩ := localPivotOk_sound locality n _ _ _ _ sees hit
      have after := runUnit_of (id := pivot.id) (s := {s.assign c value with region := 0}) moved
      change unitStep n pivot {s.assign c value with region := 0} =
        .ok f {((s.assign c value).put (pivot.id+1) H C) with region := 0} at after
      simp only [runUnits_cons_apply, first, pivotRun, after, last]
      have same := congrArg (fun u : State w => runUnits n [] {u with region := 0})
        (State.assign_put s c value away H C).symm
      exact same

/-- Interpret the linked crossing at the recursive replay boundary. -/
theorem replay {ready pre u pivot} (cert : AppendExchange.Certificate ready pre u pivot)
    (peer : AppendExchange.Closure ready pivot → UniformUnit (fun w d => linkState w d ready) pivot) :
    EqualRuns ready (pre ++ [u, pivot]) (pre ++ [pivot, u]) := by
  cases cert with
  | append linked _ locality away initial tracked closure =>
    intro w display n
    exact tracked.congr (runUnits n) (unitStep n) (fun _ _ => rfl)
      (fun h d v ran => keep h d v ran) (fun h v ran => initialized h v ran)
      (P := Reached n (linkState w display ready)) (fun u _ _ _ h ran => reachedStep u h ran)
      (fun _ seen live => direct _ locality away (peer closure) seen ⟨linked, live⟩)
      ⟨[], rfl⟩ initial

end CoreJS.AppendExchange

namespace CoreJS.ExactProjectedSwap

open LinkedBehavior

theorem certReplay {ready pre u pivot} (cert : AppendExchange.Certificate ready pre u pivot) :
    EqualRuns ready (pre ++ [u, pivot]) (pre ++ [pivot, u]) :=
  AppendExchange.replay cert uniformAppendPeer

/-- Retain the checked steps. A grouped exchange counts once, and extra
rules take precedence over ordinary adjacent exchanges. -/
def checkTraceFor {P : World → Prop} (extra : RuleFor P) (ready : State World.probe) (before after : List LinkedUnit)
    (plan : Option (List Nat) := scriptFor before after) :
    Except ExchangeRefusal (Nat × PLift (TraceFor P ready before after)) :=
  checkTraceUsing extra ready (fun cert => some ⟨fun w _ => certReplay cert w⟩) before after plan

/-- Compatibility for callers that still request an immediate audit. -/
def checkScheduleFor {P : World → Prop} (extra : RuleFor P) (ready : State World.probe) (before after : List LinkedUnit)
    (plan : Option (List Nat) := scriptFor before after) :
    Except ExchangeRefusal (Nat × PLift (RunsFor P ready before after)) := do
  let (count, ⟨trace⟩) ← checkTraceFor extra ready before after plan
  return (count, ⟨TraceFor.runs trace⟩)

def checkScheduleWith (extra : ExchangeRule) (ready : State World.probe) (before after : List LinkedUnit)
    (plan : Option (List Nat) := scriptFor before after) :
    Except ExchangeRefusal (Nat × PLift (EqualRuns ready before after)) := do
  let (count, ⟨runs⟩) ← checkScheduleFor (liftRule (fun _ => True) extra) ready before after plan
  return (count, ⟨fun w => runs w trivial⟩)

def checkScheduleSteps (ready : State World.probe) (before after : List LinkedUnit)
    (plan : Option (List Nat) := scriptFor before after) :
    Except ExchangeRefusal (Nat × PLift (EqualRuns ready before after)) :=
  checkScheduleWith (fun _ _ _ _ => none) ready before after plan

def checkSchedule (ready : State World.probe) (before after : List LinkedUnit)
    (plan : Option (List Nat) := scriptFor before after) :
    Except ExchangeRefusal (PLift (EqualRuns ready before after)) :=
  (checkScheduleSteps ready before after plan).map Prod.snd

end CoreJS.ExactProjectedSwap

end
