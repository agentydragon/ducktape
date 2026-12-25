module

public import EsmSplit.CoreJS.Runtime.ClassOps
public import EsmSplit.CoreJS.Runtime.FunctionOps
public import EsmSplit.CoreJS.Equivalence.UnitAgreement

@[expose] public section

/-! Scope agreement for the runtime operations used by the machine.
Binding reads, writes and initialization depend on the resolved address.
For [OrdinaryFunctionCreate](https://tc39.es/ecma262/#sec-ordinaryfunctioncreate),
CoreJS captures only the free bindings, receiver and home object, after
introducing any local self binding. -/

namespace CoreJS

variable {W : World} {α β : Type}

theorem M.bind_congr {m m' : M W α} {f f' : α → M W β} (hm : m = m') (hf : ∀ a, f a = f' a) :
    m >>= f = m' >>= f' := by
  subst hm
  exact congrArg _ (funext hf)

/-- The rest of a sequence has to agree only on what the first part can give. -/
theorem M.bind_congr_ok {m : M W α} {f f' : α → M W β}
    (hf : ∀ s a s', m s = .ok a s' → f a s' = f' a s') : m >>= f = m >>= f' := by
  funext s
  simp only [M.bind_apply]
  cases h : m s with
  | ok a s' => exact hf s a s' h
  | _ => rfl

theorem forM_congr {f g : α → M W PUnit} :
    ∀ (l : List α), (∀ a ∈ l, f a = g a) → l.forM f = l.forM g
  | [], _ => rfl
  | a :: l, h => by
    show (f a >>= fun _ => l.forM f) = (g a >>= fun _ => l.forM g)
    exact
      M.bind_congr (h a (List.mem_cons_self ..)) fun _ =>
        forM_congr l fun b hb => h b (List.mem_cons_of_mem _ hb)

theorem readVar_agree {env env' : Env} {x : Name} (h : env.vars.lookup x = env'.vars.lookup x) :
    (readVar env x : M W Val) = readVar env' x := by
  unfold readVar
  rw [h]

theorem writeVar_agree {env env' : Env} {x : Name} (h : env.vars.lookup x = env'.vars.lookup x)
    (v : Val) : (writeVar env x v : M W Unit) = writeVar env' x v := by
  unfold writeVar
  rw [h]

theorem initVar_agree {env env' : Env} {x : Name} (h : env.vars.lookup x = env'.vars.lookup x)
    (v : Val) : (initVar env x v : M W Unit) = initVar env' x v := by
  unfold initVar
  rw [h]

/-! ## Entering a scope -/

theorem newCells_names :
    ∀ (bs : List (Name × Binding)) {s s' : State W} {frame : List (Name × Addr)},
      newCells bs s = .ok frame s' → frame.map (·.1) = bs.map (·.1)
  | [], s, s', frame, h => by
    unfold newCells at h; cases h; rfl
  | (x, b) :: rest, s, s', frame, h => by
    unfold newCells at h
    simp only [M.bind_apply] at h
    cases hcell : newCell b s <;> simp only [hcell] at h <;> try contradiction
    rename_i a t
    cases htail : newCells rest t <;> simp only [htail] at h <;> try contradiction
    cases h
    simp [newCells_names rest htail]

/-- What follows new bindings has to agree only for frames with the names that were declared. -/
theorem newCells_congr {bs : List (Name × Binding)} {k k' : List (Name × Addr) → M W β}
    (h : ∀ frame, frame.map (·.1) = bs.map (·.1) → k frame = k' frame) :
    newCells bs >>= k = newCells bs >>= k' :=
  M.bind_congr_ok fun _ frame _ hs => by rw [h frame (newCells_names bs hs)]

theorem declare_bind (env : Env) (bs : List (Name × Binding)) (k : Env → M W β) :
    declare env bs >>= k =
      newCells bs >>= fun frame => k { env with vars := frame ++ env.vars } := by
  unfold declare
  rw [bind_assoc]
  rfl

/-- A scope entered from two scopes that agree on `N`: what follows may assume they agree on `N'`, the names of `N`
and the declared ones. -/
theorem declare_congr {N N' : List Name} {env env' : Env} (bs : List (Name × Binding))
    {k k' : Env → M W β} (h : Agree N env env') (sub : ∀ x ∈ N', x ∈ N ∨ x ∈ bs.map (·.1))
    (hk : ∀ env1 env1', Agree N' env1 env1' → k env1 = k' env1') :
    declare env bs >>= k = declare env' bs >>= k' := by
  rw [declare_bind, declare_bind]
  exact newCells_congr fun frame hframe => hk _ _ (h.push frame fun x hx => hframe ▸ sub x hx)

theorem selfScope_congr {N N' : List Name} {env env' : Env} (self : Bool) (name : Name)
    {k k' : Env → M W β} (h : Agree N env env') (sub : ∀ x ∈ N', x ∈ N ∨ (self = true ∧ x = name))
    (hk : ∀ env1 env1', Agree N' env1 env1' → k env1 = k' env1') :
    selfScope env self name >>= k = selfScope env' self name >>= k' := by
  unfold selfScope
  cases self with
  | false => exact hk _ _ (h.mono fun x hx => (sub x hx).elim id fun h' => by simp at h')
  | true =>
    refine declare_congr _ h (fun x hx => ?_) hk
    rcases sub x hx with hN | ⟨_, rfl⟩
    · exact Or.inl hN
    · exact Or.inr (by simp)

theorem initSelf_agree {env env' : Env} (self : Bool) {name : Name} (v : Val)
    (h : self = true → env.vars.lookup name = env'.vars.lookup name) :
    (initSelf env self name v : M W Unit) = initSelf env' self name v := by
  unfold initSelf
  cases self with
  | false => rfl
  | true => exact initVar_agree (h rfl) v

/-- A function made in two scopes that agree on its free names is the same object. -/
theorem makeFunc_agree {env env' : Env} {f : Func} (h : Agree f.free env env')
    (displayName : DisplayName := f.display) :
    (makeFunc env f displayName : M W Val) = makeFunc env' f displayName := by
  unfold makeFunc
  refine selfScope_congr (N' := f.closes) f.self f.name h (fun x hx => ?_) fun env1 env1' h1 => ?_
  · unfold Func.closes at hx
    cases hs : f.self with
    | false =>
      simp [hs] at hx; exact Or.inl hx
    | true =>
      simp only [hs, ite_true, List.mem_cons] at hx
      exact hx.elim (fun e => Or.inr ⟨rfl, e⟩) Or.inl
  · rw [capture_agree h1]
    refine M.bind_congr rfl fun a => M.bind_congr rfl fun _ => M.bind_congr ?_ fun _ => rfl
    exact initSelf_agree f.self (.obj a) fun hs => h1.vars f.name (by simp [Func.closes, hs])

theorem boundCells_agree (s : State W) {env env' : Env} {names : List Name}
    (h : ∀ x ∈ names, env.vars.lookup x = env'.vars.lookup x) :
    boundCells s env names = boundCells s env' names := by
  unfold boundCells
  exact filterMap_congr _ fun x hx => by rw [h x hx]

/-- [CreatePerIterationEnvironment](https://tc39.es/ecma262/#sec-createperiterationenvironment)
for the selected loop bindings. Copy the innermost cells in the current
state so each iteration can capture its own bindings. -/
theorem copyBindings_congr {N : List Name} {env env' : Env} (names : List Name) {k k' : Env → M W β}
    (h : Agree N env env') (hnames : ∀ x ∈ names, x ∈ N)
    (hk : ∀ env1 env1', Agree N env1 env1' → k env1 = k' env1') :
    copyBindings env names >>= k = copyBindings env' names >>= k' := by
  unfold copyBindings
  rw [bind_assoc, bind_assoc]
  refine M.bind_congr rfl fun s => ?_
  rw [boundCells_agree s fun x hx => h.vars x (hnames x hx)]
  exact declare_congr _ h (fun x hx => Or.inl hx) hk

/-! ## The names of the parts of a statement list -/

theorem free_mem_freeStmts {s : Stmt} : ∀ {ss : List Stmt}, s ∈ ss → ∀ x ∈ s.free, x ∈ freeStmts ss
  | t :: ss, hs, x, hx => by
    unfold freeStmts
    rcases List.mem_cons.1 hs with rfl | hs
    · exact List.mem_append_left _ hx
    · exact List.mem_append_right _ (free_mem_freeStmts hs x hx)

theorem funDecl_of_mem {f : Func} {ss : List Stmt} (h : f ∈ funDecls ss) : Stmt.funDecl f ∈ ss := by
  unfold funDecls at h
  obtain ⟨s, hs, hf⟩ := List.mem_filterMap.1 h
  cases s <;> simp at hf
  subst hf
  exact hs

theorem funDecl_name_lex {f : Func} {ss : List Stmt} (h : Stmt.funDecl f ∈ ss) :
    f.name ∈ lexNames ss := by
  unfold lexNames lexDecls
  exact List.mem_map.2 ⟨(f.name, true), List.mem_flatMap.2 ⟨_, h, by simp⟩, rfl⟩

theorem lexBindings_names (ss : List Stmt) :
    ((lexDecls ss).map fun (x, mutable) => (x, ({ value := none, mutable } : Binding))).map (·.1) =
      lexNames ss := by
  simp [lexNames, List.map_map, Function.comp_def]

/-- [BlockDeclarationInstantiation](https://tc39.es/ecma262/#sec-blockdeclarationinstantiation)
for CoreJS lexical bindings and function declarations.
A block entered from two scopes that agree on `N`: its functions are the same objects, and what follows may
assume the scopes agree on `N'`, names of `N` and names the block declares. -/
theorem enterBlock_congr {N N' : List Name} {env env' : Env} (ss : List Stmt) {k k' : Env → M W β}
    (h : Agree N env env') (sub : ∀ x ∈ N', x ∈ N ∨ x ∈ lexNames ss)
    (hfuns : ∀ f ∈ funDecls ss, ∀ x ∈ f.free, x ∈ N')
    (hk : ∀ env1 env1', Agree N' env1 env1' → k env1 = k' env1') :
    enterBlock env ss >>= k = enterBlock env' ss >>= k' := by
  unfold enterBlock
  rw [bind_assoc, bind_assoc]
  refine declare_congr (N' := N' ++ lexNames ss) _ h (fun x hx => ?_) fun env1 env1' h1 => ?_
  · rw [lexBindings_names]
    rcases List.mem_append.1 hx with h' | h'
    · exact sub x h'
    · exact Or.inr h'
  · rw [bind_assoc, bind_assoc]
    refine M.bind_congr (forM_congr _ fun f hf => ?_) fun _ => ?_
    · exact
        M.bind_congr (makeFunc_agree (h1.mono fun x hx => List.mem_append_left _ (hfuns f hf x hx)))
          fun v =>
          initVar_agree (h1.vars _ (List.mem_append_right _ (funDecl_name_lex (funDecl_of_mem hf))))
            v
    · exact hk _ _ (h1.mono fun x hx => List.mem_append_left _ hx)

theorem fresh_lex (ss : List Stmt) :
    ∀ x ∈ perIterationBindings ss, x ∈ lexNames ss := by
  intro x hx
  unfold perIterationBindings at hx
  obtain ⟨⟨y, m⟩, hp, h⟩ := List.mem_filterMap.1 hx
  cases m <;> simp at h
  subst h
  exact List.mem_map.2 ⟨_, hp, rfl⟩

/-- The names an assignment looks up. -/
def Ref.names : Ref → List Name
  | .name x | .frozen x => [x]
  | .prop .. | .superProp .. => []

/-- A successful super target already holds the home, the parent chosen
in this state, the receiver and the key. Using that reference requires
no further name lookup, even when the parent is null. -/
theorem makeSuperRef_names {home : Option Addr} {receiver key : Val} {s t : State W} {ref : Ref}
    (made : makeSuperRef home receiver key s = .ok ref t) : ref.names = [] := by
  cases home with
  | none => cases made
  | some home =>
    unfold makeSuperRef at made
    obtain ⟨obj, _, _, result⟩ := bind_ok made
    cases result
    rfl

theorem getRef_agree (call : Call W) {env env' : Env} {r : Ref} (h : Agree r.names env env') :
    getRef call env r = getRef call env' r := by
  cases r with
  | name x => exact readVar_agree (h.vars x (by simp [Ref.names]))
  | frozen x => exact readVar_agree (h.vars x (by simp [Ref.names]))
  | prop base key | superProp home parent receiver key => rfl

theorem putRef_agree (call : Call W) {env env' : Env} {r : Ref} (h : Agree r.names env env')
    (v : Val) : putRef call env r v = putRef call env' r v := by
  cases r with
  | name x => exact writeVar_agree (h.vars x (by simp [Ref.names])) v
  | frozen x => rfl
  | prop base key | superProp home parent receiver key => rfl

theorem makeClassMethod_agree {env env' : Env} {f : Func} (h : Agree f.free env env') (home : Addr)
    (key : PropertyKey) (affix : String) :
    (makeClassMethod env home key affix f : M W Val) = makeClassMethod env' home key affix f := by
  cases key with
  | str => exact makeFunc_agree (h.withHome (some home)) _
  | symbol id =>
    cases id with
    | wellKnown => exact makeFunc_agree (h.withHome (some home)) _
    | registered | fresh => rfl

theorem fieldInits_free :
    ∀ (ms : List ClassMember), ∀ init ∈ fieldInits ms, ∀ x ∈ init.free, x ∈ freeMembers ms
  | m :: ms, init, hinit, x, hx => by
    unfold freeMembers
    cases m with
    | field static k e =>
      unfold fieldInits at hinit
      rcases List.mem_cons.1 hinit with rfl | hinit
      · exact List.mem_append_left _ (by simp [ClassMember.free, hx])
      · exact List.mem_append_right _ (fieldInits_free ms init hinit x hx)
    | method
    | getter
    | setter
    | staticBlock =>
      unfold fieldInits at hinit
      exact List.mem_append_right _ (fieldInits_free ms init hinit x hx)

theorem staticInitializers_free (ms : List ClassMember) (keys : List (Bool × PropertyKey))
    (step : Option PropertyKey × Expr) (hstep : step ∈ staticInitializers ms keys) :
    ∀ x ∈ step.2.free, x ∈ freeMembers ms := by
  induction ms generalizing keys with
  | nil => simp [staticInitializers] at hstep
  | cons m ms ih =>
    intro x hx
    have tail (k : List (Bool × PropertyKey)) (h : step ∈ staticInitializers ms k) :=
      List.mem_append_right m.free (ih k h x hx)
    change x ∈ m.free ++ freeMembers ms
    cases m with
    | method
    | getter
    | setter => exact tail keys hstep
    | staticBlock f =>
      rcases List.mem_cons.mp hstep with rfl | h
      · exact List.mem_append_left _ (by simpa [ClassMember.free, Expr.free, freeExprs] using hx)
      · exact tail keys h
    | field static key init =>
      cases keys with
      | nil => exact tail [] hstep
      | cons k ks =>
        rcases k with ⟨_, name⟩
        cases static
        · exact tail ks hstep
        · rcases List.mem_cons.mp hstep with rfl | h
          · exact List.mem_append_left _ (List.mem_append_right key.free hx)
          · exact tail ks h

theorem evalStaticInitializers_eq {eval eval' : Expr → M W Val} (target : Addr)
    (plan : List (Option PropertyKey × Expr)) (h : ∀ step ∈ plan, eval step.2 = eval' step.2) :
    evalStaticInitializers eval target plan = evalStaticInitializers eval' target plan := by
  induction plan with
  | nil => rfl
  | cons step steps ih =>
    rcases step with ⟨key, init⟩
    unfold evalStaticInitializers
    rw [h _ List.mem_cons_self, ih (fun step hstep => h step (List.mem_cons_of_mem _ hstep))]

/-- Instance fields keep the initializer's bindings even though their keys
have already been evaluated when the constructor is installed. -/
theorem instanceFields_free (members : List ClassMember) (keys : List (Bool × PropertyKey)) :
    let fields := (keys.zip (fieldInits members)).filterMap fun ((static, k), init) =>
      if static then none else some (k, init)
    ∀ x ∈ fields.flatMap (·.2.free), x ∈ freeMembers members := by
  intro fields x hx
  obtain ⟨⟨k, init⟩, hmem, hx⟩ := List.mem_flatMap.1 hx
  obtain ⟨⟨⟨static, k'⟩, init'⟩, hzip, hsome⟩ := List.mem_filterMap.1 hmem
  cases static <;> simp at hsome
  obtain ⟨rfl, rfl⟩ := hsome
  exact fieldInits_free members _ (List.of_mem_zip hzip).2 x hx

theorem derivedCtorCode_agree {env env' : Env} {members : List ClassMember}
    {ctor : Option (List Stmt × SuperCall × Func)}
    (h : Agree (derivedCtorFree ctor ++ freeMembers members) env env')
    (proto : Addr) (fields : List (PropertyKey × Expr))
    (hfree : ∀ x ∈ fields.flatMap (·.2.free), x ∈ freeMembers members) :
    derivedCtorCode { env with home := some proto } ctor fields =
      derivedCtorCode { env' with home := some proto } ctor fields := by
  have agree : Agree (derivedCtorFree ctor ++ fields.flatMap (·.2.free)) env env' :=
    h.mono fun x hx => List.mem_append.mpr ((List.mem_append.mp hx).imp_right (hfree x))
  unfold derivedCtorCode
  rw [capture_agree (agree.withHome (some proto))]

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

end CoreJS

end
