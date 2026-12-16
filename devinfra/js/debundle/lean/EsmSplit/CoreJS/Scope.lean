module

public import EsmSplit.CoreJS.Frame
public import EsmSplit.CoreJS.ScopeKernel

@[expose] public section

/-!
# CoreJS: code sees a scope only through the names that are free in it

`Same`: two scopes that give the free names of a piece of code the same bindings, and the same `this`, run it the
same way: the same result in the same state, for every bound on the depth and every world. The states are equal, not
related, because a closure keeps only the bindings of the names its code can mean (`Env.capture`).

This is what lets a statement move to another module: the module's scope has to agree with the old one on the names
the statement mentions, and on nothing else.
-/

namespace CoreJS

variable {W : World} {α β γ : Type}

/-! ## Sequences -/

theorem M.map_congr {m m' : M W α} (f : α → β) (hm : m = m') : f <$> m = f <$> m' := by rw [hm]

/-- What an assignment target evaluates to names only names of the target. -/
theorem evalTarget_names {n : Nat} {env : Env} {t : Target} {s s' : State W} {r : Ref}
    (h : evalTarget n env t s = .ok r s') : ∀ x ∈ r.names, x ∈ t.free := by
  cases n with
  | zero =>
    unfold evalTarget at h; cases h
  | succ n =>
    cases t with
    | var x =>
      unfold evalTarget at h; cases h; simp [Ref.names, Target.free]
    | frozen x =>
      unfold evalTarget at h; cases h; simp [Ref.names, Target.free]
    | member o k =>
      unfold evalTarget at h
      obtain ⟨base, t1, _, h⟩ := bind_ok h
      obtain ⟨key, t2, _, h⟩ := bind_ok h
      cases h
      simp [Ref.names]
    | superMember k =>
      unfold evalTarget at h
      obtain ⟨key, t1, _, h⟩ := bind_ok h
      cases home : env.home with
      | none => simp [home, unknown] at h
      | some home' =>
        simp only [home] at h
        obtain ⟨obj, t2, _, h⟩ := bind_ok h
        cases h
        simp [Ref.names]

/-- An opaque statement that only makes functions does the same in two scopes that agree on the names it declares. -/
theorem initClosures_agree (code : Nat) (cells : List (Option Addr)) {env env' : Env} :
    ∀ (decls : List (Name × DeclKind)) (fns : List (String × Nat × Bool)) (part : Nat),
      (∀ x ∈ decls.map (·.1), env.vars.lookup x = env'.vars.lookup x) →
        (initClosures code cells env decls fns part : M W Unit) =
          initClosures code cells env' decls fns part
  | [], [], _, _ => rfl
  | [], _ :: _, _, _ => rfl
  | _ :: _, [], _, _ => rfl
  | (x, kind) :: decls, (name, length, constructor) :: fns, part, h => by
    unfold initClosures
    refine
      M.bind_congr rfl fun v =>
        M.bind_congr ?_ fun _ =>
          initClosures_agree code cells decls fns (part + 1) fun y hy =>
            h y (List.mem_cons_of_mem _ hy)
    split
    · exact writeVar_agree (h x List.mem_cons_self) v
    · exact initVar_agree (h x List.mem_cons_self) v

/-- An opaque statement is handed the same bindings in two scopes that agree on its names. -/
theorem opaqueCells_agree {decls : List (Name × DeclKind)} {funs : List OpaqueHoist}
    {free : List Name} {env env' : Env} (h : Agree (opaqueNames decls funs free) env env') :
    opaqueCells env decls funs free = opaqueCells env' decls funs free := by
  unfold opaqueCells
  exact List.map_congr_left fun x hx => h.vars x hx

/-! ## The interpreter, rule by rule -/

/-- Every function of the interpreter that takes a scope gives the same computation in two scopes that agree on the
free names of the code, with the bound `n` on the depth. -/
structure Same (W : World) (n : Nat) : Prop where
  expr : ∀ env env' e, Agree e.free env env' → (evalExpr n env e : M W _) = evalExpr n env' e
  args :
    ∀ env env' es, Agree (freeExprs es) env env' → (evalArgs n env es : M W _) = evalArgs n env' es
  target : ∀ env env' t, Agree t.free env env' → (evalTarget n env t : M W _) = evalTarget n env' t
  props :
    ∀ env env' a ps,
      Agree (freeProps ps) env env' → (evalProps n env a ps : M W _) = evalProps n env' a ps
  members :
    ∀ env env' proto c ms,
      Agree (freeMembers ms) env env' →
        (evalMembers n env proto c ms : M W _) = evalMembers n env' proto c ms
  fields :
    ∀ env env' a fs,
      Agree (fs.flatMap (·.2.free)) env env' →
        (evalFields n env a fs : M W _) = evalFields n env' a fs
  binding :
    ∀ env env' kind p v,
      Agree p.free env env' → (bindPattern n env kind p v : M W _) = bindPattern n env' kind p v
  stmt : ∀ env env' s, Agree s.free env env' → (execStmt n env s : M W _) = execStmt n env' s
  stmts :
    ∀ env env' ss,
      Agree (freeStmts ss) env env' → (execStmts n env ss : M W _) = execStmts n env' ss
  loop :
    ∀ env env' fresh test update body postTest,
      Agree (fresh ++ (test.free ++ (update.free ++ body.free))) env env' →
        (loop n env fresh test update body postTest : M W _) =
          loop n env' fresh test update body postTest

/-- `x` is among the free names of the whole, given that it is among those of a part (`hx`). -/
syntax "free_mem" : tactic

macro_rules
  | `(tactic| free_mem) =>
    `(tactic|
      ( intro x hx
        first
        | ( simp only [Expr.free, freeChain, Target.free, PropDef.free, ClassMember.free, Stmt.free, freeExprs,
              freeProps, freeMembers, freeStmts, BindingPattern.free, freeObjectBindings,
              freeArrayBindings, List.flatMap_cons, List.mem_append, List.mem_cons,
              List.not_mem_nil, or_false] at hx
            done)
        | ( try
              simp only [Expr.free, freeChain, Target.free, PropDef.free, ClassMember.free, Stmt.free,
                freeExprs, freeProps, freeMembers, freeStmts, BindingPattern.free,
                freeObjectBindings, freeArrayBindings, List.flatMap_cons, List.mem_append,
                List.mem_cons, List.not_mem_nil, or_false] at hx
            try
              simp only [Expr.free, freeChain, Target.free, PropDef.free, ClassMember.free, Stmt.free,
                freeExprs, freeProps, freeMembers, freeStmts, BindingPattern.free,
                freeObjectBindings, freeArrayBindings, List.flatMap_cons, List.mem_append,
                List.mem_cons, List.not_mem_nil, or_false]
            first
            | exact hx
            | simp only [hx, true_or, or_true])))

/-- This name is among the free names of the code that mentions it. -/
syntax "free_here" : tactic

macro_rules
  | `(tactic| free_here) => `(tactic| simp [Expr.free, Target.free, Stmt.free, BindingPattern.free])

-- Match the equality before proving agreement on the selected names.
syntax "same_apply " term:max " using " ident : tactic

macro_rules
  | `(tactic| same_apply $rule using $hN) =>
    `(tactic|
      ( with_reducible apply $rule
        with_reducible exact ($hN).mono (by free_mem)))

/-- A part of a rule: one of the interpreter's functions in the two scopes, or an operation that looks a name up. -/
syntax "same_part " ident ident : tactic

macro_rules
  | `(tactic| same_part $ih $hN) =>
    `(tactic|
      first
      | same_apply ($ih).expr using $hN
      | same_apply ($ih).args using $hN
      | same_apply ($ih).target using $hN
      | same_apply ($ih).props using $hN
      | same_apply ($ih).members using $hN
      | same_apply ($ih).fields using $hN
      | same_apply ($ih).binding using $hN
      | same_apply ($ih).stmt using $hN
      | same_apply ($ih).stmts using $hN
      | same_apply makeClassMethod_agree using $hN
      | same_apply makeFunc_agree using $hN
      | ( with_reducible apply makeFunc_agree
          with_reducible exact (($hN).mono (by free_mem)).withHome _)
      | with_reducible exact readVar_agree (($hN).vars _ (by free_here))
      | with_reducible exact writeVar_agree (($hN).vars _ (by free_here)) _
      | with_reducible exact initVar_agree (($hN).vars _ (by free_here)) _
      | with_reducible exact getRef_agree _ (by assumption)
      | with_reducible exact putRef_agree _ (by assumption) _)

/-- One step of a comparison: the same computation on both sides, a sequence, or a case split. -/
syntax "same_step" : tactic

macro_rules
  | `(tactic| same_step) =>
    `(tactic|
      first
      | with_reducible rfl
      | contradiction
      | with_reducible refine M.bind_congr ?_ (fun _ => ?_)
      | with_reducible refine M.map_congr _ ?_
      | split)

syntax "same " ident ident : tactic

macro_rules
  | `(tactic| same $ih $hN) =>
    `(tactic|
      repeat'
        first
        | same_part $ih $hN
        | same_step)

/-- `typeof` of a name: a name that does not resolve gives "undefined". -/
theorem evalExpr_typeof_var (n : Nat) (env : Env) (x : Name) :
    (evalExpr (n + 1) env (.unary .typeof (.var x)) : M W Val) =
      if (env.vars.lookup x).isNone then pure (.str "undefined")
      else readVar env x >>= fun v => getState >>= fun s => lift (unop s .typeof v) := by
  simp only [evalExpr]

section step

variable {n : Nat} (ih : Same W n)

include ih

/-- An assignment: the target first, then the rest, which looks up only the name the target gave. -/
theorem Same.assign_like {env env' : Env} {t : Target} {N : List Name} (hN : Agree N env env')
    (ht : ∀ x ∈ t.free, x ∈ N) {k k' : Ref → M W β}
    (hk : ∀ r, Agree r.names env env' → k r = k' r) :
    (evalTarget n env t >>= k : M W β) = evalTarget n env' t >>= k' := by
  rw [ih.target env env' t (hN.mono ht)]
  exact
    M.bind_congr_ok fun s r s' hr => by
      rw [hk r (hN.mono fun x hx => ht x (evalTarget_names hr x hx))]

theorem Same.cls_succ (env env' : Env) (name : DisplayName) (self : Bool) (ctor : Func)
    (members : List ClassMember) (hN : Agree (Expr.cls name self ctor members).free env env') :
    (evalExpr (n + 1) env (.cls name self ctor members) : M W _) =
      evalExpr (n + 1) env' (.cls name self ctor members) := by
  unfold evalExpr
  refine
    selfScope_congr (N' := (if self then [name.spelling] else []) ++ (ctor.free ++ freeMembers members)) self
      name.spelling hN (fun x hx => ?_) fun env1 env1' h1 => ?_
  · rcases List.mem_append.1 hx with hx | hx
    · cases self <;> simp at hx
      exact Or.inr ⟨rfl, hx⟩
    · by_cases hc : (self && x == name.spelling) = true
      · simp only [Bool.and_eq_true, beq_iff_eq] at hc
        exact Or.inr hc
      · exact
          Or.inl
            (by
              simp only [Expr.free, List.mem_filter]
              exact ⟨hx, by cases h : (self && x == name.spelling) <;> simp_all⟩)
  · have h2 : Agree (ctor.free ++ freeMembers members) env1 env1' :=
      h1.mono fun x hx => List.mem_append_right _ hx
    dsimp only [buildBaseClass]
    refine M.bind_congr rfl fun proto => ?_
    rw [capture_agree (h2.withHome (some proto))]
    refine M.bind_congr rfl fun c => M.bind_congr rfl fun _ => ?_
    refine
      M.bind_congr (ih.members _ _ _ _ _ (h2.mono fun x hx => List.mem_append_right _ hx))
        fun keys => ?_
    refine M.bind_congr rfl fun _ => M.bind_congr ?_ fun _ => M.bind_congr ?_ fun _ => rfl
    · exact initSelf_agree self (.obj c) fun hs => h1.vars name.spelling (by simp [hs])
    · apply evalStaticInitializers_eq
      intro step hstep
      exact
        ih.expr _ _ _
          (((h2.withThis (.obj c)).withHome (some c)).mono fun x hx =>
            List.mem_append_right _ (staticInitializers_free members keys step hstep x hx))

theorem Same.derived_succ (env env' : Env) (name : DisplayName) (self : Bool) (parent : Expr)
    (members : List ClassMember) (ctor : Option (List Stmt × SuperCall × Func))
    (hN : Agree (Expr.derived name self parent members ctor).free env env') :
    (evalExpr (n + 1) env (.derived name self parent members ctor) : M W _) =
      evalExpr (n + 1) env' (.derived name self parent members ctor) := by
  simp only [evalExpr]
  refine
    selfScope_congr (N' :=
      (if self then [name.spelling] else []) ++
        ((parent.free ++ freeMembers members) ++ derivedCtorFree ctor))
      self name.spelling hN (fun x hx => ?_) fun env1 env1' h1 => ?_
  · rcases List.mem_append.1 hx with hx | hx
    · cases self <;> simp at hx
      exact Or.inr ⟨rfl, hx⟩
    · by_cases hc : (self && x == name.spelling) = true
      · simp only [Bool.and_eq_true, beq_iff_eq] at hc
        exact Or.inr hc
      · exact
          Or.inl
            (by
              simp only [Expr.free, List.mem_filter]
              exact ⟨hx, by cases h : (self && x == name.spelling) <;> simp_all⟩)
  · have both : Agree ((parent.free ++ freeMembers members) ++ derivedCtorFree ctor) env1 env1' :=
      h1.mono fun x hx => List.mem_append_right _ hx
    have h2 :=
      both.mono fun x (hx : x ∈ parent.free ++ freeMembers members) => List.mem_append_left _ hx
    refine
      M.bind_congr (ih.expr _ _ _ (h2.mono fun x hx => List.mem_append_left _ hx)) fun base => ?_
    refine M.bind_congr rfl fun parents => ?_
    unfold finishDerived
    have sameCode := derivedCtorCode_agree (members := members) (ctor := ctor)
      (both.mono fun x hx => by
        rcases List.mem_append.mp hx with h | h
        · exact List.mem_append_right _ h
        · exact List.mem_append_left _ (List.mem_append_right _ h))
    refine M.bind_congr rfl fun proto => ?_
    dsimp only
    rw [sameCode proto [] (by simp)]
    refine M.bind_congr rfl fun c => M.bind_congr rfl fun _ => ?_
    refine
      M.bind_congr (ih.members _ _ _ _ _ (h2.mono fun x hx => List.mem_append_right _ hx))
        fun keys => ?_
    let fields :=
      (keys.zip (fieldInits members)).filterMap fun ((static, k), init) =>
        if static then none else some (k, init)
    have hcode := sameCode proto fields (instanceFields_free members keys)
    have hself := initSelf_agree (W := W) self (.obj c) fun hs => h1.vars name.spelling (by simp [hs])
    rw [hcode, hself]
    refine M.bind_congr rfl fun _ => M.bind_congr rfl fun _ => M.bind_congr ?_ fun _ => rfl
    apply evalStaticInitializers_eq
    intro step hstep
    exact
      ih.expr _ _ _
        (((h2.withThis (.obj c)).withHome (some c)).mono fun x hx =>
          List.mem_append_right _ (staticInitializers_free members keys step hstep x hx))

private theorem Same.chain (env env' : Env) (steps : List (ChainStep Expr))
    (value receiver : Val) (skipped : Bool) (hN : Agree (freeChain steps) env env') :
    (evalChain (evalExpr n env) (evalArgs n env) (callFn n) steps value receiver skipped : M W _) =
      evalChain (evalExpr n env') (evalArgs n env') (callFn n) steps value receiver skipped := by
  induction steps generalizing value receiver skipped with
  | nil => rfl
  | cons step rest next =>
    cases step <;> cases skipped <;> simp only [evalChain]
    all_goals
      repeat' first
        | with_reducible exact next _ _ _ (hN.mono (by free_mem))
        | same_part ih hN
        | same_step

set_option maxHeartbeats 1000000 in
theorem Same.expr_succ (env env' : Env) (e : Expr) (hN : Agree e.free env env') :
    (evalExpr (n + 1) env e : M W _) = evalExpr (n + 1) env' e := by
  cases e with
  | this =>
    unfold evalExpr; rw [hN.this]
  | getSuper
  | callSuper =>
    unfold evalExpr
    rw [hN.home, hN.this]
    same ih hN
  | chain base steps superReceiver =>
    unfold evalExpr
    rw [hN.this]
    refine M.bind_congr (ih.expr _ _ _ (hN.mono (by free_mem))) fun value => ?_
    exact ih.chain _ _ _ _ _ _ (hN.mono (by free_mem))
  | assign t rhs =>
    unfold evalExpr
    refine ih.assign_like hN (by free_mem) fun r hr => ?_
    same ih hN
  | assignOp t op rhs =>
    unfold evalExpr
    refine ih.assign_like hN (by free_mem) fun r hr => ?_
    same ih hN
  | assignLogical t op rhs =>
    unfold evalExpr
    refine ih.assign_like hN (by free_mem) fun r hr => ?_
    same ih hN
  | update t inc pre =>
    unfold evalExpr
    refine ih.assign_like hN (by free_mem) fun r hr => ?_
    same ih hN
  | cls name self ctor members => exact ih.cls_succ env env' name self ctor members hN
  | derived name self parent members ctor =>
    exact ih.derived_succ env env' name self parent members ctor hN
  | unary op a =>
    cases op with
    | typeof =>
      cases a with
      | var x =>
        rw [evalExpr_typeof_var, evalExpr_typeof_var, hN.vars x (by free_here),
          readVar_agree (hN.vars x (by free_here))]
      | _ =>
        unfold evalExpr; same ih hN
    | _ =>
      unfold evalExpr; same ih hN
  | _ =>
    unfold evalExpr; same ih hN

theorem Same.args_succ (env env' : Env) (es : List Expr) (hN : Agree (freeExprs es) env env') :
    (evalArgs (n + 1) env es : M W _) = evalArgs (n + 1) env' es := by
  cases es with
  | nil => rfl
  | cons e
    es =>
    have head :=
      ih.expr env env' e.argument.2 (hN.mono fun x hx => List.mem_append_left _ (by simpa using hx))
    have tail := ih.args env env' es (hN.mono fun _ hx => List.mem_append_right _ hx)
    unfold evalArgs
    generalize ha : e.argument = arg at *
    obtain ⟨spread, operand⟩ := arg
    dsimp only at head
    dsimp only
    rw [head, tail]

theorem Same.target_succ (env env' : Env) (t : Target) (hN : Agree t.free env env') :
    (evalTarget (n + 1) env t : M W _) = evalTarget (n + 1) env' t := by
  cases t with
  | superMember k =>
    unfold evalTarget
    rw [hN.home, hN.this]
    same ih hN
  | _ => unfold evalTarget; same ih hN

theorem Same.props_succ (env env' : Env) (a : Addr) (ps : List PropDef)
    (hN : Agree (freeProps ps) env env') :
    (evalProps (n + 1) env a ps : M W _) = evalProps (n + 1) env' a ps := by
  cases ps <;> unfold evalProps <;> same ih hN

theorem Same.members_succ (env env' : Env) (proto c : Addr) (ms : List ClassMember)
    (hN : Agree (freeMembers ms) env env') :
    (evalMembers (n + 1) env proto c ms : M W _) = evalMembers (n + 1) env' proto c ms := by
  cases ms <;> unfold evalMembers <;> same ih hN

theorem Same.fields_succ (env env' : Env) (a : Addr) (fs : List (PropertyKey × Expr))
    (hN : Agree (fs.flatMap (·.2.free)) env env') :
    (evalFields (n + 1) env a fs : M W _) = evalFields (n + 1) env' a fs := by
  cases fs <;> unfold evalFields <;> same ih hN

theorem Same.stmts_succ (env env' : Env) (ss : List Stmt) (hN : Agree (freeStmts ss) env env') :
    (execStmts (n + 1) env ss : M W _) = execStmts (n + 1) env' ss := by
  cases ss <;> unfold execStmts <;> same ih hN

end step

section step

variable {n : Nat} (ih : Same W n)

include ih

theorem Same.binding_succ (env env' : Env) (kind : DeclKind) (p : BindingPattern) (v : Val)
    (hN : Agree p.free env env') :
    (bindPattern (n + 1) env kind p v : M W _) = bindPattern (n + 1) env' kind p v := by
  cases p with
  | name x =>
    simp only [bindPattern]; cases kind <;> same ih hN
  | defaultValue target fallback =>
    simp only [bindPattern]; same ih hN
  | array elements
    rest =>
    have elementScopes :
      ∀ elements cursor,
        Agree (freeArrayBindings elements) env env' →
          (bindArrayElements (callFn n) (bindPattern n env kind) elements cursor : M W _) =
            bindArrayElements (callFn n) (bindPattern n env' kind) elements cursor := by
      intro elements
      induction elements with
      | nil => exact fun _ _ => rfl
      | cons pattern tail step =>
        intro cursor agree
        simp only [bindArrayElements]
        refine M.bind_congr rfl fun result => ?_
        cases pattern with
        | none => exact step _ agree
        | some target =>
          simp only [Option.elim]
          rw [ih.binding _ _ _ _ _ (agree.mono fun x hx => by simp [freeArrayBindings, hx])]
          refine M.bind_congr rfl fun bound => ?_
          cases bound
          · rfl
          · exact step _ (agree.mono fun x hx => by simp [freeArrayBindings, hx])
    simp only [bindPattern, bindArrayPattern]
    refine M.bind_congr rfl fun cursor => ?_
    refine
      M.bind_congr (elementScopes elements (some cursor) (hN.mono fun x hx => ?_)) fun next => ?_
    · cases rest <;> simp [BindingPattern.free, hx]
    · cases rest with
      | none => rfl
      | some target =>
        refine M.bind_congr rfl fun values => M.bind_congr rfl fun a => ?_
        exact
          ih.binding _ _ _ _ _
            (hN.mono fun x hx => by
              change x ∈ freeArrayBindings elements ++ target.free
              exact List.mem_append_right _ hx)
  | object props =>
    simp only [bindPattern]
    have fields :
      ∀ props : List (Expr × BindingPattern),
        Agree (freeObjectBindings props) env env' →
          (props.forM
                (fun (key, field) => do
                  let key ← evalExpr n env key
                  let v' ← getProp (callFn n) v key
                  bindPattern n env kind field v') :
              M W Unit) =
            props.forM
              (fun (key, field) => do
                let key ← evalExpr n env' key
                let v' ← getProp (callFn n) v key
                bindPattern n env' kind field v') := by
      intro props
      induction props with
      | nil => exact fun _ => rfl
      | cons item rest step =>
        obtain ⟨key, field⟩ := item
        intro agree
        unfold List.forM
        repeat'
          first
          | same_apply step using agree
          | same_part ih agree
          | same_step
    split <;>
      first
      | rfl
      | exact fields props hN

theorem Same.stmt_succ (env env' : Env) (s : Stmt) (hN : Agree s.free env env') :
    (execStmt (n + 1) env s : M W _) = execStmt (n + 1) env' s := by
  cases s with
  | decl kind x e => cases kind <;> unfold execStmt <;> same ih hN
  | block ss =>
    unfold execStmt
    refine
      enterBlock_congr (N' := freeStmts ss) ss hN (fun x hx => ?_) (fun f hf x hx => ?_)
        fun env1 env1' h1 => ih.stmts _ _ _ h1
    · by_cases hc : (lexNames ss).contains x = true
      · exact Or.inr (List.contains_iff_mem.1 hc)
      · exact
          Or.inl
            (by
              simp only [Stmt.free, List.mem_filter]; exact ⟨hx, by simpa using hc⟩)
    · exact free_mem_freeStmts (funDecl_of_mem hf) x (by simp [Stmt.free, hx])
  | loop init test update body postTest =>
    unfold execStmt
    refine
      enterBlock_congr (N' :=
        (freeStmts init ++ (test.free ++ (update.free ++ body.free))) ++ lexNames init) init hN
        (fun x hx => ?_) (fun f hf x hx => ?_) fun env1 env1' h1 => ?_
    · rcases List.mem_append.1 hx with hx | hx
      · by_cases hc : (lexNames init).contains x = true
        · exact Or.inr (List.contains_iff_mem.1 hc)
        · exact
            Or.inl
              (by
                simp only [Stmt.free, List.mem_filter]; exact ⟨hx, by simpa using hc⟩)
      · exact Or.inr hx
    · have := free_mem_freeStmts (funDecl_of_mem hf) x (by simp [Stmt.free, hx])
      exact List.mem_append_left _ (List.mem_append_left _ this)
    · refine M.bind_congr (ih.stmts _ _ _ (h1.mono fun x hx => by simp [hx])) fun _ => ?_
      dsimp only
      refine
        copyBindings_congr _ h1 (fun x hx => List.mem_append_right _ (fresh_lex init x hx))
          fun env2 env2' h2 => ih.loop _ _ _ _ _ _ postTest (h2.mono fun x hx => ?_)
      rcases List.mem_append.1 hx with hx | hx
      · exact List.mem_append_right _ (fresh_lex init x hx)
      · exact List.mem_append_left _ (List.mem_append_right _ hx)
  | breakScope body =>
    simp only [execStmt]
    rw [ih.stmt _ _ body hN]
  | forOf kind pattern source
    body =>
    let head := [Stmt.bind kind pattern .undef]
    have lex : lexNames head = if kind == .var then [] else pattern.names := by
      cases kind <;> simp [head, lexNames, lexDecls, List.map_map, Function.comp_def]
    let needed := source.free ++ pattern.free ++ body.free
    have enter {β : Type} {k k' : Env → M W β} (hk : ∀ e e', Agree needed e e' → k e = k' e') :
      enterBlock env head >>= k = enterBlock env' head >>= k' := by
      apply
        enterBlock_congr head hN (fun x hx => ?_) (fun f hf => by simp [head, funDecls] at hf) hk
      by_cases h : (lexNames head).contains x
      · exact Or.inr (List.contains_iff_mem.mp h)
      · exact
          Or.inl
            (by
              simp only [Stmt.free, List.mem_filter]
              refine ⟨hx, ?_⟩
              simpa only [← lex, Bool.not_eq_true'] using Bool.eq_false_iff.2 h)
    simp only [execStmt]
    apply enter
    intro sourceEnv sourceEnv' sourceAgree
    refine
      M.bind_congr (ih.expr _ _ _ (sourceAgree.mono (fun x hx => by simp [needed, hx]))) fun v => ?_
    refine M.bind_congr rfl fun cursor => ?_
    apply congrArg (fun iteration => loopIterator (callFn n) iteration n cursor)
    funext value
    apply enter
    intro iterationEnv iterationEnv' iterationAgree
    refine
      M.bind_congr (ih.binding _ _ _ _ _ (iterationAgree.mono fun x hx => by simp [needed, hx]))
        fun _ => ?_
    exact ih.stmt _ _ _ (iterationAgree.mono fun x hx => by simp [needed, hx])
  | tryCatch body param handler =>
    unfold execStmt
    dsimp only
    rw [ih.stmt env env' body (hN.mono (by free_mem))]
    funext s
    cases execStmt n env' body s with
    | throw v s' =>
      dsimp only
      refine congrFun (?_ : _ = _) s'
      cases param with
      | none => exact ih.stmt _ _ _ (hN.mono fun x hx => by simp [Stmt.free, hx])
      | some
        p =>
        refine
          declare_congr (N' := handler.free) _ hN (fun x hx => ?_) fun env1 env1' h1 =>
            ih.stmt _ _ _ h1
        by_cases hp : x = p
        · exact Or.inr (by simp [hp])
        · exact
            Or.inl
              (by
                simp only [Stmt.free, List.mem_append, List.mem_filter]
                refine Or.inr ⟨hx, ?_⟩
                rw [Bool.not_eq_true']
                exact beq_eq_false_iff_ne.2 fun h => hp (Option.some.inj h).symm)
    | _ => rfl
  | tryFinally body finalizer =>
    unfold execStmt
    dsimp only
    rw [ih.stmt env env' body (hN.mono (by free_mem)),
      ih.stmt env env' finalizer (hN.mono (by free_mem))]
  | «opaque» code decls funs free run =>
    cases run with
    | world =>
      unfold execStmt
      dsimp only
      rw [hN.this, opaqueCells_agree hN]
    | closures fns =>
      unfold execStmt
      dsimp only
      rw [opaqueCells_agree hN,
        initClosures_agree code _ decls fns _ fun x hx =>
          hN.vars x
            (by
              simp only [Stmt.free, opaqueNames]; exact List.mem_append_left _ hx)]
  | _ =>
    unfold execStmt; same ih hN

theorem Same.loop_succ (env env' : Env) (fresh : List Name) (test update : Expr) (body : Stmt)
    (postTest : Bool) (hN : Agree (fresh ++ (test.free ++ (update.free ++ body.free))) env env') :
    (CoreJS.loop (n + 1) env fresh test update body postTest : M W _) =
      CoreJS.loop (n + 1) env' fresh test update body postTest := by
  have tests (phase : Bool) :
    (loopCondition phase (evalExpr n env test) : M W Bool) =
      loopCondition phase (evalExpr n env' test) :=
    congrArg (loopCondition phase) (ih.expr _ _ _ (hN.mono fun x hx => by simp [hx]))
  unfold CoreJS.loop
  refine M.bind_congr (tests _) fun b => ?_
  split
  · rfl
  · refine M.bind_congr (ih.stmt _ _ _ (hN.mono fun x hx => by simp [hx])) fun flow => ?_
    split <;>
      first
      | rfl
      | refine M.bind_congr (tests _) fun again => ?_
        split
        · rfl
        · exact
            copyBindings_congr fresh hN (fun x hx => by simp [hx]) fun env1 env1' h1 =>
              M.bind_congr (ih.expr _ _ _ (h1.mono fun x hx => by simp [hx])) fun _ =>
                ih.loop _ _ _ _ _ _ postTest h1

end step

/-- **Code sees a scope only through its free names.** Two scopes that agree on the free names of a piece of code,
and on `this`, run it the same way: the same result in the same state, for every bound and every world. -/
theorem same : ∀ n, Same W n
  | 0 =>
    ⟨fun _ _ _ _ => rfl, fun _ _ _ _ => rfl, fun _ _ _ _ => rfl, fun _ _ _ _ _ => rfl,
      fun _ _ _ _ _ _ => rfl, fun _ _ _ _ _ => rfl, fun _ _ _ _ _ _ => rfl, fun _ _ _ _ => rfl,
      fun _ _ _ _ => rfl, fun _ _ _ _ _ _ _ _ => rfl⟩
  | n + 1 =>
    have ih := same n
    ⟨ih.expr_succ, ih.args_succ, ih.target_succ, ih.props_succ, ih.members_succ, ih.fields_succ,
      ih.binding_succ, ih.stmt_succ, ih.stmts_succ, ih.loop_succ⟩

/-- A statement of a program, run in the scopes of two modules that agree on the names it mentions. -/
theorem runUnit_agree {env env' : Env} {s : Stmt} (h : Agree s.free env env') (fuel id : Nat) :
    (runUnit fuel env id s : M W Flow) = runUnit fuel env' id s := by
  unfold runUnit
  rw [(same fuel).stmt env env' s h]

theorem lookup_filterMap (f : Name → Option Addr) (x : Name) :
    ∀ (l : List Name),
      (l.filterMap fun y => (f y).map (y, ·)).lookup x = if x ∈ l then f x else none
  | [] => rfl
  | y :: l => by
    have ih := lookup_filterMap f x l
    by_cases hxy : x = y
    · subst hxy
      cases hf : f x with
      | none =>
        simp only [List.filterMap_cons, hf, Option.map_none, List.mem_cons, true_or, ite_true]
        rw [ih]
        split <;> simp [hf]
      | some a => simp [hf]
    · have hne : (x == y) = false := by simpa using hxy
      cases hf : f y with
      | none => simp [hf, ih, hxy]
      | some a => simp [hf, List.lookup_cons, hne, ih, hxy]

/-- What a closure keeps is enough: code runs in the bindings a closure kept of a scope as it runs in the scope,
when the kept names include its free names. -/
theorem capture_faithful (n : Nat) (env : Env) (s : Stmt) (N : List Name)
    (hN : ∀ x ∈ s.free, x ∈ N) : (execStmt n (env.capture N) s : M W Flow) = execStmt n env s := by
  refine (same n).stmt _ _ s ⟨rfl, rfl, fun x hx => ?_⟩
  show (N.eraseDups.filterMap fun y => (env.vars.lookup y).map (y, ·)).lookup x = _
  simp only [lookup_filterMap, List.mem_eraseDups, hN x hx, ite_true]

end CoreJS

end
