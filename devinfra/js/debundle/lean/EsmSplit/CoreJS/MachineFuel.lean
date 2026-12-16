module

public import EsmSplit.CoreJS.Machine
public import EsmSplit.CoreJS.OperationFuel

@[expose] public section

/-!
# CoreJS: more steps never change a machine run that finished

These one-step laws compare two bounds of the suspending machine.
`Suspending.mono` combines them with the laws for async calls and reaction handlers.
-/

namespace CoreJS.Machine

variable {W : World}

/-- `h'` does what `h` does wherever `h` finishes. -/
structure Hooks.le (h h' : Hooks W) : Prop where
  call : ∀ f this args, h.call f this args ⊑ h'.call f this args
  construct : ∀ target callee args, h.construct target callee args ⊑ h'.construct target callee args
  converse : ∀ code cells told, h.converse code cells told ⊑ h'.converse code cells told
  expr : ∀ env e, h.expr env e ⊑ h'.expr env e
  fuel : h.fuel ≤ h'.fuel

theorem Hooks.le.callLe {h h' : Hooks W} (hh : Hooks.le h h') : Call.le h.call h'.call := hh.call

theorem optionElim_le {α β : Type} (a : Option α) (fallback : M W β) {f f' : α → M W β}
    (h : ∀ x, f x ⊑ f' x) : a.elim fallback f ⊑ a.elim fallback f' :=
  CoreJS.optionElim_le a fallback h

/-- A part of a step: an operation that takes the hooks. -/
syntax "machine_part " ident : tactic

macro_rules
  | `(tactic| machine_part $h) =>
    `(tactic|
      first
      | with_reducible exact ($h).call _ _ _
      | with_reducible exact ($h).construct _ _ _
      | with_reducible exact ($h).converse _ _ _
      | with_reducible exact copySpread_le ($h).callLe _ _ _
      | with_reducible exact classParents_le ($h).callLe _
      | with_reducible exact getProp_le ($h).callLe _ _
      | with_reducible exact getSuperProp_le ($h).callLe _ _ _
      | with_reducible exact getRef_le ($h).callLe _ _
      | with_reducible exact applyBinary_le ($h).callLe _ _ _
      | with_reducible exact putRef_le ($h).callLe _ _ _
      | with_reducible exact prim_le ($h).callLe _ _
      | with_reducible exact getIterator_le ($h).callLe _
      | with_reducible exact iteratorStep_le ($h).callLe _ _
      | with_reducible exact iteratorClose_le ($h).callLe _ _
      | with_reducible exact iteratorValues_le ($h).callLe ($h).fuel _
      | with_reducible exact collectIterator_le ($h).callLe ($h).fuel _
      | with_reducible exact evalStaticInitializers_le (fun e => ($h).expr _ e) _ _
      | with_reducible refine optionElim_le _ _ (fun _ => ?_))

section step

variable {h h' : Hooks W} (hh : Hooks.le h h')

include hh

omit hh in
theorem guarded_le {m m' : M W Next} (hm : m ⊑ m') : guarded m ⊑ guarded m' :=
  M.le_bind (attempt_le hm) fun _ => M.le_refl _

theorem enter_le (c : Control) : enter h c ⊑ enter h' c := by
  cases c
  case expr env e =>
    cases e <;> simp only [enter, baseClassStart] <;> repeat' first | machine_part hh | mono_step
  all_goals
    simp only [enter] <;> repeat' first | machine_part hh | mono_step

theorem resume_le (r : Ret) (f : Frame) : resume h r f ⊑ resume h' r f := by
  cases f <;> simp only [resume, baseClassFinish, derivedClassFinish, loopAdvance] <;>
    repeat' first | machine_part hh | mono_step

theorem unwind_le (v : Val) (f : Frame) : unwind h v f ⊑ unwind h' v f := by
  cases f <;> simp only [unwind] <;> repeat' first | machine_part hh | mono_step

theorem step_le (c : Config) : step h c ⊑ step h' c := by
  obtain ⟨control, k⟩ := c
  unfold step
  split
  · exact M.le_map _ (guarded_le (resume_le hh _ _))
  · exact M.le_map _ (guarded_le (unwind_le hh _ _))
  · exact M.le_map _ (guarded_le (enter_le hh _))

end step

/-- The machine's functions with the bound `n`, against the same with the bound `m`. -/
structure Mono (W : World) (n m : Nat) : Prop where
  call : Call.le (Machine.call true n : Call W) (Machine.call true m)
  construct : ∀ target callee args, (Machine.construct true n target callee args : M W _) ⊑ Machine.construct true m target callee args
  converse : ∀ code cells told, (Machine.converse true n code cells told : M W _) ⊑ Machine.converse true m code cells told
  run : ∀ c, (Machine.run true n c : M W _) ⊑ Machine.run true m c

/-- A part of a rule: one of the machine's functions with the smaller bound. -/
syntax "machine_mono_part " ident : tactic

macro_rules
  | `(tactic| machine_mono_part $h) =>
    `(tactic|
      first
      | with_reducible exact ($h).call _ _ _
      | with_reducible exact ($h).construct _ _ _
      | with_reducible exact ($h).converse _ _ _
      | with_reducible exact ($h).run _
      |
        with_reducible
          exact attempt_le (perform_le ($h).call (fun f args => ($h).construct f f args) _ _ _)
      | with_reducible exact getProp_le ($h).call _ _)

variable {n m : Nat}

theorem Mono.hooks (h : Mono W n m) (hnm : n ≤ m) :
    Hooks.le (hooks W n) (hooks W m) where
  call := h.call
  construct := h.construct
  converse := h.converse
  expr _ _ := M.le_bind (h.run _) fun _ => M.le_refl _
  fuel := hnm

theorem Mono.run_succ (sim : Mono W n m) (hnm : n ≤ m) (c : Config) :
    (Machine.run true (n + 1) c : M W _) ⊑ Machine.run true (m + 1) c := by
  unfold Machine.run
  split
  · exact M.le_refl _
  · exact M.le_bind (step_le (sim.hooks hnm) c) sim.run

theorem Mono.call_of_dispatch (sim : Mono W n m) (callee this : Val) (args : List Val)
    (regular : ∀ f, (dispatch true (Machine.call true n) (Machine.run true n) (Machine.converse true n) f this args : M W Val) ⊑
      dispatch true (Machine.call true m) (Machine.run true m) (Machine.converse true m) f this args) :
    (Machine.call true (n + 1) callee this args : M W _) ⊑ Machine.call true (m + 1) callee this args := by
  cases callee with
  | host name =>
    by_cases reflectSet : name = IntrinsicName.reflectSet
    · subst name
      change reflectedSetWith (W := W) (m := M W) (fun run => run) (Machine.call true n) args ⊑
        reflectedSetWith (W := W) (m := M W) (fun run => run) (Machine.call true m) args
      exact reflectedSetWith_le sim.call args
    · by_cases reflectGet : name = IntrinsicName.reflectGet
      · subst name
        change reflectedGetWith (fun run => run) (Machine.call true n) args ⊑
          reflectedGetWith (fun run => run) (Machine.call true m) args
        exact reflectedGetWith_le sim.call args
      · by_cases special : name = Object.definePropertiesHandle
        · subst name
          change prim (Machine.call true n) .defineProperties args ⊑ prim (Machine.call true m) .defineProperties args
          exact prim_le sim.call .defineProperties args
        · by_cases define : name = Object.definePropertyHandle
          · subst name
            exact prim_le sim.call .defineProperty args
          by_cases reflected : name = IntrinsicName.reflectDefineProperty
          · subst name
            exact prim_le sim.call .reflectDefineProperty args
          by_cases read : name = IntrinsicName.objectGetOwnPropertyDescriptor
          · subst name
            exact prim_le sim.call .getOwnPropertyDescriptor args
          simpa [Machine.call, reflectSet, reflectGet, special, define, reflected, read] using
            withArgumentsTag_le sim.call (.host name) this
              (withKeyReflection_le sim.call (.host name) (args.headD .undef) (regular (.host name)))
  | _ => exact regular _

variable (ih : Mono W n m)
include ih

theorem Mono.construct_succ (target callee : Val) (args : List Val) :
    (Machine.construct true (n + 1) target callee args : M W _) ⊑ Machine.construct true (m + 1) target callee args := by
  have superArgsMono (argExprs : SuperCall) (env : Env) :
      (evalSuperArguments (fun es => Machine.run true n (.args env es, []) >>= Ret.vals?) env args argExprs : M W _) ⊑
        evalSuperArguments (fun es => Machine.run true m (.args env es, []) >>= Ret.vals?) env args argExprs := by
    cases argExprs with
    | forward => exact M.le_refl _
    | explicit es => exact M.le_bind (ih.run _) fun _ => M.le_refl _
    | conditional choice yes no =>
      unfold evalSuperArguments
      refine M.le_bind (M.le_refl _) fun value => ?_
      cases value <;> try exact M.le_refl _
      case bool selected =>
        cases selected <;> exact M.le_bind (ih.run _) fun _ => M.le_refl _
  unfold Machine.construct dispatchConstruct constructParent initDerivedFields hostNew constructHost constructCollectionParent
  repeat' first | machine_mono_part ih | exact superArgsMono _ _ | mono_step

theorem Mono.converse_succ (code : Nat) (cells : List (Option Addr)) (told : Told) :
    (Machine.converse true (n + 1) code cells told : M W _) ⊑ Machine.converse true (m + 1) code cells told := by
  unfold Machine.converse
  repeat' first | machine_mono_part ih | mono_step

end CoreJS.Machine

end
