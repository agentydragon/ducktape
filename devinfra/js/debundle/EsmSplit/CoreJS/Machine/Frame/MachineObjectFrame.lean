module

public import EsmSplit.CoreJS.Machine.Machine
public import EsmSplit.CoreJS.ObjectFrame

public section

namespace CoreJS.Machine

variable {W : World} {G : Nat → Prop} {r : Nat} {R : Addr → Prop}
  {cells : List (Option Addr)} {A : HeapNode → Prop}

/-- Computing the source saves the target and the remaining definitions in order. -/
theorem enterSpread_reachFrame (h : Hooks W) (env : Env) (safe : Env.Safe A env)
    (a : Addr) (target : A (.obj a)) (source : Expr) (excluded : List Name) (rest : List PropDef) :
    ReachFrame G r R cells A (fun c => Env.Safe A env ∧ A (.obj a) ∧
      c = (.expr env source, [.propSpread a excluded, .propsRest env a rest]))
      (enter h (.props env a (.spread source excluded :: rest))) := by
  exact reachFrame_pure r R cells A _ ⟨safe, target, rfl⟩

/-- Effects of copying, including getter calls, are framed. A throw reaches
the pending property list as a raise instead of a successful unit result. -/
theorem stepSpread_reachFrame (away : Away r R A) (h : Hooks W)
    (call : CallFramed G r R cells A h.call) (env : Env) (safe : Env.Safe A env)
    (a : Addr) (target : A (.obj a)) (excluded : List Name) (rest : List PropDef)
    (source : Val) (hs : SafeVal A source) (stack : List Frame) :
    ReachFrame G r R cells A (fun c => Env.Safe A env ∧ A (.obj a) ∧
      (c = (.ret .unit, .propsRest env a rest :: stack) ∨
        ∃ v, SafeVal A v ∧ c = (.raise v, .propsRest env a rest :: stack)))
      (step h (.ret (.val source), .propSpread a excluded :: .propsRest env a rest :: stack)) := by
  let copy := resume h (.val source) (.propSpread a excluded)
  have frame : ReachFrame G r R cells A (fun c => c = (.ret .unit, [])) copy := by
    unfold copy
    apply (reachFrame_copySpread away h.call call target excluded source hs).bind
    intro _ _
    exact reachFrame_pure r R cells A _ rfl
  have next : ReachFrame G r R cells A (fun c => c = (.ret .unit, []) ∨
      ∃ v, SafeVal A v ∧ c = (.raise v, [])) (guarded copy) := by
    unfold guarded
    apply frame.request
    intro result ok
    cases result with
    | ok c => exact reachFrame_pure r R cells A c (.inl ok)
    | error v => exact reachFrame_pure r R cells A _ (.inr ⟨v, ok, rfl⟩)
  simp only [step, map_eq_pure_bind]
  apply next.bind
  rintro _ (rfl | ⟨v, hv, rfl⟩)
  · exact reachFrame_pure r R cells A _ ⟨safe, target, .inl rfl⟩
  · exact reachFrame_pure r R cells A _ ⟨safe, target, .inr ⟨v, hv, rfl⟩⟩

/-- Only a completed copy advances the property list. -/
theorem stepPropsRest_unit (h : Hooks W) (env : Env) (a : Addr) (rest : List PropDef)
    (stack : List Frame) (s : State W) :
    step h (.ret .unit, .propsRest env a rest :: stack) s = .ok (.props env a rest, stack) s := by
  rfl

theorem stepPropsRest_raise (h : Hooks W) (env : Env) (a : Addr) (rest : List PropDef)
    (v : Val) (stack : List Frame) (s : State W) :
    step h (.raise v, .propsRest env a rest :: stack) s = .ok (.raise v, stack) s := by
  rfl

end CoreJS.Machine

end
