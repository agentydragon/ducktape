module

public import Operations.MachineRegExp
public import Operations.RegExpAudit
public import Operations.RegExpReaderAudit

public section

namespace EsmSplit.Approaches.Operations.MachineRegExp

open CoreJS CoreJS.LinkedBehavior

variable {ps : List HostPromise} {s t : State World.probe} {w : World}

/-- A declaration adds one tick to the recursive call expression. Its
parameter cell and result allocations are those of the machine row. -/
theorem FactoryWrite.run {unit : LinkedUnit} (step : FactoryWrite ps s unit t)
    (hw : HostPromise.Worlds ps w) (d : Display) (fuel : Nat) :
    unitStep fuel unit (linkState w d s) =
      if fuel < 8 then .fuel else .ok .normal (linkState w d t) := by
  cases step with
  | @call id env x f text data dest src a arg addr old mutable o label self p site closed mid u
      native valid destination source cell found plain code noArgs noTarget made allocated live =>
    let start := {linkState w d s with region := id+1}
    have entry : readVar env f start = .ok (.obj a) start := by
      have loaded : start.cellAt src = some ⟨some (.obj a), mutable⟩ := cell
      simp only [readVar, source, getState, M.bind_apply, loaded]
      rfl
    have bound := wi_newCell (display := d) w ⟨some (.str text), true⟩ {s with region := id+1}
    rw [made, transportResult] at bound
    have built := wi_alloc (display := d) w (regexpObject data) mid
    rw [allocated, transportResult] at built
    have wrote := SharedPrefix.writeLive (s := linkState w d u) (old := old) destination live (.obj addr)
    match fuel with
    | 0 => rfl
    | n+1 =>
      have value := RegExpFactory.evalCall (s := start) (native w hw) valid noArgs noTarget
        (fn := a) found plain code bound entry n
      unfold start at value
      by_cases low : n < 7
      · rw [ite_eq_left low] at value
        rw [ite_eq_left (by omega)]
        simp only [unitStep, LinkedUnit.id, LinkedUnit.env, runUnit,
          inRegion_result, execStmt, M.bind_apply, value]
      · have result : RegExpFactory.allocate text data start =
            .ok (.obj addr) (linkState w d u) := by
          change newCell ⟨some (.str text), true⟩ start = .ok arg (linkState w d mid) at bound
          simp only [RegExpFactory.allocate, M.bind_apply, bound, built]
          rfl
        unfold start at result
        rw [ite_eq_right low, result] at value
        rw [ite_eq_right (by omega)]
        simp only [unitStep, LinkedUnit.id, LinkedUnit.env, runUnit,
          inRegion_result, execStmt, M.bind_apply, value, wrote]
        rfl

/-- In either order the smaller budget for the literal cannot mask
an exhausted factory call. -/
theorem FactorySwap.runs {us vs : List LinkedUnit} (swap : FactorySwap ps s us vs) :
    ExactProjectedSwap.RunsFor (HostPromise.Worlds ps) s us vs := by
  obtain ⟨a,b,c,e,l,r,t,rfl,rfl,first,second,moved,last⟩ := swap.rows
  intro w hw d n
  have left := second.run hw d n
  have right := moved.run hw d n
  simp only [Bool.false_eq_true, ↓reduceIte] at left right
  rw [runUnits_cons_apply _ a [b], runUnits_cons_apply _ c [e], first.run hw, right]
  by_cases low : n < 2
  · rw [ite_eq_left low, ite_eq_left (show n < 8 by omega)]
  rw [ite_eq_right low]
  change _ = runUnits n [e] (linkState w d r)
  rw [runUnits_cons_apply, last.run hw]
  by_cases short : n < 8
  · simp only [short, ↓reduceIte]
  rw [ite_eq_right short, ite_eq_right short]
  change runUnits n [b] (linkState w d l) = _
  rw [runUnits_cons_apply, left, ite_eq_right low]

theorem ReaderSwap.factoryRuns {us vs : List LinkedUnit} (swap : FactoryReader ps s us vs) :
    ExactProjectedSwap.RunsFor (HostPromise.Worlds ps) s us vs :=
  swap.runs 8 (fun step _ hw d n => step.run hw d n)

end EsmSplit.Approaches.Operations.MachineRegExp

end
