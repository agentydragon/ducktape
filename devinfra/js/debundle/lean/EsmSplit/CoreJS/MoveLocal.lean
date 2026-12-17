module

public import EsmSplit.CoreJS.EvalFrame
public import EsmSplit.CoreJS.RegionLocal
public import EsmSplit.CoreJS.Schedule
public import EsmSplit.Semantics

@[expose] public section

/-! Locality of allocation-only expressions and units in the recursive evaluator. -/

namespace CoreJS

variable {W : World}

section local_

variable {r : Nat} {R : Addr → Prop}

theorem local_evalExpr_str (n : Nat) (env : Env) (key : JSString) :
    Local r R (evalExpr n env (.str key) : M W Val) := by
  cases n with
  | zero => exact local_outOfFuel
  | succ n => exact local_pure _

theorem local_evalMembers_plain (n : Nat) (env : Env) (proto c : Addr) (ms : List ClassMember)
    (h : plainClassMembers ms = true) (hp : proto.region = r) (hc : c.region = r) :
    Local r R (evalMembers n env proto c ms : M W (List (Bool × PropertyKey))) := by
  induction n generalizing ms with
  | zero => exact local_outOfFuel
  | succ n ih =>
    cases ms with
    | nil => exact local_pure _
    | cons m ms =>
      cases m <;> try simp only [plainClassMembers, Bool.false_eq_true] at h
      all_goals
        rename_i static k f
        cases k <;> simp only [plainClassMembers, Bool.false_eq_true] at h
      all_goals
        unfold evalMembers
        refine (local_evalExpr_str n env _).bind' fun key => ?_
        refine (local_lift _).bind' fun name => ?_
        refine (local_makeClassMethod env _ name _ f).bind' fun value => ?_
        refine (local_defineOwn ?_ name _).bind' fun _ => ?_
        · cases static <;> assumption
        · exact (local_pure _).bind' fun field => (ih ms h).bind' fun _ => local_pure _

theorem local_evalMembers_literal (n : Nat) (env : Env) (proto c : Addr) (ms : List ClassMember)
    (h : literalClassMembers ms = true) (hp : proto.region = r) (hc : c.region = r) :
    Local r R (evalMembers n env proto c ms : M W (List (Bool × PropertyKey))) := by
  induction n generalizing ms with
  | zero => exact local_outOfFuel
  | succ n ih =>
    cases ms with
    | nil => exact local_pure _
    | cons m ms =>
      cases m with
      | field static k
        init =>
        cases k <;> simp only [literalClassMembers, Bool.false_eq_true] at h
        unfold evalMembers
        refine (local_evalExpr_str n env _).bind' fun _ => ?_
        refine (local_lift _).bind' fun _ => ?_
        exact (local_pure _).bind' fun _ => (ih ms h).bind' fun _ => local_pure _
      | method static k f
      | getter static k f
      | setter static k
        f =>
        cases k <;> simp only [literalClassMembers, Bool.false_eq_true] at h
        unfold evalMembers
        refine (local_evalExpr_str n env _).bind' fun _ => ?_
        refine (local_lift _).bind' fun name => ?_
        refine (local_makeClassMethod env _ name _ f).bind' fun _ => ?_
        refine (local_defineOwn ?_ name _).bind' fun _ => ?_
        · cases static <;> assumption
        · exact (local_pure _).bind' fun _ => (ih ms h).bind' fun _ => local_pure _
      | staticBlock _ => simp [literalClassMembers] at h

/-- Once the parents are known, a class with plain members allocates locally.
The constructor body is deferred. The caller proves locality of the self binding. -/
theorem local_finishDerived_plain (n : Nat) (env : Env) (name : DisplayName) (self : Bool)
    (members : List ClassMember) (parents : Addr × Option Addr)
    (ctor : Option (List Stmt × SuperCall × Func)) (h : plainClassMembers members = true)
    (selfLocal : ∀ v, Local r R (initSelf env self name.spelling v : M W Unit)) :
    Local r R (finishDerived (evalMembers n) env name self members parents ctor : M W Val) := by
  unfold finishDerived
  simp only [plainClassMembers_fieldInits h, List.zip_nil_right, List.filterMap_nil,
    List.isEmpty_nil]
  refine (local_alloc _).bind fun proto ⟨s1, s1', hr1, h1⟩ => ?_
  have hp : proto.region = r := (alloc_region h1).trans hr1
  refine (local_alloc _).bind fun c ⟨s2, s2', hr2, h2⟩ => ?_
  have hc : c.region = r := (alloc_region h2).trans hr2
  refine (local_initializeObj hp _).bind' fun _ => ?_
  refine (local_evalMembers_plain n env proto c members h hp hc).bind' fun _ => ?_
  refine (local_pure ()).bind' fun _ => ?_
  exact (selfLocal (.obj c)).bind' fun _ => (local_pure ()).bind' fun _ => local_pure _

end local_

/-! ## An expression that only allocates is local -/

/-- Every binding that the names `N` find in `env` is in region `r` or among `R`. -/
def Within (r : Nat) (R : Addr → Prop) (env : Env) (N : List Name) : Prop :=
  ∀ z ∈ N, ∀ c, env.vars.lookup z = some c → R c ∨ c.region = r

theorem selfScope_within {r : Nat} {R : Addr → Prop} {env env' : Env} {self : Bool} {name : Name}
    {s s' : State W} (hr : s.region = r) (h : selfScope env self name s = .ok env' s')
    {names : List Name} (hw : Within r R env names) : Within r R env' names := by
  cases self with
  | false =>
    simp [selfScope] at h
    cases h
    exact hw
  | true =>
    unfold selfScope at h
    simp only [ite_true] at h
    unfold declare at h
    obtain ⟨frame, t, hf, h⟩ := bind_ok h
    unfold newCells at hf
    obtain ⟨a, t1, ha, hf⟩ := bind_ok hf
    unfold newCells at hf
    cases hf
    cases h
    intro x hx c hc
    by_cases hname : x = name
    · subst x
      simp at hc
      subst c
      exact Or.inr ((newCell_region ha).trans hr)
    · apply hw x hx c
      have hne : (x == name) = false := by simpa using hname
      simpa [List.lookup_cons, hne] using hc

theorem local_evalStaticInitializers {r : Nat} {R : Addr → Prop} (n : Nat) (env : Env)
    (target : Addr)
    (ih :
      ∀ env e,
        e.allocOnly = true → Within r R env e.readsNow → Local r R (evalExpr n env e : M W Val))
    (plan : List (Option PropertyKey × Expr))
    (h : ∀ step ∈ plan, step.2.allocOnly = true ∧ Within r R env step.2.readsNow)
    (ha : target.region = r) :
    Local r R (evalStaticInitializers (evalExpr n env) target plan : M W Unit) := by
  induction plan with
  | nil => exact local_pure _
  | cons step rest ihPlan =>
    obtain ⟨key, init⟩ := step
    unfold evalStaticInitializers
    refine
      (ih env init (h (key, init) (by simp)).1 (h (key, init) (by simp)).2).bind' fun value => ?_
    refine Local.bind' ?_ fun _ => ihPlan (fun step hs => h step (by simp [hs]))
    cases key with
    | none => exact local_pure _
    | some key => exact local_defineOwn ha key _

theorem allocOnly_local (r : Nat) (R : Addr → Prop) (n : Nat) :
    (∀ env e,
        e.allocOnly = true → Within r R env e.readsNow → Local r R (evalExpr n env e : M W Val)) ∧
      (∀ env es,
        allocOnlyAll es = true →
          Within r R env (readsNowAll es) → Local r R (evalArgs n env es : M W (List Val))) ∧
      (∀ env a ps,
        allocOnlyProps ps = true →
          Within r R env (readsNowProps ps) →
          a.region = r → Local r R (evalProps n env a ps : M W Unit)) := by
  induction n with
  | zero =>
    refine ⟨fun env e _ _ => ?_, fun env es _ _ => ?_, fun env a ps _ _ _ => ?_⟩
    · unfold evalExpr; exact local_outOfFuel
    · unfold evalArgs; exact local_outOfFuel
    · unfold evalProps; exact local_outOfFuel
  | succ n ih =>
    obtain ⟨ihE, ihA, ihP⟩ := ih
    refine ⟨fun env e he hw => ?_, fun env es he hw => ?_, fun env a ps he hw ha => ?_⟩
    · cases e <;> try simp only [Expr.allocOnly, Bool.false_eq_true] at he
      all_goals try unfold evalExpr
      case undef | null | bool | num | str | host | this => exact local_pure _
      case regexp data =>
        exact (local_alloc (regexpObject data)).bind' fun a => local_pure (Val.obj a)
      case binary op a
        b =>
        change Local r R (evalExpr (n + 1) env (.binary op a b) : M W Val)
        rcases evalExpr_literalArithmetic (W := W) (n + 1) env _ he with hf | ⟨x, hx⟩
        · rw [hf]; exact local_outOfFuel
        · rw [hx]; exact local_pure _
      case seq a b =>
        change Local r R (evalExpr (n + 1) env (.seq a b) : M W Val)
        rcases evalExpr_padded (W := W) (n + 1) env _ he with ⟨_, hf⟩ | ⟨_, hv⟩
        · rw [hf]; exact local_outOfFuel
        · rw [hv]; exact local_pure _
      case var x => exact local_readVar (hw x (by simp [Expr.readsNow]))
      case unary op operand =>
        simp only [Bool.and_eq_true] at he
        obtain ⟨hop, ha⟩ := he
        change Local r R (evalExpr (n + 1) env (.unary op operand) : M W Val)
        rw [evalExpr_localUnary hop]
        exact (ihE env operand ha hw).bind' fun _ => local_lift _
      case func f => exact local_makeFunc env f
      case obj props =>
        refine (local_alloc _).bind fun a ⟨s, s', hr, h⟩ => ?_
        exact
          (ihP env a props he (by simpa [Expr.readsNow] using hw) ((alloc_region h).trans hr)).bind'
            fun _ => local_pure _
      case cls name self ctor
        members =>
        refine (local_selfScope env self name.spelling).bind fun env1 ⟨s1, s1', hr1, h1⟩ => ?_
        refine (local_alloc _).bind fun proto ⟨s2, s2', hr2, h2⟩ => ?_
        have hp : proto.region = r := (alloc_region h2).trans hr2
        refine (local_alloc _).bind fun c ⟨s3, s3', hr3, h3⟩ => ?_
        have hc : c.region = r := (alloc_region h3).trans hr3
        refine (local_initializeObj hp _).bind' fun _ => ?_
        refine
          (local_evalMembers_literal n env1 proto c members (allocOnlyClassMembers_literal he) hp
                hc).bind'
            fun keys => ?_
        refine (local_modifyObj hc _).bind' fun _ => ?_
        refine Local.bind' ?_ fun _ => ?_
        · unfold initSelf
          split
          · rename_i hself
            rw [hself] at h1
            obtain ⟨cell, hl, hr⟩ := selfScope_lookup h1
            exact
              local_initVar
                (fun cell' hl' => by
                  rw [hl] at hl'; cases hl'; exact hr.trans hr1)
                _
          · exact local_pure _
        · have hw1 : Within r R env1 (readsNowClassMembers members) :=
            selfScope_within hr1 h1 (by simpa [Expr.readsNow] using hw)
          refine (local_evalStaticInitializers n _ c ihE _ ?_ hc).bind' fun _ => local_pure _
          intro step hs
          obtain ⟨ha, reads⟩ := staticInitializers_allocOnly he keys hs
          exact ⟨ha, fun x hx => hw1 x (reads x hx)⟩
      case arr elems =>
        exact
          (ihA env elems he (by simpa [Expr.readsNow] using hw)).bind' fun _ =>
            (local_alloc _).bind' fun _ => local_pure _
    · cases es with
      | nil =>
        unfold evalArgs; exact local_pure _
      | cons e es =>
        simp only [allocOnlyAll, Bool.and_eq_true] at he
        simp only [evalArgs, Expr.argument_of_allocOnly he.1, Bool.false_eq_true, ↓reduceIte]
        exact
          (ihE env e he.1 fun z hz => hw z (by simp [readsNowAll, hz])).bind' fun _ =>
            (local_pure _).bind' fun _ =>
              (ihA env es he.2 fun z hz => hw z (by simp [readsNowAll, hz])).bind' fun _ =>
                local_pure _
    · cases ps with
      | nil =>
        unfold evalProps; exact local_pure _
      | cons p ps =>
        cases p with
        | init k
          v =>
          simp only [allocOnlyProps, Bool.and_eq_true] at he
          unfold evalProps
          refine
            (ihE env k (Expr.allocOnly_of_propertyKey he.1.1) fun z hz =>
              hw z (by simp [readsNowProps, hz])).bind' fun _ => ?_
          refine (local_lift _).bind' fun name => ?_
          refine
            (ihE env v he.1.2 fun z hz => hw z (by simp [readsNowProps, hz])).bind' fun _ => ?_
          exact
            (local_defineOwn ha name _).bind' fun _ =>
              ihP env a ps he.2 (fun z hz => hw z (by simp [readsNowProps, hz])) ha
        | method k f =>
          cases k <;> simp only [allocOnlyProps, Bool.false_eq_true] at he
          rename_i key
          unfold evalProps
          refine (local_evalExpr_str n env key).bind' fun _ => (local_lift _).bind' fun name => ?_
          refine
            (local_makeClassMethod env a name "" f).bind' fun _ =>
              (local_defineOwn ha name _).bind' fun _ => ?_
          exact ihP env a ps he (by simpa [readsNowProps] using hw) ha
        | getter
        | setter
        | proto
        | spread => simp only [allocOnlyProps, Bool.false_eq_true] at he

/-- **A declaration whose initializer only allocates is local**: run in region `r`, it sees region `r` and the
bindings of the names its initializer reads, and changes region `r`, when its own binding is in region `r`. -/
theorem decl_local {r : Nat} {R : Addr → Prop} {e : Expr} (he : e.allocOnly = true) (n : Nat)
    (env : Env) (kind : DeclKind) (x : Name) (hw : Within r R env e.readsNow)
    (hx : ∀ c, env.vars.lookup x = some c → c.region = r) :
    Local r R (execStmt n env (.decl kind x e) : M W Flow) := by
  cases n with
  | zero =>
    unfold execStmt; exact local_outOfFuel
  | succ n =>
    cases kind <;> unfold execStmt
    case var =>
      exact
        ((allocOnly_local r R n).1 env e he hw).bind' fun v =>
          (local_writeVar hx v).bind' fun _ => local_pure _
    all_goals
      exact
        ((allocOnly_local r R n).1 env e he hw).bind' fun v =>
          (local_initVar hx v).bind' fun _ => local_pure _

/-- **An opaque statement that only makes functions is local**: run in region `r`, it sees only region `r` and
changes region `r`, when the bindings it declares are in region `r`. -/
theorem closures_local {r : Nat} {R : Addr → Prop} (n : Nat) (env : Env) (code : Nat)
    (decls : List (Name × DeclKind)) (funs : List OpaqueHoist) (free : List Name)
    (fns : List (String × Nat × Bool))
    (hx : ∀ x ∈ decls.map (·.1), ∀ c, env.vars.lookup x = some c → c.region = r) :
    Local r R (execStmt n env (.opaque code decls funs free (.closures fns)) : M W Flow) := by
  cases n with
  | zero =>
    unfold execStmt; exact local_outOfFuel
  | succ n =>
    unfold execStmt
    exact (local_initClosures code _ decls fns _ hx).bind' fun _ => local_pure _

theorem runUnit_ok {n id : Nat} {env : Env} {st : Stmt} {s s' : State W} {f : Flow}
    (h : runUnit n env id st s = .ok f s') :
    ∃ u, execStmt n env st { s with region := id + 1 } = .ok f u ∧ s' = { u with region := 0 } :=
  inRegion_ok_state h

theorem runUnit_of {n id : Nat} {env : Env} {st : Stmt} {s u : State W} {f : Flow}
    (h : execStmt n env st { s with region := id + 1 } = .ok f u) :
    runUnit n env id st s = .ok f { u with region := 0 } :=
  inRegion_of h

/-- **Two local units in different regions commute**, when neither reads a binding of the other's region. -/
theorem local_units_commute {n i j : Nat} {e1 e2 : Env} {st1 st2 : Stmt} {R1 R2 : Addr → Prop}
    (hij : i ≠ j) (h1 : Local (i + 1) R1 (execStmt n e1 st1 : M W Flow))
    (h2 : Local (j + 1) R2 (execStmt n e2 st2 : M W Flow)) (hR1 : ∀ c, R1 c → c.region ≠ j + 1)
    (hR2 : ∀ c, R2 c → c.region ≠ i + 1) :
    Commute (runUnit n e1 i st1 : M W Flow) (runUnit n e2 j st2) :=
  local_inRegion_commute hij h1 h2 hR1 hR2

/-! ## A unit that does nothing when it runs commutes with every unit

A function declaration, a `var` declaration without initializer and an opaque statement that declares only functions
do their work when the program is linked. -/

theorem runUnit_region (n id : Nat) (env : Env) (st : Stmt) (s : State W) (k : Nat) :
    runUnit n env id st { s with region := k } = runUnit n env id st s :=
  rfl

theorem runUnit_region_zero {n id : Nat} {env : Env} {st : Stmt} {s s' : State W} {f : Flow}
    (h : runUnit n env id st s = .ok f s') : s' = { s' with region := 0 } := by
  obtain ⟨u, _, rfl⟩ := runUnit_ok h
  rfl

def CommuteOn {α β : Type} (P : State W → Prop) (A : M W α) (B : M W β) : Prop :=
  ∀ s, P s → ∀ u s' a b, A s = .ok a u → B u = .ok b s' → ∃ u', B s = .ok b u' ∧ A u' = .ok a s'


/-- A successful swap from a state satisfying `P`. -/
theorem img_comm_on {α β : Type} {P X : State W → Prop} {A : M W α} {B : M W β}
    (hX : ∀ s, X s → P s) (hab : CommuteOn P A B) (hba : CommuteOn P B A) :
    Img B (Img A X) = Img A (Img B X) := by
  funext s'
  apply propext
  constructor
  · rintro ⟨u, b, ⟨s, a, hx, ha⟩, hb⟩
    obtain ⟨u', hb', ha'⟩ := hab s (hX s hx) u s' a b ha hb
    exact ⟨u', a, ⟨s, b, hx, hb'⟩, ha'⟩
  · rintro ⟨u, a, ⟨s, b, hx, hb⟩, ha⟩
    obtain ⟨u', ha', hb'⟩ := hba s (hX s hx) u s' b a hb ha
    exact ⟨u', b, ⟨s, a, hx, ha'⟩, hb'⟩

theorem img_comm {α β : Type} {A : M W α} {B : M W β} (hab : Commute A B) (hba : Commute B A)
    (X : State W → Prop) : Img B (Img A X) = Img A (Img B X) :=
  img_comm_on (P := fun _ => True) (fun _ _ => trivial) (fun s _ => hab s) (fun s _ => hba s)

/-- A unit can cross a block after a prefix establishes the condition for each successive swap. -/
theorem runUnits_pivot (n : Nat) (pre crossed suffix : List LinkedUnit) (pivot : LinkedUnit)
    (P : State W → Prop) (s s' : State W) (hprefix : ∀ t, runUnits n pre s = .ok () t → P t)
    (hkeep : ∀ u ∈ crossed, ∀ t t' f, P t → unitStep n u t = .ok f t' → P t')
    (hcomm :
      ∀ u ∈ crossed,
        CommuteOn P (unitStep n pivot) (unitStep n u) ∧
          CommuteOn P (unitStep n u) (unitStep n pivot)) :
    runUnits n (pre ++ [pivot] ++ crossed ++ suffix) s = .ok () s' ↔
      runUnits n (pre ++ crossed ++ [pivot] ++ suffix) s = .ok () s' := by
  let step (X : State W → Prop) (u : LinkedUnit) := Img (unitStep n u) X
  have hfold :
    ∀ (us : List LinkedUnit) (X : State W → Prop),
      (∀ t, X t → P t) →
        (∀ u ∈ us, ∀ t t' f, P t → unitStep n u t = .ok f t' → P t') →
        (∀ u ∈ us,
          CommuteOn P (unitStep n pivot) (unitStep n u) ∧
            CommuteOn P (unitStep n u) (unitStep n pivot)) →
        us.foldl step (step X pivot) = step (us.foldl step X) pivot := by
    intro us
    induction us with
    | nil =>
      intros; rfl
    | cons u us ih =>
      intro X hX hk hc
      obtain ⟨hab, hba⟩ := hc u List.mem_cons_self
      simp only [List.foldl_cons]
      rw [show step (step X pivot) u = step (step X u) pivot from img_comm_on hX hab hba]
      refine
        ih (step X u) ?_ (fun v hv => hk v (List.mem_cons_of_mem u hv)) fun v hv =>
          hc v (List.mem_cons_of_mem u hv)
      rintro t' ⟨t, f, ht, hrun⟩
      exact hk u List.mem_cons_self t t' f (hX t ht) hrun
  have hrun (us : List LinkedUnit) (t : State W) :
    runUnits n us s = .ok () t ↔ us.foldl step (· = s) t := by
    rw [← runUnits_img]
    exact ⟨fun h => ⟨s, rfl, h⟩, fun ⟨_, rfl, h⟩ => h⟩
  rw [hrun, hrun]
  simp only [List.foldl_append, List.foldl_cons, List.foldl_nil]
  rw [hfold crossed _ (fun t ht => hprefix t ((hrun pre t).2 ht)) hkeep hcomm]


end CoreJS

end
