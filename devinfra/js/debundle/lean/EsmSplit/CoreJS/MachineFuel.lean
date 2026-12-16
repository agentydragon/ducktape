module

public import EsmSplit.CoreJS.Fuel
public import EsmSplit.CoreJS.Machine

@[expose] public section

/-!
# CoreJS: more steps never change a machine run that finished

`mono`: a machine run (`Machine.run`), call, construction or conversation that ends with anything but `Res.fuel`
ends the same way with any larger bound. As in `Fuel.lean`, the proof compares the two runs step by step: a step
keeps `⊑` when the calls it makes do (`step_le`).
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
    (h : ∀ x, f x ⊑ f' x) : a.elim fallback f ⊑ a.elim fallback f' := by
  cases a
  · exact M.le_refl _
  · exact h _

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

/-- The hooks of `run`'s steps with the bound `n + 1`. -/
def hooks (n : Nat) (mode : Mode := false) : Hooks W :=
  { call := Machine.call mode n, construct := Machine.construct mode n, converse := Machine.converse mode n,
    expr := fun env e => Machine.run mode n (.expr env e, []) >>= Ret.val?, fuel := n }

/-- The machine's functions with the bound `n`, against the same with the bound `m`. -/
structure Mono (W : World) (n m : Nat) (a : Mode := false) (b : Mode := false) : Prop where
  call : Call.le (Machine.call a n : Call W) (Machine.call b m)
  construct : ∀ target callee args, (Machine.construct a n target callee args : M W _) ⊑ Machine.construct b m target callee args
  converse : ∀ code cells told, (Machine.converse a n code cells told : M W _) ⊑ Machine.converse b m code cells told
  run : ∀ c, (Machine.run a n c : M W _) ⊑ Machine.run b m c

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

section succ

variable {n m : Nat} (ih : Mono W n m)

include ih

omit ih in
theorem Mono.hooks {a b : Mode} (h : Mono W n m a b) (hnm : n ≤ m) :
    Hooks.le (hooks n a : Hooks W) (hooks m b) where
  call := h.call
  construct := h.construct
  converse := h.converse
  expr _ _ := M.le_bind (h.run _) fun _ => M.le_refl _
  fuel := hnm

omit ih in
theorem Mono.run_succ {mode : Mode} (sim : Mono W n m mode mode) (hnm : n ≤ m) (c : Config) :
    (Machine.run mode (n + 1) c : M W _) ⊑ Machine.run mode (m + 1) c := by
  unfold Machine.run
  split
  · exact M.le_refl _
  · exact M.le_bind (step_le (sim.hooks hnm) c) sim.run

omit ih in
private theorem withArgumentsTag_le {call call' : Call W} (h : Call.le call call')
    (callee this : Val) {fallback fallback' : M W Val} (regular : fallback ⊑ fallback') :
    withArgumentsTag call callee this fallback ⊑ withArgumentsTag call' callee this fallback' := by
  unfold withArgumentsTag
  split
  · refine M.le_bind (M.le_refl _) ?_
    intro result
    cases result with
    | none => exact regular
    | some a => exact M.le_bind (getFrom_le h a this _) fun _ => M.le_refl _
  · exact regular

omit ih in
private theorem readProxyKeys_le {call call' : Call W} (h : Call.le call call')
    (source : Addr) (count index : Nat) :
    readProxyKeys call source count index ⊑ readProxyKeys call' source count index := by
  induction count generalizing index with
  | zero => exact M.le_refl _
  | succ count next =>
    simp only [readProxyKeys]
    repeat' first | exact getFrom_le h _ _ _ | exact next _ | mono_step

omit ih in
private theorem activeProxyKeys_le {call call' : Call W} (h : Call.le call call')
    (target : Addr) (result : Val) :
    activeProxyKeys call target result ⊑ activeProxyKeys call' target result := by
  unfold activeProxyKeys
  repeat' first | exact getFrom_le h _ _ _ | exact readProxyKeys_le h _ _ _ | mono_step

omit ih in
private theorem withKeyReflection_le {call call' : Call W} (h : Call.le call call')
    (callee target : Val) {fallback fallback' : M W Val} (regular : fallback ⊑ fallback') :
    withKeyReflection call callee target fallback ⊑ withKeyReflection call' callee target fallback' := by
  cases callee <;> simp only [withKeyReflection] <;> try exact regular
  split
  · refine M.le_bind (M.le_refl _) ?_
    intro slot
    cases slot with
    | none => exact regular
    | some proxy =>
      refine M.le_bind ?_ (fun _ => M.le_refl _)
      unfold proxyOwnKeys
      refine M.le_bind (getFrom_le h _ _ _) ?_
      intro trap
      split <;> first
        | exact M.le_refl _
        | exact M.le_bind (h _ _ _) (activeProxyKeys_le h _)
  · exact regular

omit ih in
theorem Mono.call_of_dispatch {a b : Mode} (sim : Mono W n m a b) (callee this : Val) (args : List Val)
    (regular : ∀ f, (dispatch a (Machine.call a n) (Machine.run a n) (Machine.converse a n) f this args : M W Val) ⊑
      dispatch b (Machine.call b m) (Machine.run b m) (Machine.converse b m) f this args) :
    (Machine.call a (n + 1) callee this args : M W _) ⊑ Machine.call b (m + 1) callee this args := by
  cases callee with
  | host name =>
    by_cases reflectSet : name = IntrinsicName.reflectSet
    · subst name
      change reflectedSetWith (W := W) (m := M W) (fun run => run) (Machine.call a n) args ⊑
        reflectedSetWith (W := W) (m := M W) (fun run => run) (Machine.call b m) args
      exact reflectedSetWith_le sim.call args
    · by_cases reflectGet : name = IntrinsicName.reflectGet
      · subst name
        change reflectedGetWith (fun run => run) (Machine.call a n) args ⊑
          reflectedGetWith (fun run => run) (Machine.call b m) args
        exact reflectedGetWith_le sim.call args
      · by_cases special : name = Object.definePropertiesHandle
        · subst name
          change prim (Machine.call a n) .defineProperties args ⊑ prim (Machine.call b m) .defineProperties args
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

theorem Mono.call_succ (callee this : Val) (args : List Val) :
    (Machine.call false (n + 1) callee this args : M W _) ⊑ Machine.call false (m + 1) callee this args := by
  have regular (callee : Val) :
      (dispatchCall (fun run => run) (runLocalCall (Machine.call false n) fun env ss => Machine.run false n (.stmts env ss, []) >>= Ret.flow?)
          (Machine.converse false n) callee this args : M W Val) ⊑
        dispatchCall (fun run => run) (runLocalCall (Machine.call false m) fun env ss => Machine.run false m (.stmts env ss, []) >>= Ret.flow?)
          (Machine.converse false m) callee this args := by
    unfold dispatchCall dispatchCallWithDeferred runLocalCall hostInvoke
    dsimp only
    repeat' first | machine_mono_part ih | mono_step
    apply AsyncPrefix.invokeBody_le ih.call
    intro promise
    exact M.le_bind (M.le_refl _) fun env =>
      runAsyncBody_le ih.call (fun env stmts => M.le_bind (ih.run _) fun _ => M.le_refl _) promise env _
  exact ih.call_of_dispatch callee this args regular

end succ

section simulation

variable {a b : Mode} {n m : Nat} (ih : Mono W n m a b)
include ih

theorem Mono.construct_succ (target callee : Val) (args : List Val) :
    (Machine.construct a (n + 1) target callee args : M W _) ⊑ Machine.construct b (m + 1) target callee args := by
  have superArgsMono (argExprs : SuperCall) (env : Env) :
      (evalSuperArguments (fun es => Machine.run a n (.args env es, []) >>= Ret.vals?) env args argExprs : M W _) ⊑
        evalSuperArguments (fun es => Machine.run b m (.args env es, []) >>= Ret.vals?) env args argExprs := by
    cases argExprs with
    | forward => exact M.le_refl _
    | explicit es => exact M.le_bind (ih.run _) fun _ => M.le_refl _
    | conditional choice yes no =>
      unfold evalSuperArguments
      refine M.le_bind (M.le_refl _) fun value => ?_
      cases value <;> try exact M.le_refl _
      case bool selected =>
        cases selected <;> exact M.le_bind (ih.run _) fun _ => M.le_refl _
  unfold Machine.construct constructParent initDerivedFields hostNew constructHost constructCollectionParent
  repeat' first | machine_mono_part ih | exact superArgsMono _ _ | mono_step

theorem Mono.converse_succ (code : Nat) (cells : List (Option Addr)) (told : Told) :
    (Machine.converse a (n + 1) code cells told : M W _) ⊑ Machine.converse b (m + 1) code cells told := by
  unfold Machine.converse
  repeat' first | machine_mono_part ih | mono_step

end simulation

theorem mono : ∀ n m, n ≤ m → Mono W n m := by
  intro n
  induction n with
  | zero =>
    intro m _
    exact
      ⟨fun _ _ _ => M.le_outOfFuel _, fun _ _ _ => M.le_outOfFuel _, fun _ _ _ => M.le_outOfFuel _,
        fun _ => M.le_outOfFuel _⟩
  | succ n ih =>
    intro m hm
    cases m with
    | zero => omega
    | succ m =>
      have ih' := ih m (by omega)
      exact ⟨ih'.call_succ, ih'.construct_succ, ih'.converse_succ, ih'.run_succ (by omega)⟩

/-- **More steps never change a machine run that finished.** -/
theorem run_mono {n m : Nat} {c : Config} {s : State W} {r : Res W Ret} (h : run false n c s = r) (hr : r ≠ .fuel)
    (hnm : n ≤ m) : run false m c s = r := by
  rcases (mono (W := W) n m hnm).run c s with hf | he
  · exact absurd (h ▸ hf) hr
  · exact he ▸ h

end CoreJS.Machine

end
