module

public import EsmSplit.CoreJS.Approx
public import EsmSplit.CoreJS.EvalRules

@[expose] public section

/-!
# CoreJS: the rules keep `Approx`

If a family of semantics `F` does what `S` does for every large bound (`Sem.approx`), the rules over `F` do what
the rules over `S` do (`Rule.expr_approx`, …). With a constant family this is "the rules keep `⊑`", which gives
`Fuel.lean`'s monotonicity; with the evaluator or the machine as the family it relates their limits.
-/

namespace CoreJS

variable {W : World}

/-- Every part of `F k` does what the same part of `S` does, for every large `k`. -/
structure Sem.approx (S : Sem W) (F : Nat → Sem W) : Prop where
  expr : ∀ env e, Approx (S.expr env e) fun k => (F k).expr env e
  args : ∀ env es, Approx (S.args env es) fun k => (F k).args env es
  target : ∀ env t, Approx (S.target env t) fun k => (F k).target env t
  props : ∀ env a ps, Approx (S.props env a ps) fun k => (F k).props env a ps
  members : ∀ env proto c ms, Approx (S.members env proto c ms) fun k => (F k).members env proto c ms
  fields : ∀ env a fs, Approx (S.fields env a fs) fun k => (F k).fields env a fs
  call : ∀ f this args, Approx (S.call f this args) fun k => (F k).call f this args
  construct : ∀ target callee args, Approx (S.construct target callee args) fun k => (F k).construct target callee args
  binding : ∀ env kind p v, Approx (S.binding env kind p v) fun k => (F k).binding env kind p v
  stmt : ∀ env s, Approx (S.stmt env s) fun k => (F k).stmt env s
  stmts : ∀ env ss, Approx (S.stmts env ss) fun k => (F k).stmts env ss
  loop :
    ∀ env fresh test update body postTest,
      Approx (S.loop env fresh test update body postTest) fun k => (F k).loop env fresh test update body postTest
  converse : ∀ code cells told, Approx (S.converse code cells told) fun k => (F k).converse code cells told
  fuel : ∃ N, ∀ k, N ≤ k → S.fuel ≤ (F k).fuel

theorem optionElim_approx {α β : Type} (a : Option α) (fallback : M W β) {f : α → M W β}
    {F : Nat → α → M W β} (h : ∀ x, Approx (f x) fun k => F k x) :
    Approx (a.elim fallback f) fun k => a.elim fallback (F k) := by
  cases a
  · exact Approx.refl _
  · exact h _

section helpers

variable {call : Call W} {G : Nat → Call W} (hCall : Call.approx call G)

include hCall

theorem bindArrayElements_approx {bindField : BindingPattern → Val → M W Unit}
    {bindField' : Nat → BindingPattern → Val → M W Unit} (hBind : ∀ p v, Approx (bindField p v) fun k => bindField' k p v)
    (elements : List (Option BindingPattern)) (cursor : Option IteratorCursor) :
    Approx (bindArrayElements call bindField elements cursor)
      fun k => bindArrayElements (G k) (bindField' k) elements cursor := by
  induction elements generalizing cursor with
  | nil => exact Approx.refl _
  | cons p rest ih =>
    simp only [bindArrayElements]
    repeat'
      first
      | exact optionElim_approx _ _ (fun cursor => iteratorStep_approx hCall cursor _)
      | exact Approx.attempt (optionElim_approx _ _ (fun p => hBind p _))
      | exact ih _
      | exact iteratorClose_approx hCall _ _
      | approx_step

theorem bindArrayPattern_approx {bindField : BindingPattern → Val → M W Unit}
    {bindField' : Nat → BindingPattern → Val → M W Unit} (hBind : ∀ p v, Approx (bindField p v) fun k => bindField' k p v)
    {fuel : Nat} {fuel' : Nat → Nat} (hFuel : ∃ N, ∀ k, N ≤ k → fuel ≤ fuel' k)
    (elements : List (Option BindingPattern)) (rest : Option BindingPattern) (v : Val) :
    Approx (bindArrayPattern call fuel bindField elements rest v)
      fun k => bindArrayPattern (G k) (fuel' k) (bindField' k) elements rest v := by
  unfold bindArrayPattern
  repeat'
    first
    | exact getIterator_approx hCall _
    | exact bindArrayElements_approx hCall hBind _ _
    | exact iteratorClose_approx hCall _ _
    | exact optionElim_approx _ _ (collectIterator_approx hCall hFuel)
    | exact hBind _ _
    | approx_step

theorem loopIterator_approx {body : Val → M W Flow} {body' : Nat → Val → M W Flow}
    (hBody : ∀ v, Approx (body v) fun k => body' k v) {fuel : Nat} {fuel' : Nat → Nat}
    (hFuel : ∃ N, ∀ k, N ≤ k → fuel ≤ fuel' k) (cursor : IteratorCursor) :
    Approx (loopIterator call body fuel cursor) fun k => loopIterator (G k) (body' k) (fuel' k) cursor := by
  induction fuel generalizing fuel' cursor with
  | zero => exact Approx.outOfFuel _
  | succ fuel ih =>
    obtain ⟨N, hN⟩ := hFuel
    refine Approx.congr (F := fun k => loopIterator (G k) (body' k) (fuel' k - 1 + 1) cursor) ?_
      ⟨N, fun k hk => by rw [Nat.sub_add_cancel (by have := hN k hk; omega)]⟩
    simp only [loopIterator]
    repeat'
      first
      | exact iteratorStep_approx hCall _ _
      | exact Approx.attempt (hBody _)
      | exact ih ⟨N, fun k hk => by have := hN k hk; omega⟩ _
      | exact iteratorClose_approx hCall _ _
      | approx_step

theorem readProxyKeys_approx (source : Addr) (count index : Nat) :
    Approx (readProxyKeys call source count index) fun k => readProxyKeys (G k) source count index := by
  induction count generalizing index with
  | zero => exact Approx.refl _
  | succ count next =>
    simp only [readProxyKeys]
    repeat' first | exact getFrom_approx hCall _ _ _ | exact next _ | approx_step

theorem activeProxyKeys_approx (target : Addr) (result : Val) :
    Approx (activeProxyKeys call target result) fun k => activeProxyKeys (G k) target result := by
  unfold activeProxyKeys
  repeat' first | exact getFrom_approx hCall _ _ _ | exact readProxyKeys_approx hCall _ _ _ | approx_step

theorem withArgumentsTag_approx (callee this : Val) {fallback : M W Val} {fallback' : Nat → M W Val}
    (regular : Approx fallback fallback') :
    Approx (withArgumentsTag call callee this fallback) fun k => withArgumentsTag (G k) callee this (fallback' k) := by
  unfold withArgumentsTag
  split
  · refine Approx.bind (Approx.refl _) ?_
    intro result
    cases result with
    | none => exact regular
    | some a => exact Approx.bind (getFrom_approx hCall a this _) fun _ => Approx.refl _
  · exact regular

theorem withKeyReflection_approx (callee target : Val) {fallback : M W Val} {fallback' : Nat → M W Val}
    (regular : Approx fallback fallback') :
    Approx (withKeyReflection call callee target fallback)
      fun k => withKeyReflection (G k) callee target (fallback' k) := by
  cases callee <;> simp only [withKeyReflection] <;> try exact regular
  split
  · refine Approx.bind (Approx.refl _) ?_
    intro slot
    cases slot with
    | none => exact regular
    | some proxy =>
      refine Approx.bind ?_ (fun _ => Approx.refl _)
      unfold proxyOwnKeys
      refine Approx.bind (getFrom_approx hCall _ _ _) ?_
      intro trap
      split <;> first
        | exact Approx.refl _
        | exact Approx.bind (hCall _ _ _) (activeProxyKeys_approx hCall _)
  · exact regular

end helpers

theorem invokeBody_approx (prototype : Addr) {body : Addr → M W (Option Val)} {body' : Nat → Addr → M W (Option Val)}
    (h : ∀ promise, Approx (body promise) fun k => body' k promise) :
    Approx (AsyncPrefix.invokeBody prototype body) fun k => AsyncPrefix.invokeBody prototype (body' k) := by
  unfold AsyncPrefix.invokeBody
  exact Approx.bind (Approx.refl _) fun promise =>
    Approx.bind (Approx.attempt (h promise)) fun _ => Approx.refl _

theorem runAsyncBody_approx {body : Env → List Stmt → M W Flow} {body' : Nat → Env → List Stmt → M W Flow}
    (h : ∀ env stmts, Approx (body env stmts) fun k => body' k env stmts) (promise : Addr) (env : Env)
    (stmts : List Stmt) :
    Approx (runAsyncBody body promise env stmts) fun k => runAsyncBody (body' k) promise env stmts := by
  unfold runAsyncBody
  split
  · exact Approx.bind (h _ _) fun _ => Approx.refl _
  · exact Approx.bind (h _ _) fun _ => Approx.refl _

/-- A part of a rule: one of the parts, or an operation that takes the call. -/
syntax "rule_part " ident : tactic

macro_rules
  | `(tactic| rule_part $h) =>
    `(tactic|
      first
      | with_reducible exact ($h).expr _ _
      | with_reducible exact ($h).args _ _
      | with_reducible exact ($h).target _ _
      | with_reducible exact ($h).props _ _ _
      | with_reducible exact ($h).members _ _ _ _
      | with_reducible exact ($h).fields _ _ _
      | with_reducible exact ($h).call _ _ _
      | with_reducible exact ($h).construct _ _ _
      | with_reducible exact ($h).binding _ _ _ _
      | with_reducible exact ($h).stmt _ _
      | with_reducible exact ($h).stmts _ _
      | with_reducible exact ($h).loop _ _ _ _ _ _
      | with_reducible exact ($h).converse _ _ _
      | with_reducible exact Approx.attempt (perform_approx ($h).call (fun f args => ($h).construct f f args) _ _ _)
      | with_reducible exact copySpread_approx ($h).call _ _ _
      | with_reducible exact classParents_approx ($h).call _
      | with_reducible exact evalStaticInitializers_approx (fun e => ($h).expr _ e) _ _
      | with_reducible exact getProp_approx ($h).call _ _
      | with_reducible exact getSuperProp_approx ($h).call _ _ _
      | with_reducible exact setProp_approx ($h).call _ _ _
      | with_reducible exact getRef_approx ($h).call _ _
      | with_reducible exact applyBinary_approx ($h).call _ _ _
      | with_reducible exact putRef_approx ($h).call _ _ _
      | with_reducible exact prim_approx ($h).call _ _)

syntax "rule_approx " ident : tactic

macro_rules
  | `(tactic| rule_approx $h) =>
    `(tactic|
      repeat'
        first
        | rule_part $h
        | approx_step)

theorem forM_approx {α : Type} (xs : List α) {f : α → M W Unit} {G : Nat → α → M W Unit}
    (hf : ∀ a, Approx (f a) fun k => G k a) : Approx (xs.forM f) fun k => xs.forM (G k) := by
  induction xs with
  | nil => exact Approx.refl _
  | cons x rest next => exact Approx.bind (hf x) fun _ => next

theorem catchThrow_approx {α : Type} {m : M W α} {F : Nat → M W α} {g : Val → M W α}
    {G : Nat → Val → M W α} (hm : Approx m F) (hg : ∀ v, Approx (g v) fun k => G k v) :
    Approx (catchThrow m g) fun k => catchThrow (F k) (G k) := by
  intro s
  unfold catchThrow
  rcases hm s with hb | ⟨N, hN⟩
  · left; simp only [hb]
  · cases hs : m s with
    | throw v s' =>
      rcases hg v s' with hh | ⟨N', hN'⟩
      · left; exact hh
      · right
        refine ⟨max N N', fun k hk => ?_⟩
        simp only [hN k (by omega), hs]
        exact hN' k (by omega)
    | _ => right; exact ⟨N, fun k hk => by simp only [hN k hk, hs]⟩

theorem thenFinally_approx {m : M W Flow} {F : Nat → M W Flow} {g : Except Val Flow → M W Flow}
    {G : Nat → Except Val Flow → M W Flow} (hm : Approx m F) (hg : ∀ r, Approx (g r) fun k => G k r) :
    Approx (thenFinally m g) fun k => thenFinally (F k) (G k) := by
  intro s
  unfold thenFinally
  rcases hm s with hb | ⟨N, hN⟩
  · left; simp only [hb]
  · cases hs : m s with
    | ok flow s' =>
      rcases hg (.ok flow) s' with hh | ⟨N', hN'⟩
      · left; exact hh
      · right
        refine ⟨max N N', fun k hk => ?_⟩
        simp only [hN k (by omega), hs]
        exact hN' k (by omega)
    | throw v s' =>
      rcases hg (.error v) s' with hh | ⟨N', hN'⟩
      · left; exact hh
      · right
        refine ⟨max N N', fun k hk => ?_⟩
        simp only [hN k (by omega), hs]
        exact hN' k (by omega)
    | _ => right; exact ⟨N, fun k hk => by simp only [hN k hk, hs]⟩

section rules

variable {S : Sem W} {F : Nat → Sem W} (h : Sem.approx S F)

include h

theorem chain_approx (env : Env) (steps : List (ChainStep Expr)) (value receiver : Val) (skipped : Bool) :
    Approx (evalChain (S.expr env) (S.args env) S.call steps value receiver skipped)
      fun k => evalChain ((F k).expr env) ((F k).args env) (F k).call steps value receiver skipped := by
  induction steps generalizing value receiver skipped with
  | nil => exact Approx.refl _
  | cons step rest next =>
    cases step <;> cases skipped <;> simp only [evalChain]
    all_goals repeat' first | exact next _ _ _ | rule_part h | approx_step

theorem Rule.expr_approx (env : Env) (e : Expr) :
    Approx (Rule.expr S env e) fun k => Rule.expr (F k) env e := by
  cases e <;> simp only [Rule.expr] <;> try unfold finishDerived
  case chain =>
    exact Approx.bind (h.expr _ _) fun value => chain_approx h _ _ _ _ _
  all_goals rule_approx h <;> contradiction

theorem Rule.args_approx (env : Env) (es : List Expr) :
    Approx (Rule.args S env es) fun k => Rule.args (F k) env es := by
  cases es with
  | nil => exact Approx.refl _
  | cons e es =>
    simp only [Rule.args]
    generalize e.argument = arg
    obtain ⟨spread, operand⟩ := arg
    cases spread <;> simp only [Bool.false_eq_true, ↓reduceIte] <;> rule_approx h
    exact iteratorValues_approx h.call h.fuel _

theorem Rule.target_approx (env : Env) (t : Target) :
    Approx (Rule.target S env t) fun k => Rule.target (F k) env t := by
  cases t <;> simp only [Rule.target] <;> rule_approx h

theorem Rule.props_approx (env : Env) (a : Addr) (ps : List PropDef) :
    Approx (Rule.props S env a ps) fun k => Rule.props (F k) env a ps := by
  cases ps <;> simp only [Rule.props] <;> rule_approx h

theorem Rule.members_approx (env : Env) (proto c : Addr) (ms : List ClassMember) :
    Approx (Rule.members S env proto c ms) fun k => Rule.members (F k) env proto c ms := by
  cases ms <;> simp only [Rule.members] <;> rule_approx h

theorem Rule.fields_approx (env : Env) (a : Addr) (fs : List (PropertyKey × Expr)) :
    Approx (Rule.fields S env a fs) fun k => Rule.fields (F k) env a fs := by
  cases fs <;> simp only [Rule.fields] <;> rule_approx h

theorem Rule.call_approx (callee this : Val) (args : List Val) :
    Approx (Rule.call S callee this args) fun k => Rule.call (F k) callee this args := by
  have regular (callee : Val) :
      Approx (dispatchCall (fun run => run) (runLocalCall S.stmts) S.converse callee this args : M W Val)
        fun k => dispatchCall (fun run => run) (runLocalCall (F k).stmts) (F k).converse callee this args := by
    unfold dispatchCall dispatchCallWithDeferred runLocalCall hostInvoke
    rule_approx h
    apply invokeBody_approx
    intro promise
    exact Approx.bind (Approx.refl _) fun env =>
      runAsyncBody_approx (fun env stmts => h.stmts env stmts) promise env _
  cases callee with
  | host name =>
    by_cases reflectSet : name = IntrinsicName.reflectSet
    · subst name
      exact reflectedSetWith_approx h.call args
    · by_cases reflectGet : name = IntrinsicName.reflectGet
      · subst name
        exact reflectedGetWith_approx h.call args
      · by_cases define : name = Object.definePropertyHandle
        · subst name
          exact prim_approx h.call .defineProperty args
        by_cases read : name = IntrinsicName.objectGetOwnPropertyDescriptor
        · subst name
          exact prim_approx h.call .getOwnPropertyDescriptor args
        by_cases defines : name = Object.definePropertiesHandle
        · subst name
          exact prim_approx h.call .defineProperties args
        simpa [Rule.call, reflectSet, reflectGet, define, read, defines] using
          withArgumentsTag_approx h.call (.host name) this
            (withKeyReflection_approx h.call (.host name) (args.headD .undef) (regular (.host name)))
  | _ => exact regular _

theorem Rule.construct_approx (target callee : Val) (args : List Val) :
    Approx (Rule.construct S target callee args) fun k => Rule.construct (F k) target callee args := by
  have superArgs (argExprs : SuperCall) (env : Env) :
      Approx (evalSuperArguments (S.args env) env args argExprs)
        fun k => evalSuperArguments ((F k).args env) env args argExprs := by
    cases argExprs with
    | forward => exact Approx.refl _
    | explicit es => exact h.args env es
    | conditional choice yes no =>
      unfold evalSuperArguments
      refine Approx.bind (Approx.refl _) fun value => ?_
      cases value <;> try exact Approx.refl _
      case bool selected =>
        cases selected
        · exact h.args env no
        · exact h.args env yes
  simp only [Rule.construct]
  unfold constructParent initDerivedFields hostNew constructHost
  rule_approx h
  exact superArgs _ _

theorem Rule.binding_approx (env : Env) (kind : DeclKind) (p : BindingPattern) (v : Val) :
    Approx (Rule.binding S env kind p v) fun k => Rule.binding (F k) env kind p v := by
  cases p with
  | name =>
    simp only [Rule.binding]; exact Approx.refl _
  | defaultValue =>
    simp only [Rule.binding]; rule_approx h
  | array elements rest =>
    exact bindArrayPattern_approx h.call (h.binding env kind) h.fuel elements rest v
  | object props =>
    simp only [Rule.binding]
    split <;>
      first
      | exact Approx.refl _
      | refine forM_approx props fun item => ?_
        obtain ⟨key, field⟩ := item
        rule_approx h

theorem Rule.stmt_approx (env : Env) (s : Stmt) :
    Approx (Rule.stmt S env s) fun k => Rule.stmt (F k) env s := by
  cases s with
  | tryCatch body param handler =>
    simp only [Rule.stmt]
    exact catchThrow_approx (h.stmt env body) fun v => by cases param <;> rule_approx h
  | tryFinally body finalizer =>
    simp only [Rule.stmt]
    exact thenFinally_approx (h.stmt env body) fun r => by unfold finishFinally; rule_approx h
  | decl kind x e => cases kind <;> simp only [Rule.stmt] <;> rule_approx h
  | forOf kind pattern source body =>
    simp only [Rule.stmt]
    refine Approx.bind (Approx.refl _) fun sourceEnv => ?_
    refine Approx.bind (h.expr sourceEnv source) fun value => ?_
    refine Approx.bind (getIterator_approx h.call value) fun cursor => ?_
    refine loopIterator_approx h.call (fun v => ?_) h.fuel cursor
    rule_approx h
  | «opaque» code decls funs free run =>
    cases run with
    | world => simp only [Rule.stmt]; rule_approx h
    | closures fns => simp only [Rule.stmt]; exact Approx.refl _
  | _ => simp only [Rule.stmt]; rule_approx h

theorem Rule.stmts_approx (env : Env) (ss : List Stmt) :
    Approx (Rule.stmts S env ss) fun k => Rule.stmts (F k) env ss := by
  cases ss <;> simp only [Rule.stmts, continueBody] <;> rule_approx h

theorem Rule.loop_approx (env : Env) (fresh : List Name) (test update : Expr) (body : Stmt) (postTest : Bool) :
    Approx (Rule.loop S env fresh test update body postTest)
      fun k => Rule.loop (F k) env fresh test update body postTest := by
  cases postTest <;>
    simp only [Rule.loop, loopCondition, Bool.not_true, Bool.not_false, Bool.false_eq_true, ↓reduceIte] <;>
    rule_approx h

theorem Rule.converse_approx (code : Nat) (cells : List (Option Addr)) (told : Told) :
    Approx (Rule.converse S code cells told) fun k => Rule.converse (F k) code cells told := by
  simp only [Rule.converse]
  rule_approx h

end rules

end CoreJS

end
