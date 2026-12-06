import EsmSplit.CoreJS.ClassOrigin
import EsmSplit.CoreJS.Frame

/-! An initializer built from primitives, binding reads, functions, regular
expressions, local operators, arrays and object literals with string keys
does not throw once every binding it reads is
initialized. A moved declaration of this shape therefore cannot throw ahead of
the units it crosses. Classes are excluded: defining a static `prototype`
throws in the model. -/

namespace CoreJS

variable {W : World}

/-- Every outcome except a JavaScript exception. -/
def Res.NoThrow {α : Type} : Res W α → Prop
  | .throw _ _ => False
  | _ => True

theorem noThrow_bind {α β : Type} {m : M W α} {f : α → M W β} {s : State W}
    (hm : (m s).NoThrow) (hf : ∀ a s', m s = .ok a s' → (f a s').NoThrow) :
    ((m >>= f) s).NoThrow := by
  rw [M.bind_apply]
  cases h : m s with
  | ok a s' => exact hf a s' h
  | throw v s' => rw [h] at hm; exact hm.elim
  | unknown why s' => trivial
  | fuel => trivial
  | violated _ => trivial

theorem noThrow_pure {α : Type} (a : α) (s : State W) : ((pure a : M W α) s).NoThrow :=
  trivial

/-- A value operation that can only give up, never raise a language error. -/
theorem noThrow_lift {α : Type} {x : Except Abort α} (hx : ∀ k msg, x ≠ .error (.error k msg))
    (s : State W) : ((lift x : M W α) s).NoThrow := by
  rcases x with (⟨k, msg⟩ | why) | a
  · exact (hx k msg rfl).elim
  · trivial
  · trivial

theorem lift_ok_state {α : Type} {x : Except Abort α} {s s' : State W} {a : α}
    (h : (lift x : M W α) s = .ok a s') : s' = s := by
  rcases x with (_ | _) | _ <;> simp [lift, throwErr, throwVal, unknown, pure] at h
  exact h.2.symm

theorem noThrow_alloc (o : Obj) (s : State W) : ((alloc o : M W Addr) s).NoThrow := by
  unfold alloc
  split <;> trivial

/-- A computation that does not throw from any state. -/
def NeverThrows {α : Type} (m : M W α) : Prop :=
  ∀ s, (m s).NoThrow

theorem NeverThrows.bind {α β : Type} {m : M W α} {f : α → M W β} (hm : NeverThrows m)
    (hf : ∀ a, NeverThrows (f a)) : NeverThrows (m >>= f) :=
  fun s => noThrow_bind (hm s) fun a s' _ => hf a s'

theorem neverThrows_pure {α : Type} (a : α) : NeverThrows (pure a : M W α) := fun _ => trivial

theorem neverThrows_alloc (o : Obj) : NeverThrows (alloc o : M W Addr) := noThrow_alloc o

theorem neverThrows_modifyObj (a : Addr) (f : Obj → Obj) : NeverThrows (modifyObj a f : M W Unit) :=
  fun _ => trivial

theorem neverThrows_newCells : ∀ bs : List (Name × Binding), NeverThrows (newCells bs : M W _)
  | [] => neverThrows_pure _
  | (_, b) :: rest => by
    unfold newCells
    refine NeverThrows.bind (fun s => ?_) fun _ =>
      (neverThrows_newCells rest).bind fun _ => neverThrows_pure _
    unfold newCell
    split <;> trivial

theorem neverThrows_selfScope (env : Env) (self : Bool) (name : Name) :
    NeverThrows (selfScope env self name : M W Env) := by
  unfold selfScope
  cases self
  · exact neverThrows_pure _
  · exact (neverThrows_newCells _).bind fun _ => neverThrows_pure _

theorem neverThrows_initVar (env : Env) (x : Name) (v : Val) :
    NeverThrows (initVar env x v : M W Unit) := by
  intro s
  unfold initVar
  cases env.vars.lookup x <;> trivial

theorem neverThrows_initSelf (env : Env) (self : Bool) (name : Name) (v : Val) :
    NeverThrows (initSelf env self name v : M W Unit) := by
  unfold initSelf
  cases self
  · exact neverThrows_pure _
  · exact neverThrows_initVar _ _ _

theorem neverThrows_addPrototype (a : Addr) (kind : FuncKind) :
    NeverThrows (addPrototype a kind : M W Unit) := by
  unfold addPrototype
  exact (neverThrows_alloc _).bind fun _ => neverThrows_modifyObj _ _

theorem neverThrows_makeFunc (env : Env) (f : Func) (displayName : DisplayName) :
    NeverThrows (makeFunc env f displayName : M W Val) := by
  unfold makeFunc
  refine (neverThrows_selfScope _ _ _).bind fun _ => (neverThrows_alloc _).bind fun _ => ?_
  refine NeverThrows.bind ?_ fun _ => (neverThrows_initSelf _ _ _ _).bind fun _ => neverThrows_pure _
  split
  · exact neverThrows_addPrototype _ _
  · exact neverThrows_pure _

private theorem toBoolean_noError (v : Val) (k : ErrorKind) (msg : String) :
    toBoolean v W.hostObject ≠ .error (.error k msg) := by
  cases v <;> simp [toBoolean, inspectsHost, pure, Except.pure]
  case host name => split <;> simp [inspectsHost, pure, Except.pure]

/-- A local unary operator on the value its operand gives raises no language error. -/
private theorem localUnary_noError {op : UnOp} {operand : Expr} (h : localUnaryOperand op operand = true)
    {n : Nat} {env : Env} {s s' : State W} {v : Val} (run : evalExpr n env operand s = .ok v s')
    (st : State W) (k : ErrorKind) (msg : String) : unop st op v ≠ .error (.error k msg) := by
  rcases localUnaryOperand_ops h with rfl | rfl | rfl
  · simp [unop, pure, Except.pure]
  · simp only [unop, Functor.map, Except.map]
    cases hb : toBoolean v W.hostObject with
    | error e =>
      rcases e with ⟨k', msg'⟩ | why
      · exact (toBoolean_noError (W := W) v k' msg' hb).elim
      · simp
    | ok b => simp
  · simp only [localUnaryOperand, beq_iff_eq, Bool.or_eq_true, Bool.and_eq_true] at h
    obtain ⟨x, rfl⟩ : ∃ x, operand = .num x := by
      rcases h with (h | ⟨-, h⟩) | ⟨h, -⟩
      · cases h
      · cases operand <;> simp_all
      · cases h
    cases n with
    | zero => simp [evalExpr, outOfFuel] at run
    | succ n =>
      simp only [evalExpr] at run
      cases run
      simp [unop, toNumber, Functor.map, Except.map, pure, Except.pure]

mutual
/-- The initializer fragment: primitives, binding reads, functions, regular
expressions, literal arithmetic, padded literals, local unary operators, classes with literal
members and no static field or static `prototype`, arrays and object literals
whose data property keys are `propertyKey`s. -/
def Expr.ready : Expr → Bool
  | .undef | .null | .bool _ | .num _ | .str _ | .var _ | .host _ | .this | .func _
  | .regexp _ => true
  | e@(.binary ..) => e.literalArithmetic
  | e@(.seq ..) => e.padded
  | .unary op operand => localUnaryOperand op operand && operand.ready
  | .cls _ _ _ members => classMembersReady members
  | .arr elems => readyAll elems
  | .obj props => readyProps props
  | _ => false
def readyAll : List Expr → Bool
  | [] => true
  | e :: es => e.ready && readyAll es
def readyProps : List PropDef → Bool
  | [] => true
  | .init k v :: ps => k.propertyKey && v.ready && readyProps ps
  | .method (.str _) _ :: ps => readyProps ps
  | _ :: _ => false
/-- Members with string-literal keys and no static block, none named
`prototype` but an instance method or accessor, and static field
initializers in the fragment that read no binding. -/
def classMembersReady : List ClassMember → Bool
  | [] => true
  | .method static (.str k) _ :: ms | .getter static (.str k) _ :: ms
  | .setter static (.str k) _ :: ms =>
    (!static || k.toString? != some "prototype") && classMembersReady ms
  | .field static (.str k) init :: ms =>
    k.toString? != some "prototype" && (!static || (init.ready && init.readsNow.isEmpty)) &&
      classMembersReady ms
  | _ :: _ => false
end

theorem classMembersReady_tail {m : ClassMember} {ms : List ClassMember}
    (h : classMembersReady (m :: ms) = true) : classMembersReady ms = true := by
  cases m with
  | method static k f | getter static k f | setter static k f =>
    cases k <;> simp only [classMembersReady, Bool.false_eq_true, Bool.and_eq_true] at h
    exact h.2
  | field static k init =>
    cases k <;> simp only [classMembersReady, Bool.false_eq_true, Bool.and_eq_true] at h
    exact h.2
  | staticBlock body => simp [classMembersReady] at h

/-- Each static initializer has a key among the evaluated field keys and a
ready initializer that reads no binding. -/
theorem staticInitializers_mem {ms : List ClassMember} (h : classMembersReady ms = true) :
    ∀ (keys : List (Bool × PropertyKey)) {step : Option PropertyKey × Expr},
      step ∈ staticInitializers ms keys →
        (∃ key, step.1 = some key ∧ ∃ b, (b, key) ∈ keys) ∧ step.2.ready = true ∧
          step.2.readsNow = [] := by
  induction ms with
  | nil => intro keys step hs; simp [staticInitializers] at hs
  | cons m ms ih =>
    intro keys step hs
    have tail := ih (classMembersReady_tail h)
    cases m with
    | method static k f | getter static k f | setter static k f =>
      simp only [staticInitializers] at hs
      exact tail keys hs
    | field static k init =>
      cases keys with
      | nil =>
        simp only [staticInitializers] at hs
        exact tail [] hs
      | cons kv ks =>
        obtain ⟨b, key⟩ := kv
        simp only [staticInitializers, List.mem_append] at hs
        rcases hs with here | later
        · cases static <;> simp only [Bool.false_eq_true, ↓reduceIte, List.not_mem_nil,
            List.mem_singleton] at here
          subst here
          cases k <;> simp only [classMembersReady, Bool.false_eq_true, Bool.and_eq_true,
            Bool.not_true, Bool.false_or, List.isEmpty_iff] at h
          exact ⟨⟨key, rfl, b, List.mem_cons_self⟩, h.1.2.1, h.1.2.2⟩
        · obtain ⟨⟨key', hk, b', hb⟩, rest⟩ := tail ks later
          exact ⟨⟨key', hk, b', List.mem_cons_of_mem _ hb⟩, rest⟩
    | staticBlock body => simp [classMembersReady] at h

/-- Each name resolves to a binding outside its TDZ. -/
def Initialized (s : State W) (env : Env) (names : List Name) : Prop :=
  ∀ x ∈ names, ∃ c b v, env.vars.lookup x = some c ∧ s.cellAt c = some b ∧ b.value = some v

theorem Initialized.of_cells {s s' : State W} {env names} (h : Initialized s env names)
    (cells : ∀ c b, s.cellAt c = some b → s'.cellAt c = some b) : Initialized s' env names :=
  fun x hx =>
    let ⟨c, b, v, hl, hc, hv⟩ := h x hx
    ⟨c, b, v, hl, cells c b hc, hv⟩

theorem Initialized.sub {s : State W} {env names names'} (h : Initialized s env names)
    (sub : ∀ x ∈ names', x ∈ names) : Initialized s env names' :=
  fun x hx => h x (sub x hx)

theorem readVar_noThrow {env : Env} {x : Name} {s : State W} (h : Initialized s env [x]) :
    (readVar env x s).NoThrow := by
  obtain ⟨c, ⟨value, mutable⟩, v, hl, hc, hv⟩ := h x (by simp)
  simp only at hv
  subst hv
  unfold readVar
  simp only [hl, M.bind_apply, getState, hc]
  trivial

private theorem strictEq_noError (a b : Val) (k : ErrorKind) (msg : String) :
    strictEq a b ≠ .error (.error k msg) := by
  unfold strictEq
  split <;> simp [inspectsHost, pure, Except.pure]

private theorem sameValue_noError (a b : Val) (k : ErrorKind) (msg : String) :
    sameValue a b ≠ .error (.error k msg) := by
  unfold sameValue
  split
  · simp [pure, Except.pure]
  · exact strictEq_noError _ _ _ _

/-- The descriptor `CreateDataProperty` passes. -/
abbrev dataDesc (v : Val) : Desc :=
  { value := some v, writable := some true, enumerable := some true, configurable := some true }

private theorem differs_noError (wanted : Option Val) (have_ : Val) (k : ErrorKind) (msg : String) :
    (match wanted with
      | some v => (!·) <$> sameValue v have_
      | none => pure false : Except Abort Bool) ≠ .error (.error k msg) := by
  cases wanted with
  | none => simp [pure, Except.pure]
  | some v =>
    simp only [Functor.map, Except.map]
    cases h : sameValue v have_ with
    | error e =>
      rcases e with ⟨k', msg'⟩ | why
      · exact (sameValue_noError v have_ k' msg' h).elim
      · simp
    | ok b => simp

/-- A definition that gives a configurable property or gives up. -/
def DescResult (r : Except Abort (Option Property)) : Prop :=
  (∃ p, r = .ok (some p) ∧ p.configurable = true) ∨ ∃ why, r = .error (.unknown why)

private theorem DescResult.after {x : Except Abort Bool}
    (hx : ∀ k msg, x ≠ .error (.error k msg)) {r : Except Abort (Option Property)}
    (h : DescResult r) : DescResult (x >>= fun _ => r) := by
  rcases x with (⟨k, msg⟩ | why) | b
  · exact (hx k msg rfl).elim
  · exact Or.inr ⟨why, rfl⟩
  · exact h

private theorem DescResult.some {p : Property} (h : p.configurable = true) :
    DescResult (pure (some p)) :=
  Or.inl ⟨p, rfl, h⟩

/-- Defining a configurable property over a configurable one, or a new one,
succeeds or gives up. -/
private theorem applyDesc_configurable {cur : Option Property}
    (hc : ∀ p, cur = some p → p.configurable = true) {d : Desc}
    (hd : d.configurable = some true) : DescResult (applyDesc cur d) := by
  cases cur with
  | none =>
    refine Or.inl ⟨_, rfl, ?_⟩
    split <;> simp [Property.configurable, hd]
  | some cur =>
    have conf := hc cur rfl
    cases cur with
    | data v w e c =>
      simp only [Property.configurable] at conf
      subst conf
      unfold applyDesc
      simp only [Property.configurable, Bool.not_true, Bool.false_and, Bool.false_eq_true,
        ↓reduceIte, hd, Option.getD_some]
      split
      · exact DescResult.some (by simp [Property.configurable])
      · exact DescResult.after (differs_noError _ _) (DescResult.some (by simp [Property.configurable]))
    | accessor g st e c =>
      simp only [Property.configurable] at conf
      subst conf
      unfold applyDesc
      simp only [Property.configurable, Bool.not_true, Bool.false_and, Bool.false_eq_true,
        ↓reduceIte, hd, Option.getD_some]
      split
      · exact DescResult.some (by simp [Property.configurable])
      · exact DescResult.after (differs_noError _ _)
          (DescResult.after (differs_noError _ _) (DescResult.some (by simp [Property.configurable])))
    | named key w e c =>
      simp only [Property.configurable] at conf
      subst conf
      unfold applyDesc
      simp only [Property.configurable, Bool.not_true, Bool.false_and, Bool.false_eq_true,
        ↓reduceIte, hd, Option.getD_some]
      split
      · exact DescResult.some (by simp [Property.configurable])
      · split <;> exact DescResult.some (by simp [Property.configurable])

/-- An ordinary extensible object whose properties are all configurable,
except properties named in `K`. -/
def Open (s : State W) (a : Addr) (K : List String) : Prop :=
  ∃ o, s.objAt a = some o ∧ o.frozen = false ∧ o.array = false ∧
    ∀ q ∈ o.props, q.2.configurable = true ∨ ∃ k ∈ K, q.1 = .str k

theorem props_lookup_mem {props : List (PropertyKey × Property)} {k : PropertyKey}
    {p : Property} (h : props.lookup k = some p) : (k, p) ∈ props := by
  induction props with
  | nil => simp at h
  | cons q qs ih =>
    obtain ⟨k', p'⟩ := q
    by_cases hk : k = k'
    · subst hk
      simp only [List.lookup_cons_self, Option.some.injEq] at h
      subst h
      exact List.mem_cons_self
    · have hne : (k == k') = false := by simpa using hk
      simp only [List.lookup, hne] at h
      exact List.mem_cons_of_mem _ (ih h)

theorem mem_setOwn {props : List (PropertyKey × Property)} {k : PropertyKey}
    {p : Property} {q : PropertyKey × Property} (h : q ∈ setOwn props k p) :
    q ∈ props ∨ q.2 = p := by
  unfold setOwn at h
  split at h
  · obtain ⟨⟨k', p'⟩, hm, rfl⟩ := List.mem_map.mp h
    by_cases hk : (k' == k) = true
    · simp [hk]
    · simp [hk, hm]
  · rcases List.mem_append.mp h with h | h
    · exact Or.inl h
    · simp at h; exact Or.inr (by rw [h])

/-- Defining a configurable property other than those in `K` on an open
object does not throw, keeps it open and changes no binding or other object. -/
theorem defineOwn_open {a : Addr} {K : List String} {k : PropertyKey} {d : Desc} {s : State W}
    (h : Open s a K) (hk : ∀ k' ∈ K, k ≠ .str k') (hd : d.configurable = some true) :
    (defineOwn a k d s).NoThrow ∧
      ∀ s', defineOwn a k d s = .ok () s' →
        Open s' a K ∧ s'.cells = s.cells ∧ ∀ b, b ≠ a → s'.objAt b = s.objAt b := by
  obtain ⟨o, ho, frozen, array, conf⟩ := h
  have index : ownIndexWrite o k = some none := by simp [ownIndexWrite, array]
  have current : ∀ p, o.props.lookup k = some p → p.configurable = true := by
    intro p hp
    rcases conf (k, p) (props_lookup_mem hp) with c | ⟨k', hk', eq⟩
    · exact c
    · exact (hk k' hk' eq).elim
  have getObj_eq : (getObj a : M W Obj) s = .ok o s := by simp [getObj, ho]
  rcases applyDesc_configurable current hd with ⟨p, hp, pconf⟩ | ⟨why, hp⟩
  · have run :
        (defineOwn a k d : M W Unit) s =
          writeObj a (fun o' => { o' with props := defineOwnProps none o' k p }) s := by
      simp [defineOwn, M.bind_apply, getObj_eq, frozen, array, index, hp, lift, pure] <;> rfl
    rw [run]
    refine ⟨by unfold writeObj; split <;> trivial, fun s' hs' => ?_⟩
    replace hs' := (writeObj_ok hs').2
    refine ⟨?_, ?_, fun b hb => ?_⟩
    · refine ⟨_, modifyObj_self ho hs', by simpa using frozen, by simpa using array, fun q hq => ?_⟩
      rcases mem_setOwn (by simpa [defineOwnProps] using hq) with hq | hq
      · exact conf q hq
      · rw [hq]; exact Or.inl pconf
    · cases hs'; rfl
    · cases hs'; exact objAt_modify s a _ b hb
  · have run : (defineOwn a k d : M W Unit) s = .unknown why s := by
      simp [defineOwn, M.bind_apply, getObj_eq, frozen, array, index, hp, lift, unknown]
    rw [run]
    exact ⟨trivial, fun s' hs' => by cases hs'⟩

theorem createData_open {a : Addr} {k : PropertyKey} {v : Val} {s : State W} (h : Open s a []) :
    (createData a k v s).NoThrow ∧
      ∀ s', createData a k v s = .ok () s' → Open s' a [] ∧ s'.cells = s.cells := by
  obtain ⟨safe, after⟩ := defineOwn_open (d := dataDesc v) (k := k) h (by simp) rfl
  exact ⟨safe, fun s' hs' => ⟨(after s' hs').1, (after s' hs').2.1⟩⟩

theorem evalExpr_str_ok' {n : Nat} {env : Env} {str : JSString} {s s' : State W} {v : Val}
    (h : evalExpr n env (.str str) s = .ok v s') : v = .str str ∧ s' = s := by
  cases n with
  | zero => simp [evalExpr, outOfFuel] at h
  | succ n =>
    simp only [evalExpr] at h
    cases h
    exact ⟨rfl, rfl⟩

/-- A computation that does not throw from a state satisfying `P`, and keeps `P` when it succeeds. -/
def SafeOn {α : Type} (P : State W → Prop) (m : M W α) : Prop :=
  ∀ s, P s → (m s).NoThrow ∧ ∀ a s', m s = .ok a s' → P s'

theorem SafeOn.bind {α β : Type} {P : State W → Prop} {m : M W α} {f : α → M W β}
    (hm : SafeOn P m) (hf : ∀ a, SafeOn P (f a)) : SafeOn P (m >>= f) := by
  intro s hs
  obtain ⟨safe, keep⟩ := hm s hs
  refine ⟨noThrow_bind safe fun a s' h => (hf a s' (keep a s' h)).1, fun b s'' h => ?_⟩
  obtain ⟨a, s', h1, h2⟩ := bind_ok h
  exact (hf a s' (keep a s' h1)).2 b s'' h2

theorem safeOn_pure {α : Type} (P : State W → Prop) (a : α) : SafeOn P (pure a : M W α) :=
  fun _ hs => ⟨trivial, fun _ _ h => by cases h; exact hs⟩

/-- The class under construction: its prototype object, open, and the
constructor, open except for its non-configurable `prototype`. -/
def ClassOpen (proto c : Addr) (s : State W) : Prop :=
  proto ≠ c ∧ Open s proto [] ∧ Open s c ["prototype"]

theorem Open.of_objs {s s' : State W} {a : Addr} {K : List String} (h : Open s a K)
    (objs : ∀ b o, s.objAt b = some o → s'.objAt b = some o) : Open s' a K :=
  let ⟨o, ho, rest⟩ := h
  ⟨o, objs a o ho, rest⟩

theorem Open.of_eq {s s' : State W} {a : Addr} {K : List String} (h : Open s a K)
    (same : s'.objAt a = s.objAt a) : Open s' a K :=
  let ⟨o, ho, rest⟩ := h
  ⟨o, same.trans ho, rest⟩

theorem ClassOpen.of_objs {s s' : State W} {proto c : Addr} (h : ClassOpen proto c s)
    (objs : ∀ b o, s.objAt b = some o → s'.objAt b = some o) : ClassOpen proto c s' :=
  ⟨h.1, h.2.1.of_objs objs, h.2.2.of_objs objs⟩

theorem safeOn_makeClassMethod {proto c : Addr} (env : Env) (home : Addr) (key : PropertyKey)
    (affix : String) (f : Func) :
    SafeOn (ClassOpen proto c) (makeClassMethod env home key affix f : M W Val) := by
  intro s hs
  refine ⟨?_, fun v s' h => ?_⟩
  · cases key with
    | str => exact neverThrows_makeFunc _ f _ s
    | wellKnownSymbol => exact neverThrows_makeFunc _ f _ s
    | symbol | registeredSymbol => trivial
  · have k := makeClassMethod_keeps env home key affix f (Extends.refl s)
    rw [h] at k
    exact hs.of_objs k.objs

/-- Defining a configurable property on the prototype, or a static one other
than `prototype` on the constructor. -/
theorem safeOn_defineOwn {proto c : Addr} (static : Bool) (name : String)
    (hk : static = true → name ≠ "prototype") (d : Desc) (hd : d.configurable = some true) :
    SafeOn (ClassOpen proto c) (defineOwn (if static then c else proto) (.str name) d : M W Unit) := by
  intro s ⟨distinct, openP, openC⟩
  cases static with
  | true =>
    have away : ∀ k' ∈ ["prototype"], PropertyKey.str name ≠ .str k' := by
      simp only [List.mem_singleton, ne_eq, PropertyKey.str.injEq]
      rintro _ rfl
      exact hk rfl
    obtain ⟨safe, after⟩ := defineOwn_open openC away hd
    refine ⟨safe, fun _ s' h => ?_⟩
    obtain ⟨openC', _, others⟩ := after s' h
    exact ⟨distinct, openP.of_eq (others proto distinct), openC'⟩
  | false =>
    obtain ⟨safe, after⟩ := defineOwn_open openP (k := .str name) (by simp) hd
    refine ⟨safe, fun _ s' h => ?_⟩
    obtain ⟨openP', _, others⟩ := after s' h
    exact ⟨distinct, openP', openC.of_eq (others c (fun h => distinct h.symm))⟩

theorem toKey_str_cases (k : JSString) (s : State W) :
    (∃ why, toKey (.str k) s = .unknown why s) ∨
      ∃ name, k.toString? = some name ∧ toKey (.str k) s = .ok (.str name) s := by
  unfold toKey
  simp only [toStr, bind, Except.bind, pure, Except.pure]
  cases h : k.toString? with
  | none => exact Or.inl ⟨_, rfl⟩
  | some name => exact Or.inr ⟨name, rfl, rfl⟩

/-- A literal key evaluates to its string, then a property key, or gives up. -/
theorem safeOn_literalKey {α : Type} {P : State W → Prop} (n : Nat) (env : Env) (k : JSString)
    {g : PropertyKey → M W α} (hg : ∀ name, k.toString? = some name → SafeOn P (g (.str name))) :
    SafeOn P (do let key ← toKey (← evalExpr n env (.str k)); g key) := by
  intro s hs
  rw [M.bind_apply]
  cases n with
  | zero =>
    rw [show (evalExpr 0 env (.str k) : M W Val) s = .fuel by simp [evalExpr, outOfFuel]]
    exact ⟨trivial, fun _ _ h => by cases h⟩
  | succ n =>
    rw [show (evalExpr (n + 1) env (.str k) : M W Val) s = .ok (.str k) s by
      simp [evalExpr]; rfl]
    simp only []
    rw [M.bind_apply]
    rcases toKey_str_cases k s with ⟨why, hu⟩ | ⟨name, hn, hok⟩
    · rw [hu]; exact ⟨trivial, fun _ _ h => by cases h⟩
    · rw [hok]; exact hg name hn s hs

theorem evalMembers_noThrow (env : Env) (proto c : Addr) :
    ∀ n (ms : List ClassMember), classMembersReady ms = true →
      SafeOn (ClassOpen proto c) (evalMembers n env proto c ms : M W _)
  | 0, _, _ => by unfold evalMembers; exact fun _ _ => ⟨trivial, fun _ _ h => by cases h⟩
  | n + 1, [], _ => by unfold evalMembers; exact safeOn_pure _ _
  | n + 1, m :: ms, h => by
    unfold evalMembers
    have rest : ∀ field : Option (Bool × PropertyKey),
        SafeOn (ClassOpen proto c)
          ((evalMembers n env proto c ms : M W _) >>= fun tail => pure (field.toList ++ tail)) := by
      intro field
      exact (evalMembers_noThrow env proto c n ms (classMembersReady_tail h)).bind fun _ =>
        safeOn_pure _ _
    cases m with
    | method static k f | getter static k f | setter static k f =>
      cases k <;> simp only [classMembersReady, Bool.false_eq_true, Bool.and_eq_true,
        Bool.or_eq_true, Bool.not_eq_true', bne_iff_ne, ne_eq] at h
      rename_i key
      refine safeOn_literalKey n env key fun name hname => ?_
      have hk : static = true → name ≠ "prototype" := by
        intro hs heq
        rcases h.1 with hst | hn
        · rw [hs] at hst; cases hst
        · exact hn (by rw [hname, heq])
      exact (safeOn_makeClassMethod _ _ _ _ _).bind fun v =>
        (safeOn_defineOwn static name hk _ rfl).bind fun _ =>
          (safeOn_pure _ _).bind fun field => rest field
    | field static k init =>
      cases k <;> simp only [classMembersReady, Bool.false_eq_true] at h
      rename_i key
      exact safeOn_literalKey n env key fun name _ =>
        (safeOn_pure _ _).bind fun field => rest field
    | staticBlock body => simp [classMembersReady] at h

/-- No field key that member definition produces is `prototype`. -/
theorem evalMembers_keys (env : Env) (proto c : Addr) :
    ∀ n (ms : List ClassMember) (s s' : State W) (keys : List (Bool × PropertyKey)),
      classMembersReady ms = true → evalMembers n env proto c ms s = .ok keys s' →
        ∀ kv ∈ keys, ∀ k' ∈ ["prototype"], kv.2 ≠ .str k'
  | 0, _, _, _, _, _, run => by simp [evalMembers, outOfFuel] at run
  | n + 1, [], _, _, _, _, run => by
    simp only [evalMembers, pure] at run
    cases run
    simp
  | n + 1, m :: ms, s, s', keys, h, run => by
    have tailOk := classMembersReady_tail h
    unfold evalMembers at run
    have rest : ∀ (field : Option (Bool × PropertyKey)) (s1 : State W),
        (((evalMembers n env proto c ms : M W _) >>= fun tail => pure (field.toList ++ tail)) s1 =
          .ok keys s') →
          (∀ kv ∈ field.toList, ∀ k' ∈ ["prototype"], kv.2 ≠ .str k') →
            ∀ kv ∈ keys, ∀ k' ∈ ["prototype"], kv.2 ≠ .str k' := by
      intro field s1 hrun hfield kv hkv
      obtain ⟨tail, s2, htail, hpure⟩ := bind_ok hrun
      change Res.ok (field.toList ++ tail) s2 = Res.ok keys s' at hpure
      injection hpure with hk _
      subst hk
      rcases List.mem_append.mp hkv with here | later
      · exact hfield kv here
      · exact evalMembers_keys env proto c n ms _ _ tail tailOk htail kv later
    cases m with
    | method static k f | getter static k f | setter static k f =>
      obtain ⟨_, s1, _, run⟩ := bind_ok run
      obtain ⟨_, s2, _, run⟩ := bind_ok run
      obtain ⟨_, s3, _, run⟩ := bind_ok run
      obtain ⟨_, s4, _, run⟩ := bind_ok run
      obtain ⟨field, s5, hfield, run⟩ := bind_ok run
      change Res.ok none s4 = Res.ok field s5 at hfield
      injection hfield with hf hs
      subst hf hs
      exact rest none s4 run (by simp)
    | field static k init =>
      cases k <;> simp only [classMembersReady, Bool.false_eq_true, Bool.and_eq_true,
        bne_iff_ne, ne_eq] at h
      rename_i key
      obtain ⟨kv0, s1, h1, run1⟩ := bind_ok run
      obtain ⟨name, s2, h2, run2⟩ := bind_ok run1
      obtain ⟨field, s3, hfield, run3⟩ := bind_ok run2
      obtain ⟨rfl, rfl⟩ := evalExpr_str_ok' h1
      change Res.ok (some (static, name)) s2 = Res.ok field s3 at hfield
      injection hfield with hf hs
      subst hf hs
      refine rest _ s2 run3 ?_
      rcases toKey_str_cases key s1 with ⟨why, hu⟩ | ⟨name', hn, hok⟩
      · rw [hu] at h2; cases h2
      · rw [hok] at h2
        cases h2
        intro kv hkv k' hk' heq
        simp only [Option.toList_some, List.mem_singleton] at hkv
        simp only [List.mem_singleton] at hk'
        subst hkv hk'
        simp only [PropertyKey.str.injEq] at heq
        exact h.1.1 (by rw [hn, heq])
    | staticBlock body => simp [classMembersReady] at h

theorem initSelf_objAt {env : Env} {self : Bool} {name : Name} {v : Val} {s t : State W}
    (h : initSelf env self name v s = .ok () t) : ∀ a, t.objAt a = s.objAt a := by
  intro a
  unfold initSelf at h
  cases self with
  | false => cases h; rfl
  | true =>
    unfold initVar at h
    cases hl : env.vars.lookup name with
    | none => simp [hl, unknown] at h
    | some c =>
      simp only [hl] at h
      cases h
      rfl

/-- Static fields, each defined on the open constructor under a key other
than `prototype`, by an initializer that does not throw and keeps every
existing object. -/
theorem staticInitializers_noThrow {eval : Expr → M W Val} {c : Addr}
    (heval : ∀ init (s : State W), init.ready = true → init.allocOnly = true →
      init.readsNow = [] → (eval init s).NoThrow ∧ ∀ v s', eval init s = .ok v s' → Extends s s') :
    ∀ (steps : List (Option PropertyKey × Expr)) (s : State W),
      (∀ step ∈ steps, (∃ key, step.1 = some key ∧ ∀ k' ∈ ["prototype"], key ≠ .str k') ∧
        step.2.ready = true ∧ step.2.allocOnly = true ∧ step.2.readsNow = []) →
      Open s c ["prototype"] → (evalStaticInitializers eval c steps s).NoThrow
  | [], s, _, _ => by unfold evalStaticInitializers; trivial
  | (key?, init) :: rest, s, ok, opened => by
    obtain ⟨⟨key, hkey, away⟩, ready, alloc, reads⟩ := ok _ List.mem_cons_self
    simp only at hkey
    subst hkey
    unfold evalStaticInitializers
    obtain ⟨safe, keeps⟩ := heval init s ready alloc reads
    refine noThrow_bind safe fun v s1 h1 => ?_
    have opened1 := opened.of_objs (keeps v s1 h1).objs
    obtain ⟨safe2, after⟩ := defineOwn_open (d := dataDesc v) opened1 away rfl
    refine noThrow_bind safe2 fun _ s2 h2 => ?_
    exact staticInitializers_noThrow heval rest s2 (fun step hs => ok step (List.mem_cons_of_mem _ hs))
      (after s2 h2).1

theorem evalExpr_str_ok {n : Nat} {env : Env} {str : JSString} {s s' : State W} {v : Val}
    (h : evalExpr n env (.str str) s = .ok v s') : v = .str str ∧ s' = s := by
  cases n with
  | zero => simp [evalExpr, outOfFuel] at h
  | succ n =>
    simp only [evalExpr] at h
    cases h
    exact ⟨rfl, rfl⟩

theorem toKey_str_noThrow (str : JSString) (s : State W) : (toKey (.str str) s).NoThrow := by
  unfold toKey
  apply noThrow_lift
  intro k msg
  simp only [toStr, bind, Except.bind, pure, Except.pure]
  split <;> simp

/-- `ToPropertyKey` raises no language error in the model: it converts a
primitive and gives up on an object or host value. -/
theorem toKey_noThrow (v : Val) (s : State W) : (toKey v s).NoThrow := by
  unfold toKey
  apply noThrow_lift
  intro k msg
  cases v <;> simp [toStr, bind, Except.bind, pure, Except.pure, needsPrimitive, inspectsHost] <;>
    split <;> simp

/-- The fragment does not throw from a state where its reads are initialized. -/
theorem ready_noThrow (n : Nat) :
    (∀ env e (s : State W),
        e.ready = true → e.allocOnly = true → Initialized s env e.readsNow →
          (evalExpr n env e s).NoThrow) ∧
      (∀ env es (s : State W),
        readyAll es = true → allocOnlyAll es = true → Initialized s env (readsNowAll es) →
          (evalArgs n env es s).NoThrow) ∧
      (∀ env a ps (s : State W),
        readyProps ps = true → allocOnlyProps ps = true →
          Initialized s env (readsNowProps ps) → Open s a [] →
          (evalProps n env a ps s).NoThrow) := by
  induction n with
  | zero =>
    refine ⟨fun _ _ _ _ _ _ => ?_, fun _ _ _ _ _ _ => ?_, fun _ _ _ _ _ _ _ _ => ?_⟩
    all_goals first | unfold evalExpr | unfold evalArgs | unfold evalProps
    all_goals trivial
  | succ n ih =>
    obtain ⟨ihE, ihA, ihP⟩ := ih
    refine ⟨fun env e s hr he hi => ?_, fun env es s hr he hi => ?_,
      fun env a ps s hr he hi ho => ?_⟩
    · cases e <;> simp only [Expr.ready, Bool.false_eq_true] at hr
      all_goals unfold evalExpr
      case undef | null | bool | num | str | host | this => trivial
      case func f => exact neverThrows_makeFunc env f _ s
      case regexp data =>
        exact noThrow_bind (noThrow_alloc _ s) fun _ _ _ => noThrow_pure _ _
      case binary op a b =>
        change (evalExpr (n + 1) env (.binary op a b) s).NoThrow
        rcases evalExpr_literalArithmetic (W := W) (n + 1) env _ hr with hf | ⟨x, hx⟩
        · rw [hf]; trivial
        · rw [hx]; trivial
      case seq a b =>
        change (evalExpr (n + 1) env (.seq a b) s).NoThrow
        rcases evalExpr_padded (W := W) (n + 1) env _ hr with ⟨_, hf⟩ | ⟨_, hv⟩
        · rw [hf]; trivial
        · rw [hv]; trivial
      case unary op operand =>
        simp only [Bool.and_eq_true] at hr
        simp only [Expr.allocOnly, Bool.and_eq_true] at he
        change (evalExpr (n + 1) env (.unary op operand) s).NoThrow
        rw [evalExpr_localUnary hr.1]
        refine noThrow_bind (ihE env operand s hr.2 he.2 (by simpa [Expr.readsNow] using hi))
          fun v s1 h1 => noThrow_lift (localUnary_noError hr.1 h1 _) s1
      case var x => exact readVar_noThrow (hi.sub fun _ h => by simpa [Expr.readsNow] using h)
      case cls name self ctor members =>
        refine noThrow_bind (neverThrows_selfScope env self name.spelling s) fun env1 s1 _ => ?_
        refine noThrow_bind (noThrow_alloc _ s1) fun proto s2 h2 => ?_
        refine noThrow_bind (noThrow_alloc _ s2) fun c s3 h3 => ?_
        have protoAt := alloc_objAt h2
        have cAt := alloc_objAt h3
        have distinct : proto ≠ c := by
          rintro rfl
          rw [(alloc_ok h3).1] at protoAt
          cases protoAt
        refine noThrow_bind (neverThrows_modifyObj _ _ s3) fun _ s4 h4 => ?_
        have opened : ClassOpen proto c s4 := by
          have hc4 : s4.objAt c = s3.objAt c := by
            cases h4; exact objAt_modify s3 proto _ c (fun h => distinct h.symm)
          rw [cAt] at hc4
          exact ⟨distinct,
            ⟨_, modifyObj_self ((alloc_ok h3).2.objs _ _ protoAt) h4, rfl, rfl,
              by simp [Property.configurable]⟩,
            ⟨_, hc4, rfl, rfl, by cases name <;> simp [Property.configurable, DisplayName.property]⟩⟩
        obtain ⟨membersSafe, membersKeep⟩ := evalMembers_noThrow env1 proto c n members hr s4 opened
        refine noThrow_bind membersSafe fun keys s5 h5 => ?_
        have keysOk := evalMembers_keys env1 proto c n members s4 s5 keys hr h5
        obtain ⟨-, -, o, ho, frozen, array, conf⟩ := membersKeep keys s5 h5
        refine noThrow_bind (neverThrows_modifyObj _ _ s5) fun _ s6 h6 => ?_
        have opened6 : Open s6 c ["prototype"] := ⟨_, modifyObj_self ho h6, frozen, array, conf⟩
        refine noThrow_bind (neverThrows_initSelf _ _ _ _ s6) fun _ s7 h7 => ?_
        have opened7 : Open s7 c ["prototype"] := opened6.of_eq (initSelf_objAt h7 c)
        refine noThrow_bind ?_ fun _ _ _ => noThrow_pure _ _
        have classAlloc : allocOnlyClassMembers members = true := by
          simpa [Expr.allocOnly] using he
        refine staticInitializers_noThrow ?_ _ s7 ?_ opened7
        · intro init st ready alloc reads
          refine ⟨ihE { env1 with this := .obj c, home := some c } init st ready alloc
            (by simp [reads, Initialized]), fun v s' hv => ?_⟩
          have k := (allocOnly_keeps n).1 { env1 with this := .obj c, home := some c } init st st
            alloc (Extends.refl st)
          rw [hv] at k
          exact k
        · intro step hs
          obtain ⟨⟨key, hk, b, hb⟩, ready, reads⟩ := staticInitializers_mem hr keys hs
          exact ⟨⟨key, hk, keysOk (b, key) hb⟩, ready,
            (staticInitializers_allocOnly classAlloc keys hs).1, reads⟩
      case arr elems =>
        refine noThrow_bind (ihA env elems s hr he (by simpa [Expr.readsNow] using hi))
          fun vs s1 _ => ?_
        exact noThrow_bind (noThrow_alloc _ s1) fun _ _ _ => noThrow_pure _ _
      case obj props =>
        refine noThrow_bind (noThrow_alloc _ s) fun a s1 h1 => ?_
        have opened : Open s1 a [] := ⟨_, alloc_objAt h1, rfl, rfl, by simp⟩
        refine
          noThrow_bind
            (ihP env a props s1 hr he
              ((by simpa [Expr.readsNow] using hi : Initialized s env _).of_cells
                (alloc_ok h1).2.cells)
              opened)
            fun _ _ _ => noThrow_pure _ _
    · cases es with
      | nil => unfold evalArgs; trivial
      | cons e es =>
        simp only [readyAll, allocOnlyAll, Bool.and_eq_true] at hr he
        simp only [evalArgs, Expr.argument_of_allocOnly he.1, Bool.false_eq_true, ↓reduceIte]
        refine
          noThrow_bind (ihE env e s hr.1 he.1 (hi.sub fun z hz => by simp [readsNowAll, hz]))
            fun v s1 h1 => ?_
        have keep : Extends s s1 := by
          have k := (allocOnly_keeps n).1 env e s s he.1 (Extends.refl s)
          rw [h1] at k
          exact k
        refine noThrow_bind (noThrow_pure _ s1) fun _ s2 h2 => ?_
        cases h2
        refine
          noThrow_bind
            (ihA env es s1 hr.2 he.2
              ((hi.sub fun z hz => by simp [readsNowAll, hz]).of_cells keep.cells))
            fun _ _ _ => noThrow_pure _ _
    · cases ps with
      | nil => unfold evalProps; trivial
      | cons p ps =>
        cases p with
        | init k v =>
          simp only [readyProps, Bool.and_eq_true] at hr
          simp only [allocOnlyProps, Bool.and_eq_true] at he
          have keyAlloc := Expr.allocOnly_of_propertyKey he.1.1
          have keyReady : k.ready = true := by
            cases k <;> simp_all [Expr.propertyKey, Expr.ready]
          unfold evalProps
          refine noThrow_bind (ihE env k s keyReady keyAlloc
            (hi.sub fun z hz => by simp [readsNowProps, hz])) fun kv s1 h1 => ?_
          have keep1 : Extends s s1 := by
            have k1 := (allocOnly_keeps n).1 env k s s keyAlloc (Extends.refl s)
            rw [h1] at k1
            exact k1
          refine noThrow_bind (toKey_noThrow kv s1) fun name s2 h2 => ?_
          have s2eq : s2 = s1 := by
            unfold toKey at h2
            exact lift_ok_state h2
          subst s2eq
          have hiv : Initialized s2 env v.readsNow :=
            (hi.sub fun z hz => by simp [readsNowProps, hz]).of_cells keep1.cells
          have hips : Initialized s2 env (readsNowProps ps) :=
            (hi.sub fun z hz => by simp [readsNowProps, hz]).of_cells keep1.cells
          refine noThrow_bind (ihE env v s2 hr.1.2 he.1.2 hiv) fun vv s3 h3 => ?_
          have keep : Extends s2 s3 := by
            have k := (allocOnly_keeps n).1 env v s2 s2 he.1.2 (Extends.refl s2)
            rw [h3] at k
            exact k
          obtain ⟨o, hobj, frozen, array, conf⟩ := ho
          have opened : Open s3 a [] :=
            ⟨o, keep.objs a o (keep1.objs a o hobj), frozen, array, conf⟩
          obtain ⟨safe, after⟩ := createData_open (k := name) (v := vv) opened
          refine noThrow_bind safe fun _ s4 h4 => ?_
          obtain ⟨opened4, cells4⟩ := after s4 h4
          exact
            ihP env a ps s4 hr.2 he.2
              ((hips.of_cells keep.cells).of_cells
                fun c b hc => by rw [State.cellAt, cells4]; exact hc)
              opened4
        | method k f =>
          cases k <;> simp only [readyProps, Bool.false_eq_true] at hr
          rename_i key
          simp only [allocOnlyProps] at he
          unfold evalProps
          refine noThrow_bind (ihE env (.str key) s rfl rfl (by simp [Expr.readsNow, Initialized]))
            fun kv s1 h1 => ?_
          obtain ⟨rfl, rfl⟩ := evalExpr_str_ok h1
          refine noThrow_bind (toKey_str_noThrow key s1) fun name s2 h2 => ?_
          have s2eq : s2 = s1 := by
            unfold toKey at h2
            exact lift_ok_state h2
          subst s2eq
          have hips : Initialized s2 env (readsNowProps ps) := by simpa [readsNowProps] using hi
          have made : (makeClassMethod env a name "" f s2).NoThrow := by
            cases name with
            | str => exact neverThrows_makeFunc _ f _ s2
            | wellKnownSymbol => exact neverThrows_makeFunc _ f _ s2
            | symbol | registeredSymbol => trivial
          refine noThrow_bind made fun vv s3 h3 => ?_
          have keep : Extends s2 s3 := by
            have k := makeClassMethod_keeps env a name "" f (Extends.refl s2)
            rw [h3] at k
            exact k
          obtain ⟨o, hobj, frozen, array, conf⟩ := ho
          have opened : Open s3 a [] := ⟨o, keep.objs a o hobj, frozen, array, conf⟩
          obtain ⟨safe, after⟩ := createData_open (k := name) (v := vv) opened
          refine noThrow_bind safe fun _ s4 h4 => ?_
          obtain ⟨opened4, cells4⟩ := after s4 h4
          exact
            ihP env a ps s4 hr he
              ((hips.of_cells keep.cells).of_cells
                fun c b hc => by rw [State.cellAt, cells4]; exact hc)
              opened4
        | getter _ _ => simp [readyProps] at hr
        | setter _ _ => simp [readyProps] at hr
        | proto _ => simp [readyProps] at hr
        | spread _ => simp [readyProps] at hr

/-- A lexical declaration of a ready initializer does not throw once its reads are initialized. -/
theorem decl_noThrow {kind : DeclKind} {x : Name} {e : Expr} (hk : kind ≠ .var)
    (hr : e.ready = true) (ha : e.allocOnly = true) (n : Nat) (env : Env) (s : State W)
    (hi : Initialized s env e.readsNow) : (execStmt n env (.decl kind x e) s).NoThrow := by
  cases n with
  | zero => unfold execStmt; trivial
  | succ n =>
    cases kind
    case var => exact (hk rfl).elim
    all_goals
      unfold execStmt
      refine noThrow_bind ((ready_noThrow n).1 env e s hr ha hi) fun v s1 _ => ?_
      refine noThrow_bind ?_ fun _ _ _ => noThrow_pure _ _
      unfold initVar
      cases List.lookup x env.vars <;> trivial

theorem runUnit_noThrow {n id : Nat} {env : Env} {st : Stmt} {s : State W}
    (h : (execStmt n env st { s with region := id + 1 } : Res W Flow).NoThrow) :
    (runUnit n env id st s).NoThrow := by
  simp only [runUnit, inRegion_result]
  cases hm : (execStmt n env st { s with region := id + 1 } : Res W Flow) <;>
    simp only [hm, Res.NoThrow] at h ⊢

theorem setCell_self {s t : State W} {c : Addr} {b : Binding} {v : Val}
    (hc : s.cellAt c = some b) (h : setCell c v s = .ok () t) :
    t.cellAt c = some { b with value := some v } := by
  cases h
  unfold State.cellAt at hc ⊢
  simp only [Array.getElem?_modify, ↓reduceIte]
  cases hh : s.cells[c.region]? with
  | none => simp [hh] at hc
  | some bs =>
    have hi : bs[c.index]? = some b := by simpa [hh] using hc
    simp [Array.getElem?_modify, hi]

/-- A completed lexical declaration with an allocation-only initializer leaves
its existing binding initialized. -/
theorem decl_initializes {kind : DeclKind} {x : Name} {e : Expr} {c : Addr} {b : Binding}
    (hk : kind ≠ .var) (ha : e.allocOnly = true) {n : Nat} {env : Env} {s t : State W}
    {f : Flow} (hl : env.vars.lookup x = some c) (hc : s.cellAt c = some b)
    (run : execStmt n env (.decl kind x e) s = .ok f t) :
    ∃ b' v, t.cellAt c = some b' ∧ b'.value = some v := by
  cases n with
  | zero => simp [execStmt, outOfFuel] at run
  | succ n =>
    cases kind
    case var => exact (hk rfl).elim
    all_goals
      unfold execStmt at run
      obtain ⟨v, s1, h1, rest⟩ := bind_ok run
      have keep : Extends s s1 := by
        have k := (allocOnly_keeps n).1 env e s s ha (Extends.refl s)
        rw [h1] at k
        exact k
      obtain ⟨_, s2, h2, rest⟩ := bind_ok rest
      cases rest
      unfold initVar at h2
      rw [hl] at h2
      exact ⟨_, v, setCell_self (keep.cells c b hc) h2, rfl⟩

/-- A `var` write to an initialized mutable binding does not throw. -/
theorem writeVar_noThrow {env : Env} {x : Name} {a : Addr} {s : State W} {v : Val}
    (hl : env.vars.lookup x = some a) (hc : ∃ old, s.cellAt a = some { value := some old, mutable := true }) :
    (writeVar env x v s).NoThrow := by
  obtain ⟨old, hc⟩ := hc
  unfold writeVar
  simp only [hl, M.bind_apply, getState, hc]
  trivial

/-- A `var` declaration of a ready initializer does not throw once its reads
are initialized and its own binding is initialized and mutable. -/
theorem varDecl_noThrow {x : Name} {e : Expr} {a : Addr} (hr : e.ready = true)
    (ha : e.allocOnly = true) (n : Nat) (env : Env) (s : State W)
    (hi : Initialized s env e.readsNow) (hl : env.vars.lookup x = some a)
    (hc : ∃ old, s.cellAt a = some { value := some old, mutable := true }) :
    (execStmt n env (.decl .var x e) s).NoThrow := by
  cases n with
  | zero => unfold execStmt; trivial
  | succ n =>
    unfold execStmt
    refine noThrow_bind ((ready_noThrow n).1 env e s hr ha hi) fun v s1 h1 => ?_
    have keep : Extends s s1 := by
      have k := (allocOnly_keeps n).1 env e s s ha (Extends.refl s)
      rw [h1] at k
      exact k
    obtain ⟨old, hc⟩ := hc
    exact noThrow_bind (writeVar_noThrow hl ⟨old, keep.cells _ _ hc⟩) fun _ _ _ => noThrow_pure _ _

end CoreJS
