import EsmSplit.CoreJS.QuietAhead

/-! A moved unit must complete normally where it now runs, not merely avoid a
throw: otherwise a crossed unit's exception would be lost. Completion rules
out the model's `unknown` and, above a syntactic fuel bound, running out of
fuel. Its premises are that the running region's rows exist and that the
bindings the unit reads are initialized. -/

namespace CoreJS

variable {W : World}

/-- The rows of the running region exist, so allocation succeeds. The region is not 0,
which holds the intrinsics a world may seal (`World.sealed`), so writes to objects
allocated here complete. -/
def Sized (s : State W) : Prop :=
  (s.heap[s.region]?).isSome ∧ (s.cells[s.region]?).isSome ∧ s.region ≠ 0

/-- From states satisfying `P`, `m` completes normally with a result satisfying
`Q` and keeps `P`. -/
def TotalR {α : Type} (P : State W → Prop) (Q : α → Prop) (m : M W α) : Prop :=
  ∀ s, P s → ∃ a t, m s = .ok a t ∧ P t ∧ Q a

abbrev Total {α : Type} (P : State W → Prop) (m : M W α) : Prop :=
  TotalR P (fun _ => True) m

theorem TotalR.bind {α β : Type} {P : State W → Prop} {Q : α → Prop} {R : β → Prop}
    {m : M W α} {f : α → M W β} (hm : TotalR P Q m) (hf : ∀ a, Q a → TotalR P R (f a)) :
    TotalR P R (m >>= f) := by
  intro s hs
  obtain ⟨a, t, run, ht, ha⟩ := hm s hs
  obtain ⟨b, u, run', hu, hb⟩ := hf a ha t ht
  exact ⟨b, u, by rw [M.bind_apply, run]; exact run', hu, hb⟩

theorem TotalR.weaken {α : Type} {P : State W → Prop} {Q R : α → Prop} {m : M W α}
    (h : TotalR P Q m) (imp : ∀ a, Q a → R a) : TotalR P R m := by
  intro s hs
  obtain ⟨a, t, run, ht, ha⟩ := h s hs
  exact ⟨a, t, run, ht, imp a ha⟩

theorem totalR_pure {α : Type} (P : State W → Prop) {Q : α → Prop} (a : α) (ha : Q a) :
    TotalR P Q (pure a : M W α) :=
  fun s hs => ⟨a, s, rfl, hs, ha⟩

theorem total_pure {α : Type} (P : State W → Prop) (a : α) : Total P (pure a : M W α) :=
  totalR_pure P a trivial

private theorem isSome_set! {α : Type} (xs : Array (Array α)) (i j : Nat) (v : Array α)
    (h : (xs[j]?).isSome) : ((xs.set! i v)[j]?).isSome := by
  have hj : j < xs.size := by
    obtain ⟨x, hx⟩ := Option.isSome_iff_exists.mp h
    exact (Array.getElem?_eq_some_iff.mp hx).1
  rw [Array.getElem?_eq_getElem (by simpa [Array.set!, Array.size_setIfInBounds] using hj)]
  rfl

private theorem isSome_modify {α : Type} (xs : Array (Array α)) (i j : Nat) (f : Array α → Array α)
    (h : (xs[j]?).isSome) : ((xs.modify i f)[j]?).isSome := by
  have hj : j < xs.size := by
    obtain ⟨x, hx⟩ := Option.isSome_iff_exists.mp h
    exact (Array.getElem?_eq_some_iff.mp hx).1
  rw [Array.getElem?_eq_getElem (by simpa [Array.size_modify] using hj)]
  rfl

theorem total_alloc (o : Obj) : Total (Sized (W := W)) (alloc o) := by
  intro s ⟨heap, cells, region⟩
  obtain ⟨objs, hobjs⟩ := Option.isSome_iff_exists.mp heap
  refine ⟨⟨s.region, objs.size⟩, { s with heap := s.heap.set! s.region (objs.push o) },
    by simp [alloc, hobjs], ⟨?_, cells, region⟩, trivial⟩
  exact isSome_set! s.heap s.region s.region _ heap

theorem total_newCell (b : Binding) : Total (Sized (W := W)) (newCell b) := by
  intro s ⟨heap, cells, region⟩
  obtain ⟨bs, hbs⟩ := Option.isSome_iff_exists.mp cells
  refine ⟨⟨s.region, bs.size⟩, { s with cells := s.cells.set! s.region (bs.push b) },
    by simp [newCell, hbs], ⟨heap, ?_, region⟩, trivial⟩
  exact isSome_set! s.cells s.region s.region _ cells

theorem total_newCells : ∀ bs : List (Name × Binding), Total (Sized (W := W)) (newCells bs)
  | [] => total_pure _ _
  | (_, b) :: rest => by
    unfold newCells
    exact (total_newCell b).bind fun _ _ => (total_newCells rest).bind fun _ _ => total_pure _ _

theorem total_modifyObj (a : Addr) (f : Obj → Obj) : Total (Sized (W := W)) (modifyObj a f) := by
  intro s ⟨heap, cells, region⟩
  exact ⟨(), _, rfl, ⟨isSome_modify s.heap a.region s.region _ heap, cells, region⟩, trivial⟩

theorem total_setCell (a : Addr) (v : Val) : Total (Sized (W := W)) (setCell a v) := by
  intro s ⟨heap, cells, region⟩
  exact ⟨(), _, rfl, ⟨heap, isSome_modify s.cells a.region s.region _ cells, region⟩, trivial⟩

theorem total_selfScope (env : Env) (self : Bool) (name : Name) :
    TotalR (Sized (W := W)) (fun env' => self = true → (env'.vars.lookup name).isSome)
      (selfScope env self name) := by
  intro s hs
  obtain ⟨env', t, run, ht, _⟩ :
      ∃ env' t, selfScope env self name s = .ok env' t ∧ Sized t ∧ True := by
    unfold selfScope
    cases self
    · exact ⟨env, s, rfl, hs, trivial⟩
    · exact ((total_newCells _).bind fun _ _ => total_pure _ _) s hs
  refine ⟨env', t, run, ht, fun hself => ?_⟩
  subst hself
  obtain ⟨c, hc, _⟩ := selfScope_lookup run
  simp [hc]

theorem total_addPrototype (a : Addr) (kind : FuncKind) :
    Total (Sized (W := W)) (addPrototype a kind) := by
  unfold addPrototype
  exact (total_alloc _).bind fun _ _ => total_modifyObj _ _

/-- The binding a statement initializes must exist in its scope. -/
theorem total_initVar {env : Env} {x : Name} (found : (env.vars.lookup x).isSome) (v : Val) :
    Total (Sized (W := W)) (initVar env x v) := by
  obtain ⟨c, hc⟩ := Option.isSome_iff_exists.mp found
  unfold initVar
  rw [hc]
  exact total_setCell c v

/-- A literal arithmetic tree gives a Number once the bound covers its depth. -/
def Expr.arithDepth : Expr → Nat
  | .binary _ a b => max a.arithDepth b.arithDepth + 1
  | _ => 1

theorem Expr.arithDepth_pos (e : Expr) : 1 ≤ e.arithDepth := by
  cases e <;> simp [Expr.arithDepth]

theorem evalExpr_literalArithmetic_ok (env : Env) (fuel : Nat) :
    ∀ (e : Expr), e.literalArithmetic = true → e.arithDepth ≤ fuel →
      ∃ x : Float, evalExpr (W := W) fuel env e = pure (.num x) := by
  induction fuel with
  | zero => intro e _ hd; have := e.arithDepth_pos; omega
  | succ n ih =>
    intro e h hd
    cases e <;> simp only [Expr.literalArithmetic, Bool.false_eq_true, Bool.and_eq_true] at h
    case num x => exact ⟨x, rfl⟩
    case binary op a b =>
      obtain ⟨⟨hop, ha⟩, hb⟩ := h
      simp only [Expr.arithDepth, Nat.add_le_add_iff_right, Nat.max_le] at hd
      obtain ⟨x, hx⟩ := ih a ha hd.1
      obtain ⟨y, hy⟩ := ih b hb hd.2
      rw [evalExpr, hx, hy]
      cases op <;> simp only [BinOp.numberArithmetic, Bool.false_eq_true] at hop <;>
        exact ⟨_, rfl⟩

theorem total_initSelf {env : Env} {self : Bool} {name : Name}
    (found : self = true → (env.vars.lookup name).isSome) (v : Val) :
    Total (Sized (W := W)) (initSelf env self name v) := by
  unfold initSelf
  cases self
  · exact total_pure _ _
  · exact total_initVar (found rfl) v

/-- A function expression completes with a fresh function object. -/
theorem total_makeFunc (env : Env) (f : Func) (displayName : DisplayName) :
    TotalR (Sized (W := W)) (fun v => ∃ a, v = .obj a) (makeFunc env f displayName) := by
  unfold makeFunc
  refine (total_selfScope env f.self f.name).bind fun env1 found => ?_
  refine (total_alloc _).bind fun a _ => ?_
  refine TotalR.bind (Q := fun _ => True) ?_ fun _ _ =>
    (total_initSelf found _).bind fun _ _ => totalR_pure _ _ ⟨a, rfl⟩
  split
  · exact total_addPrototype _ _
  · exact total_pure _ _

/-- A value `SameValue` can compare without inspecting the host. -/
def Val.plain : Val → Bool
  | .host _ | .error .. => false
  | _ => true

def Property.plain : Property → Bool
  | .data v .. => v.plain
  | .accessor g st .. => g.plain && st.plain
  | .named .. => true

def Desc.plain (d : Desc) : Bool :=
  d.value.all Val.plain && d.get.all Val.plain && d.set.all Val.plain

theorem sameValue_ok {a b : Val} (ha : a.plain = true) (hb : b.plain = true) :
    ∃ r, sameValue a b = .ok r := by
  cases a <;> cases b <;> simp_all [Val.plain, sameValue, strictEq, pure, Except.pure]

private theorem differs_ok {wanted : Option Val} {have_ : Val} (hw : wanted.all Val.plain = true)
    (hh : have_.plain = true) :
    ∃ b, (match wanted with
      | some v => (!·) <$> sameValue v have_
      | none => pure false : Except Abort Bool) = .ok b := by
  cases wanted with
  | none => exact ⟨false, rfl⟩
  | some v =>
    simp only [Option.all_some] at hw
    obtain ⟨r, hr⟩ := sameValue_ok hw hh
    exact ⟨!r, by simp [hr, Functor.map, Except.map]⟩

/-- A definition that gives a configurable, plain property. -/
def DescOk (r : Except Abort (Option Property)) : Prop :=
  ∃ p, r = .ok (some p) ∧ p.configurable = true ∧ p.plain = true

private theorem DescOk.after {x : Except Abort Bool} (hx : ∃ b, x = .ok b)
    {r : Except Abort (Option Property)} (h : DescOk r) : DescOk (x >>= fun _ => r) := by
  obtain ⟨b, rfl⟩ := hx
  exact h

private theorem DescOk.some {p : Property} (h : p.configurable = true) (hp : p.plain = true) :
    DescOk (pure (some p)) :=
  ⟨p, rfl, h, hp⟩

private theorem getD_plain {o : Option Val} {d : Val} (ho : o.all Val.plain = true)
    (hd : d.plain = true) : (o.getD d).plain = true := by
  cases o <;> simp_all

/-- Over a configurable plain property, or none, a plain configurable
descriptor gives a configurable plain property. -/
theorem applyDesc_ok {cur : Option Property}
    (hc : ∀ p, cur = some p → p.configurable = true ∧ p.plain = true) {d : Desc}
    (hd : d.configurable = some true) (hplain : d.plain = true) : DescOk (applyDesc cur d) := by
  simp only [Desc.plain, Bool.and_eq_true] at hplain
  obtain ⟨⟨hv, hg⟩, hs⟩ := hplain
  have undef : Val.undef.plain = true := rfl
  cases cur with
  | none =>
    refine ⟨_, rfl, ?_, ?_⟩
    · split <;> simp [Property.configurable, hd]
    · split <;> simp [Property.plain, getD_plain hv undef, getD_plain hg undef, getD_plain hs undef]
  | some cur =>
    obtain ⟨conf, pl⟩ := hc cur rfl
    cases cur with
    | data v w e c =>
      simp only [Property.configurable] at conf
      simp only [Property.plain] at pl
      subst conf
      unfold applyDesc
      simp only [Property.configurable, Bool.not_true, Bool.false_and, Bool.false_eq_true,
        ↓reduceIte, hd, Option.getD_some]
      split
      · exact DescOk.some (by simp [Property.configurable])
          (by simp [Property.plain, getD_plain hg undef, getD_plain hs undef])
      · exact DescOk.after (differs_ok hv pl)
          (DescOk.some (by simp [Property.configurable]) (by simp [Property.plain, getD_plain hv pl]))
    | accessor g st e c =>
      simp only [Property.configurable] at conf
      simp only [Property.plain, Bool.and_eq_true] at pl
      subst conf
      unfold applyDesc
      simp only [Property.configurable, Bool.not_true, Bool.false_and, Bool.false_eq_true,
        ↓reduceIte, hd, Option.getD_some]
      split
      · exact DescOk.some (by simp [Property.configurable]) (by simp [Property.plain, getD_plain hv undef])
      · exact DescOk.after (differs_ok hg pl.1) (DescOk.after (differs_ok hs pl.2)
          (DescOk.some (by simp [Property.configurable])
            (by simp [Property.plain, getD_plain hg pl.1, getD_plain hs pl.2])))
    | named key w e c =>
      simp only [Property.configurable] at conf
      subst conf
      unfold applyDesc
      simp only [Property.configurable, Bool.not_true, Bool.false_and, Bool.false_eq_true,
        ↓reduceIte, hd, Option.getD_some]
      split
      · exact DescOk.some (by simp [Property.configurable])
          (by simp [Property.plain, getD_plain hg undef, getD_plain hs undef])
      · cases hvalue : d.value with
        | none => exact DescOk.some (by simp [Property.configurable]) (by simp [Property.plain])
        | some v =>
          simp only [hvalue, Option.all_some] at hv
          exact DescOk.some (by simp [Property.configurable]) (by simp [Property.plain, hv])

private theorem lookup_map_replace {k k' : PropertyKey} {p : Property} (h : k' ≠ k) :
    ∀ props : List (PropertyKey × Property),
      (props.map fun (q : PropertyKey × Property) =>
          if q.1 == k then (q.1, p) else (q.1, q.2)).lookup k' = props.lookup k'
  | [] => rfl
  | (k0, p0) :: qs => by
    have rest := lookup_map_replace (p := p) h qs
    by_cases h0 : k0 = k
    · subst h0
      have hk' : (k' == k0) = false := by simpa using h
      simp only [List.map_cons, beq_self_eq_true, ↓reduceIte, List.lookup, hk']
      exact rest
    · have hb : (k0 == k) = false := by simpa using h0
      simp only [List.map_cons, hb, Bool.false_eq_true, ↓reduceIte, List.lookup]
      split
      · rfl
      · exact rest

private theorem lookup_append_ne {k k' : PropertyKey} {p : Property} (h : k' ≠ k) :
    ∀ props : List (PropertyKey × Property), (props ++ [(k, p)]).lookup k' = props.lookup k'
  | [] => by simp [List.lookup, show (k' == k) = false by simpa using h]
  | (k0, p0) :: qs => by
    simp only [List.cons_append, List.lookup]
    split
    · rfl
    · exact lookup_append_ne (p := p) h qs

theorem lookup_setOwn_ne {props : List (PropertyKey × Property)} {k k' : PropertyKey}
    {p : Property} (h : k' ≠ k) : (setOwn props k p).lookup k' = props.lookup k' := by
  unfold setOwn
  split
  · exact lookup_map_replace h props
  · exact lookup_append_ne h props

/-- Defining a property whose definition succeeds on an existing ordinary
object completes, and changes only that object. -/
theorem defineOwn_total {a : Addr} {k : PropertyKey} {d : Desc} {s : State W} {o : Obj}
    (ho : s.objAt a = some o) (frozen : o.frozen = false) (array : o.array = false)
    (hr : a.region ≠ 0) (hs : Sized s) {p : Property} (hp : applyDesc (o.props.lookup k) d = .ok (some p)) :
    ∃ t, defineOwn a k d s = .ok () t ∧ Sized t ∧ t.cells = s.cells ∧
      (∀ b, b ≠ a → t.objAt b = s.objAt b) ∧ t.objAt a = some (o.withWrite fun o => { o with props := setOwn o.props k p }) := by
  have index : ownIndexWrite o k = some none := by simp [ownIndexWrite, array]
  have getObj_eq : (getObj a : M W Obj) s = .ok o s := by simp [getObj, ho]
  obtain ⟨_, t, hm, ht, _⟩ := total_modifyObj (W := W) a
    (Obj.withWrite fun o' => { o' with props := defineOwnProps none o' k p }) s hs
  have run : (defineOwn a k d : M W Unit) s =
      modifyObj a (Obj.withWrite fun o' => { o' with props := defineOwnProps none o' k p }) s := by
    simp [defineOwn, M.bind_apply, getObj_eq, frozen, array, index, hp, lift, pure, writeObj_of_region hr] <;> rfl
  refine ⟨t, run.trans hm, ht, by cases hm; rfl, fun b hb => by cases hm; exact objAt_modify s a _ b hb, ?_⟩
  rw [modifyObj_self ho hm]
  rfl

theorem toKey_literal {k : JSString} {name : String} (h : k.toString? = some name) (s : State W) :
    toKey (.str k) s = .ok (.str name) s := by
  rcases toKey_str_cases k s with ⟨why, hu⟩ | ⟨name', hn, hok⟩
  · unfold toKey at hu; simp [toStr, bind, Except.bind, pure, Except.pure, h, lift] at hu
  · rw [h] at hn; cases hn; exact hok

/-- The decoded name of a string literal key. -/
def Expr.keyName? : Expr → Option String
  | .str k => k.toString?
  | _ => none

/-- The decoded names of object literal entries. -/
def propNames : List PropDef → List String
  | [] => []
  | .init k _ :: ps | .method k _ :: ps => k.keyName?.toList ++ propNames ps
  | _ :: ps => propNames ps

/-- Decoded names of static fields, and of static methods and accessors. -/
def staticFieldNames : List ClassMember → List String
  | [] => []
  | .field true k _ :: ms => k.keyName?.toList ++ staticFieldNames ms
  | _ :: ms => staticFieldNames ms

def staticMemberNames : List ClassMember → List String
  | [] => []
  | .method true k _ :: ms | .getter true k _ :: ms | .setter true k _ :: ms =>
    k.keyName?.toList ++ staticMemberNames ms
  | _ :: ms => staticMemberNames ms

/-- A value `ToPropertyKey` converts to a string key: a primitive other than
a symbol or a string with an isolated surrogate. -/
def Val.keyable : Val → Bool
  | .undef | .null | .bool _ | .num _ => true
  | .str s => s.toString?.isSome
  | _ => false

theorem toKey_keyable {v : Val} (h : v.keyable = true) (s : State W) :
    ∃ name, toKey v s = .ok (.str name) s := by
  cases v <;> simp only [Val.keyable, Bool.false_eq_true] at h
  case str str =>
    obtain ⟨name, hn⟩ := Option.isSome_iff_exists.mp h
    exact ⟨name, toKey_literal hn s⟩
  case bool b => cases b <;> exact ⟨_, rfl⟩
  all_goals exact ⟨_, rfl⟩

/-- Each name resolves to an initialized binding whose value is `keyable`. -/
def Keyed (s : State W) (env : Env) (names : List Name) : Prop :=
  ∀ x ∈ names, ∃ c b v, env.vars.lookup x = some c ∧ s.cellAt c = some b ∧ b.value = some v ∧
    v.keyable = true

theorem Keyed.of_cells {s s' : State W} {env names} (h : Keyed s env names)
    (cells : ∀ c b, s.cellAt c = some b → s'.cellAt c = some b) : Keyed s' env names :=
  fun x hx =>
    let ⟨c, b, v, hl, hc, hv, hk⟩ := h x hx
    ⟨c, b, v, hl, cells c b hc, hv, hk⟩

theorem Keyed.sub {s : State W} {env names names'} (h : Keyed s env names)
    (sub : ∀ x ∈ names', x ∈ names) : Keyed s env names' :=
  fun x hx => h x (sub x hx)

mutual
/-- The bindings read as computed object literal keys. Static class field
initializers in the total fragment read nothing. -/
def Expr.keyReads : Expr → List Name
  | .obj props => keyReadsProps props
  | .arr elems => keyReadsAll elems
  | _ => []
def keyReadsAll : List Expr → List Name
  | [] => []
  | e :: es => e.keyReads ++ keyReadsAll es
def keyReadsProps : List PropDef → List Name
  | [] => []
  | .init k v :: ps => k.readsNow ++ v.keyReads ++ keyReadsProps ps
  | _ :: ps => keyReadsProps ps
end

/-- A computed key that completes once a binding it reads holds a `keyable` value. -/
def Expr.keyTotal : Expr → Bool
  | .str s => s.toString?.isSome
  | .undef | .null | .bool _ | .num _ | .var _ => true
  | e@(.binary ..) => e.literalArithmetic
  | _ => false

/-- An initializer whose value is `keyable`: a primitive literal other than a
string with an isolated surrogate, or literal arithmetic. -/
def Expr.keyLiteral (e : Expr) : Bool :=
  e.isLiteral && e.keyTotal || e.literalArithmetic

theorem keyLiteral_keyable {e : Expr} (h : e.keyLiteral = true) {n : Nat} {env : Env}
    {s t : State W} {v : Val} (run : evalExpr n env e s = .ok v t) : v.keyable = true := by
  cases n with
  | zero => simp [evalExpr, outOfFuel] at run
  | succ n =>
    unfold Expr.keyLiteral at h
    simp only [Bool.or_eq_true, Bool.and_eq_true] at h
    rcases h with ⟨literal, key⟩ | arith
    · cases e <;> simp only [Expr.isLiteral, Bool.false_eq_true] at literal
      all_goals
        simp only [evalExpr] at run
        cases run
      all_goals first | rfl | exact key
    · rcases evalExpr_literalArithmetic (W := W) (n + 1) env e arith with hf | ⟨x, hx⟩
      · rw [hf] at run; simp [outOfFuel] at run
      · rw [hx] at run; cases run; rfl

/-- Data properties with `keyTotal` keys and primitive literal or literal
arithmetic values. The keys may repeat: each definition replaces a
configurable property whose value is plain. -/
def keyedProps : List PropDef → Bool
  | [] => true
  | .init k v :: ps => k.keyTotal && (v.isLiteral || v.literalArithmetic) && keyedProps ps
  | _ :: _ => false

mutual
/-- The fragment proven to complete: as `Expr.ready`, with decodable literal
keys, `!` only on literals, and static class fields with distinct names that
read nothing. An object literal has distinct string literal keys, or
`keyedProps`. -/
def Expr.total : Expr → Bool
  | .undef | .null | .bool _ | .num _ | .str _ | .var _ | .host _ | .this | .func _
  | .regexp _ => true
  | e@(.binary ..) => e.literalArithmetic
  | e@(.seq ..) => e.padded
  | .unary op operand => localUnaryOperand op operand && operand.isLiteral
  | .cls _ _ _ members =>
    totalMembers members && (staticFieldNames members).Nodup &&
      (staticFieldNames members).all fun x =>
        !(staticMemberNames members).contains x && !["length", "name", "prototype"].contains x
  | .arr elems => totalAll elems
  | .obj props => totalProps props && (propNames props).Nodup || keyedProps props
  | _ => false
def totalAll : List Expr → Bool
  | [] => true
  | e :: es => e.total && totalAll es
def totalProps : List PropDef → Bool
  | [] => true
  | .init (.str k) v :: ps => k.toString?.isSome && v.total && totalProps ps
  | .method (.str k) _ :: ps => k.toString?.isSome && totalProps ps
  | _ :: _ => false
def totalMembers : List ClassMember → Bool
  | [] => true
  | .method static (.str k) _ :: ms | .getter static (.str k) _ :: ms
  | .setter static (.str k) _ :: ms =>
    k.toString?.isSome && (!static || k.toString? != some "prototype") && totalMembers ms
  | .field static (.str k) init :: ms =>
    k.toString?.isSome &&
        (!static || (init.total && init.readsNow.isEmpty && init.keyReads.isEmpty)) &&
      totalMembers ms
  | _ :: _ => false
end

mutual
/-- A fuel bound above which a total expression completes. -/
def Expr.need : Expr → Nat
  | e@(.binary ..) => e.arithDepth
  | .unary _ _ => 2
  | e@(.seq ..) => max 2 e.paddingDepth
  | .arr elems => needAll elems + 1
  | .obj props => needProps props + 1
  | .cls _ _ _ members => max (members.length + 1) (needStatic members) + 1
  | _ => 1
def needAll : List Expr → Nat
  | [] => 1
  | e :: es => max e.need (needAll es) + 1
def needProps : List PropDef → Nat
  | [] => 1
  | .init k v :: ps => max (max v.need k.need) (needProps ps) + 1
  | _ :: ps => max 1 (needProps ps) + 1
def needStatic : List ClassMember → Nat
  | [] => 0
  | .field true _ init :: ms => max init.need (needStatic ms)
  | _ :: ms => needStatic ms
end

/-- An ordinary extensible object without properties named `names`. -/
def Fresh (s : State W) (a : Addr) (names : List String) : Prop :=
  ∃ o, s.objAt a = some o ∧ o.frozen = false ∧ o.array = false ∧ a.region ≠ 0 ∧
    ∀ x ∈ names, o.props.lookup (.str x) = none

/-- An ordinary extensible object whose properties are plain, and configurable
unless named in `K`. -/
def PlainOpen (s : State W) (a : Addr) (K : List String) : Prop :=
  ∃ o, s.objAt a = some o ∧ o.frozen = false ∧ o.array = false ∧ a.region ≠ 0 ∧
    ∀ q ∈ o.props, (q.2.configurable = true ∨ ∃ k ∈ K, q.1 = .str k) ∧ q.2.plain = true

theorem Fresh.of_eq {s t : State W} {a : Addr} {names : List String} (h : Fresh s a names)
    (same : t.objAt a = s.objAt a) : Fresh t a names :=
  let ⟨o, ho, rest⟩ := h
  ⟨o, same.trans ho, rest⟩

theorem PlainOpen.of_eq {s t : State W} {a : Addr} {K : List String} (h : PlainOpen s a K)
    (same : t.objAt a = s.objAt a) : PlainOpen t a K :=
  let ⟨o, ho, rest⟩ := h
  ⟨o, same.trans ho, rest⟩

/-- Data definitions of fresh names complete, and the remaining names stay fresh. -/
theorem createData_fresh {a : Addr} {name : String} {names : List String} {v : Val} {s : State W}
    (h : Fresh s a (name :: names)) (distinct : name ∉ names) (hs : Sized s) :
    ∃ t, createData a (.str name) v s = .ok () t ∧ Sized t ∧ t.cells = s.cells ∧
      (∀ b, b ≠ a → t.objAt b = s.objAt b) ∧ Fresh t a names := by
  obtain ⟨o, ho, frozen, array, region, fresh⟩ := h
  have absent := fresh name List.mem_cons_self
  obtain ⟨t, run, ht, cells, others, hobj⟩ :=
    defineOwn_total (d := dataDesc v) (p := .data v true true true) ho frozen array region hs
      (by rw [absent]; rfl)
  refine ⟨t, run, ht, cells, others, _, hobj, by simpa using frozen, by simpa using array, region, fun x hx => ?_⟩
  have ne : PropertyKey.str x ≠ .str name := by
    intro eq; cases eq; exact distinct hx
  simp only [Obj.withWrite_props, lookup_setOwn_ne ne]
  exact fresh x (List.mem_cons_of_mem _ hx)

/-- The class under construction. -/
def ClassInv (proto c : Addr) (F : List String) (s : State W) : Prop :=
  Sized s ∧ proto ≠ c ∧ PlainOpen s proto [] ∧ PlainOpen s c ["prototype"] ∧ Fresh s c F

theorem ClassInv.of_objs {proto c : Addr} {F : List String} {s t : State W}
    (h : ClassInv proto c F s) (ht : Sized t) (objs : ∀ b o, s.objAt b = some o → t.objAt b = some o) :
    ClassInv proto c F t := by
  obtain ⟨_, distinct, ⟨op, hp, rp⟩, ⟨oc, hc, rc⟩, ⟨oc', hc', rc'⟩⟩ := h
  exact ⟨ht, distinct, ⟨op, objs _ _ hp, rp⟩, ⟨oc, objs _ _ hc, rc⟩, ⟨oc', objs _ _ hc', rc'⟩⟩

/-- A plain configurable definition on the prototype, or a static one on the
constructor whose name is neither `prototype` nor a pending static field. -/
theorem total_classDefine {proto c : Addr} {F : List String} (static : Bool) (name : String)
    (hk : static = true → name ≠ "prototype") (hF : static = true → name ∉ F) (d : Desc)
    (hd : d.configurable = some true) (hplain : d.plain = true) :
    Total (ClassInv proto c F) (defineOwn (if static then c else proto) (.str name) d : M W Unit) := by
  intro s ⟨hs, distinct, openP, openC, freshC⟩
  have define : ∀ {a K}, PlainOpen s a K → (∀ k' ∈ K, PropertyKey.str name ≠ .str k') →
      ∃ t, defineOwn a (.str name) d s = .ok () t ∧ Sized t ∧ t.cells = s.cells ∧
        (∀ b, b ≠ a → t.objAt b = s.objAt b) ∧ PlainOpen t a K ∧
        ∃ o, s.objAt a = some o ∧ ∃ p, t.objAt a = some (o.withWrite fun o => { o with props := setOwn o.props (.str name) p }) := by
    intro a K ⟨o, ho, frozen, array, region, props⟩ away
    have cur : ∀ p, o.props.lookup (.str name) = some p → p.configurable = true ∧ p.plain = true := by
      intro p hp
      obtain ⟨conf, pl⟩ := props _ (props_lookup_mem hp)
      rcases conf with conf | ⟨k', hk', eq⟩
      · exact ⟨conf, pl⟩
      · exact (away k' hk' eq).elim
    obtain ⟨p, hp, pconf, pplain⟩ := applyDesc_ok cur hd hplain
    obtain ⟨t, run, ht, cells, others, hobj⟩ := defineOwn_total ho frozen array region hs hp
    refine ⟨t, run, ht, cells, others, ⟨_, hobj, by simpa using frozen, by simpa using array, region, fun q hq => ?_⟩, o, ho, p, hobj⟩
    rcases mem_setOwn (by simpa using hq) with hq | hq
    · exact props q hq
    · rw [hq]; exact ⟨Or.inl pconf, pplain⟩
  cases static with
  | false =>
    obtain ⟨t, run, ht, _, others, openP', _⟩ := define openP (by simp)
    exact ⟨(), t, run, ⟨ht, distinct, openP', openC.of_eq (others c (Ne.symm distinct)),
      freshC.of_eq (others c (Ne.symm distinct))⟩, trivial⟩
  | true =>
    obtain ⟨t, run, ht, _, others, openC', o, ho, p, hobj⟩ :=
      define openC fun k' hk' heq => by
        simp only [List.mem_singleton] at hk'
        subst hk'
        injection heq with h
        exact hk rfl h
    refine ⟨(), t, run, ⟨ht, distinct, openP.of_eq (others proto distinct), openC', ?_⟩, trivial⟩
    obtain ⟨o', ho', frozen, array, region, fresh⟩ := freshC
    rw [ho] at ho'
    cases ho'
    refine ⟨_, hobj, by simpa using frozen, by simpa using array, region, fun x hx => ?_⟩
    have ne : PropertyKey.str x ≠ .str name := by
      intro eq; cases eq; exact hF rfl hx
    simp only [Obj.withWrite_props, lookup_setOwn_ne ne]
    exact fresh x hx

theorem total_makeClassMethod {proto c : Addr} {F : List String} (env : Env) (home : Addr)
    (name : String) (affix : String) (f : Func) :
    TotalR (ClassInv proto c F) (fun v => ∃ a, v = .obj a)
      (makeClassMethod env home (.str name) affix f : M W Val) := by
  intro s hs
  obtain ⟨v, t, run, ht, hv⟩ := total_makeFunc (W := W) { env with home := some home } f
    (.fixed (affix ++ name)) s hs.1
  have keep := makeFunc_keeps (W := W) { env with home := some home } f (Extends.refl s)
    (.fixed (affix ++ name))
  rw [run] at keep
  exact ⟨v, t, by simp only [makeClassMethod]; exact run, hs.of_objs ht keep.objs, hv⟩

/-- The field keys member definition produces, in order. -/
def fieldKeys : List ClassMember → List (Bool × PropertyKey)
  | [] => []
  | .field static k _ :: ms => (k.keyName?.toList.map fun x => (static, PropertyKey.str x)) ++ fieldKeys ms
  | _ :: ms => fieldKeys ms

/-- A literal key evaluates to its decoded name. -/
theorem totalR_literalKey {α : Type} {P : State W → Prop} {Q : α → Prop} {n : Nat} (hn : 1 ≤ n)
    (env : Env) {k : JSString} {name : String} (hname : k.toString? = some name)
    {g : PropertyKey → M W α} (hg : TotalR P Q (g (.str name))) :
    TotalR P Q (do let key ← toKey (← evalExpr n env (.str k)); g key) := by
  intro s hs
  obtain ⟨n, rfl⟩ : ∃ m, n = m + 1 := ⟨n - 1, by omega⟩
  obtain ⟨a, t, run, ht, ha⟩ := hg s hs
  refine ⟨a, t, ?_, ht, ha⟩
  rw [M.bind_apply, show (evalExpr (n + 1) env (.str k) : M W Val) s = .ok (.str k) s by
    simp [evalExpr]; rfl]
  simp only []
  rw [M.bind_apply, toKey_literal hname]
  exact run

theorem evalMembers_total (env : Env) (proto c : Addr) (F : List String) :
    ∀ n (ms : List ClassMember), totalMembers ms = true →
      (∀ x ∈ staticMemberNames ms, x ∉ F) → ms.length + 1 ≤ n →
        TotalR (ClassInv proto c F) (fun keys => keys = fieldKeys ms)
          (evalMembers n env proto c ms : M W _)
  | 0, _, _, _, hn => by omega
  | n + 1, [], _, _, _ => by unfold evalMembers; exact totalR_pure _ _ rfl
  | n + 1, m :: ms, h, hF, hn => by
    unfold evalMembers
    simp only [List.length_cons] at hn
    have rest : ∀ field : Option (Bool × PropertyKey),
        TotalR (ClassInv proto c F) (fun keys => keys = field.toList ++ fieldKeys ms)
          ((evalMembers n env proto c ms : M W _) >>= fun tail => pure (field.toList ++ tail)) := by
      intro field
      have hms : totalMembers ms = true := by
        cases m with
        | method static k f | getter static k f | setter static k f =>
          cases k <;> simp only [totalMembers, Bool.false_eq_true, Bool.and_eq_true] at h
          exact h.2
        | field static k init =>
          cases k <;> simp only [totalMembers, Bool.false_eq_true, Bool.and_eq_true] at h
          exact h.2
        | staticBlock body => simp [totalMembers] at h
      have hFms : ∀ x ∈ staticMemberNames ms, x ∉ F := by
        intro x hx
        apply hF x
        cases m with
        | method static k f | getter static k f | setter static k f =>
          cases static <;> simp [staticMemberNames, hx]
        | field static k init | staticBlock _ => simpa [staticMemberNames] using hx
      exact (evalMembers_total env proto c F n ms hms hFms (by omega)).bind fun tail htail =>
        totalR_pure _ _ (by rw [htail])
    cases m with
    | method static k f | getter static k f | setter static k f =>
      cases k <;> simp only [totalMembers, Bool.false_eq_true, Bool.and_eq_true,
        Bool.or_eq_true, Bool.not_eq_true', bne_iff_ne, ne_eq] at h
      rename_i key
      obtain ⟨name, hname⟩ := Option.isSome_iff_exists.mp h.1.1
      have hk : static = true → name ≠ "prototype" := by
        intro hs heq
        rcases h.1.2 with hst | hn'
        · rw [hs] at hst; cases hst
        · exact hn' (by rw [hname, heq])
      have hFx : static = true → name ∉ F := by
        intro hs
        apply hF name
        subst hs
        simp [staticMemberNames, Expr.keyName?, hname]
      refine totalR_literalKey (by omega) env hname ?_
      refine (total_makeClassMethod _ _ _ _ _).bind fun v ⟨a, hv⟩ => ?_
      subst hv
      refine (total_classDefine static name hk hFx _ rfl (by simp [Desc.plain, Val.plain])).bind
        fun _ _ => ?_
      exact (totalR_pure _ (Q := fun x => x = (none : Option (Bool × PropertyKey))) none rfl).bind
        fun field hfield => (rest field).weaken fun keys hkeys => by
          subst hfield; simpa [fieldKeys] using hkeys
    | field static k init =>
      cases k <;> simp only [totalMembers, Bool.false_eq_true, Bool.and_eq_true] at h
      rename_i key
      obtain ⟨name, hname⟩ := Option.isSome_iff_exists.mp h.1.1
      refine totalR_literalKey (by omega) env hname ?_
      exact (totalR_pure _ (Q := fun x => x = some (static, PropertyKey.str name)) _ rfl).bind
        fun field hfield => (rest field).weaken fun keys hkeys => by
          subst hfield; simp [fieldKeys, Expr.keyName?, hname, hkeys]
    | staticBlock body => simp [totalMembers] at h

/-- Static fields with their decoded names, in order. -/
def staticSteps : List ClassMember → List (String × Expr)
  | [] => []
  | .field true k init :: ms => (k.keyName?.toList.map fun x => (x, init)) ++ staticSteps ms
  | _ :: ms => staticSteps ms

theorem staticInitializers_fieldKeys {ms : List ClassMember} (h : totalMembers ms = true) :
    staticInitializers ms (fieldKeys ms) =
      (staticSteps ms).map fun step => (some (PropertyKey.str step.1), step.2) := by
  induction ms with
  | nil => rfl
  | cons m ms ih =>
    cases m with
    | method static k f | getter static k f | setter static k f =>
      cases k <;> simp only [totalMembers, Bool.false_eq_true, Bool.and_eq_true] at h
      simpa [staticInitializers, fieldKeys, staticSteps] using ih h.2
    | field static k init =>
      cases k <;> simp only [totalMembers, Bool.false_eq_true, Bool.and_eq_true] at h
      rename_i key
      obtain ⟨name, hname⟩ := Option.isSome_iff_exists.mp h.1.1
      cases static <;> simp [staticInitializers, fieldKeys, staticSteps, Expr.keyName?, hname, ih h.2]
    | staticBlock body => simp [totalMembers] at h

theorem staticSteps_names (ms : List ClassMember) :
    (staticSteps ms).map (·.1) = staticFieldNames ms := by
  induction ms with
  | nil => rfl
  | cons m ms ih =>
    cases m with
    | field static k init =>
      cases static <;> cases h : k.keyName? <;> simp [staticSteps, staticFieldNames, h, ih]
    | _ => simpa [staticSteps, staticFieldNames] using ih

theorem staticSteps_mem {ms : List ClassMember} (h : totalMembers ms = true) {step : String × Expr}
    (hs : step ∈ staticSteps ms) :
    step.2.total = true ∧ step.2.readsNow = [] ∧ step.2.keyReads = [] := by
  induction ms with
  | nil => simp [staticSteps] at hs
  | cons m ms ih =>
    cases m with
    | method static k f | getter static k f | setter static k f =>
      cases k <;> simp only [totalMembers, Bool.false_eq_true, Bool.and_eq_true] at h
      exact ih h.2 (by simpa [staticSteps] using hs)
    | field static k init =>
      cases k <;> simp only [totalMembers, Bool.false_eq_true, Bool.and_eq_true] at h
      cases static
      · exact ih h.2 (by simpa [staticSteps] using hs)
      · simp only [staticSteps, List.mem_append, List.mem_map] at hs
        rcases hs with ⟨x, _, rfl⟩ | later
        · simp only [Bool.not_true, Bool.false_or, Bool.and_eq_true, List.isEmpty_iff] at h
          exact ⟨h.1.2.1.1, h.1.2.1.2, h.1.2.2⟩
        · exact ih h.2 later
    | staticBlock body => simp [totalMembers] at h

/-- Static fields with fresh distinct names, each initialized by an
evaluation that completes and keeps every existing object. -/
theorem staticInits_total {eval : Expr → M W Val} {c : Addr} {steps : List (String × Expr)}
    (heval : ∀ init, (∃ x, (x, init) ∈ steps) → ∀ s, Sized s →
      ∃ v t, eval init s = .ok v t ∧ Sized t ∧ ∀ b o, s.objAt b = some o → t.objAt b = some o) :
    ∀ (rest : List (String × Expr)), (∀ step ∈ rest, step ∈ steps) → (rest.map (·.1)).Nodup →
      ∀ s, Sized s → Fresh s c (rest.map (·.1)) →
        ∃ t, evalStaticInitializers eval c
          (rest.map fun step => (some (PropertyKey.str step.1), step.2)) s = .ok () t ∧ Sized t
  | [], _, _, s, hs, _ => ⟨s, rfl, hs⟩
  | (x, init) :: rest, sub, nodup, s, hs, fresh => by
    simp only [List.map_cons, List.nodup_cons] at nodup fresh
    obtain ⟨v, t, run, ht, objs⟩ := heval init ⟨x, sub _ List.mem_cons_self⟩ s hs
    obtain ⟨o, ho, rest'⟩ := fresh
    obtain ⟨u, created, hu, _, _, freshU⟩ :=
      createData_fresh (v := v) (⟨o, objs _ _ ho, rest'⟩ : Fresh t c (x :: rest.map (·.1)))
        nodup.1 ht
    obtain ⟨w, final, hw⟩ := staticInits_total heval rest
      (fun step hs => sub step (List.mem_cons_of_mem _ hs)) nodup.2 u hu freshU
    refine ⟨w, ?_, hw⟩
    simp only [List.map_cons, evalStaticInitializers, M.bind_apply, run]
    simp only [created]
    exact final

theorem need_le_needStatic {ms : List ClassMember} {step : String × Expr}
    (h : step ∈ staticSteps ms) : step.2.need ≤ needStatic ms := by
  induction ms with
  | nil => simp [staticSteps] at h
  | cons m ms ih =>
    cases m with
    | field static k init =>
      cases static
      · simpa [staticSteps, needStatic] using ih (by simpa [staticSteps] using h)
      · simp only [staticSteps, List.mem_append, List.mem_map] at h
        simp only [needStatic]
        rcases h with ⟨x, _, rfl⟩ | later
        · exact Nat.le_max_left _ _
        · exact Nat.le_trans (ih later) (Nat.le_max_right _ _)
    | _ => simpa [staticSteps, needStatic] using ih (by simpa [staticSteps] using h)

theorem ok_bind {α β : Type} {m : M W α} {f : α → M W β} {s : State W} {Q : α → State W → Prop}
    {R : β → State W → Prop} (hm : ∃ a t, m s = .ok a t ∧ Q a t)
    (hf : ∀ a t, m s = .ok a t → Q a t → ∃ b u, f a t = .ok b u ∧ R b u) :
    ∃ b u, (m >>= f) s = .ok b u ∧ R b u := by
  obtain ⟨a, t, run, ht⟩ := hm
  obtain ⟨b, u, run', hu⟩ := hf a t run ht
  exact ⟨b, u, by rw [M.bind_apply, run]; exact run', hu⟩

theorem ok_unit {m : M W Unit} {s : State W} {R : State W → Prop}
    (h : ∃ b u, m s = .ok b u ∧ R u) : ∃ u, m s = .ok () u ∧ R u := by
  obtain ⟨⟨⟩, u, run, r⟩ := h
  exact ⟨u, run, r⟩

theorem TotalR.run {α : Type} {P : State W → Prop} {Q : α → Prop} {m : M W α} (h : TotalR P Q m)
    {s : State W} (hs : P s) : ∃ a t, m s = .ok a t ∧ (P t ∧ Q a) := by
  obtain ⟨a, t, run, ht, ha⟩ := h s hs
  exact ⟨a, t, run, ht, ha⟩

theorem readVar_ok {env : Env} {x : Name} {s : State W} (h : Initialized s env [x]) :
    ∃ v, readVar env x s = .ok v s := by
  obtain ⟨c, ⟨value, mutable⟩, v, hl, hc, hv⟩ := h x (by simp)
  simp only at hv
  subst hv
  refine ⟨v, ?_⟩
  unfold readVar
  simp only [hl, M.bind_apply, getState, hc]
  rfl

theorem Expr.need_pos (e : Expr) : 1 ≤ e.need := by
  cases e <;> simp [Expr.need, Expr.arithDepth_pos] <;> omega

theorem needAll_pos (es : List Expr) : 1 ≤ needAll es := by
  cases es <;> simp [needAll]

theorem needProps_pos (ps : List PropDef) : 1 ≤ needProps ps := by
  cases ps with
  | nil => simp [needProps]
  | cons p ps => cases p <;> simp [needProps]

private theorem literal_eval {n : Nat} {env : Env} {e : Expr} (h : e.isLiteral = true) (hn : 1 ≤ n)
    (s : State W) : ∃ v, evalExpr n env e s = .ok v s ∧ v.plain = true ∧
      ∀ op, localUnaryOperand op e = true → ∃ r, unop (initialState W 0 []) op v = .ok r := by
  obtain ⟨n, rfl⟩ : ∃ m, n = m + 1 := ⟨n - 1, by omega⟩
  cases e <;> simp only [Expr.isLiteral, Bool.false_eq_true] at h
  all_goals
    refine ⟨_, rfl, rfl, fun op hop => ?_⟩
    rcases localUnaryOperand_ops hop with rfl | rfl | rfl <;>
      simp_all [unop, toBoolean, toNumber, localUnaryOperand, Functor.map, Except.map, pure,
        Except.pure]

/-- A `keyTotal` key evaluates to a `keyable` value without changing the state. -/
theorem key_completes {k : Expr} (hk : k.keyTotal = true) {n : Nat} (hn : k.need ≤ n)
    (env : Env) (s : State W) (keyed : Keyed s env k.readsNow) :
    ∃ kv, evalExpr n env k s = .ok kv s ∧ kv.keyable = true := by
  obtain ⟨m, rfl⟩ : ∃ m, n = m + 1 := ⟨n - 1, by have := k.need_pos; omega⟩
  cases k <;> simp only [Expr.keyTotal, Bool.false_eq_true] at hk
  case binary op a b =>
    obtain ⟨x, hx⟩ := evalExpr_literalArithmetic_ok (W := W) env (m + 1) _ hk
      (by simpa [Expr.need] using hn)
    exact ⟨.num x, by rw [hx]; rfl, rfl⟩
  case var x =>
    obtain ⟨c, ⟨value, mutable⟩, v, hl, hc, hv, key⟩ := keyed x (by simp [Expr.readsNow])
    simp only at hv
    subst hv
    refine ⟨v, ?_, key⟩
    change readVar env x s = _
    unfold readVar
    simp only [hl, M.bind_apply, getState, hc]
    rfl
  case str str => exact ⟨.str str, rfl, hk⟩
  all_goals exact ⟨_, rfl, rfl⟩

/-- A data definition of a plain value on a plain open object completes and keeps it so. -/
theorem createData_plainOpen {a : Addr} {name : String} {v : Val} {s : State W}
    (h : PlainOpen s a []) (hv : v.plain = true) (hs : Sized s) :
    ∃ t, createData a (.str name) v s = .ok () t ∧ Sized t ∧ t.cells = s.cells ∧
      PlainOpen t a [] := by
  obtain ⟨o, ho, frozen, array, region, props⟩ := h
  have cur : ∀ p, o.props.lookup (.str name) = some p →
      p.configurable = true ∧ p.plain = true := by
    intro p hp
    obtain ⟨conf, pl⟩ := props _ (props_lookup_mem hp)
    rcases conf with conf | ⟨_, hk, _⟩
    · exact ⟨conf, pl⟩
    · simp at hk
  obtain ⟨p, hp, pconf, pplain⟩ :=
    applyDesc_ok cur (d := dataDesc v) rfl (by simp [Desc.plain, hv])
  obtain ⟨t, run, ht, cells, _, hobj⟩ := defineOwn_total ho frozen array region hs hp
  refine ⟨t, run, ht, cells, _, hobj, by simpa using frozen, by simpa using array, region, fun q hq => ?_⟩
  rcases mem_setOwn (by simpa using hq) with hq | hq
  · exact props q hq
  · rw [hq]; exact ⟨Or.inl pconf, pplain⟩

/-- Object literal entries with computed keys and literal values complete once
each binding a key reads holds a `keyable` value. -/
theorem keyedProps_completes (env : Env) (a : Addr) :
    ∀ (ps : List PropDef) (n : Nat) (s : State W), keyedProps ps = true → needProps ps ≤ n →
      Sized s → Keyed s env (keyReadsProps ps) → PlainOpen s a [] →
        ∃ t, evalProps n env a ps s = .ok () t ∧ Sized t
  | [], n, s, _, hn, hs, _, _ => by
    obtain ⟨m, rfl⟩ : ∃ m, n = m + 1 := ⟨n - 1, by simp [needProps] at hn; omega⟩
    exact ⟨s, rfl, hs⟩
  | .init k v :: ps, n, s, hr, hn, hs, keyed, opened => by
    simp only [keyedProps, Bool.and_eq_true, Bool.or_eq_true] at hr
    obtain ⟨⟨hk, hv⟩, rest⟩ := hr
    simp only [needProps] at hn
    obtain ⟨m, rfl⟩ : ∃ m, n = m + 1 := ⟨n - 1, by omega⟩
    obtain ⟨kv, hkv, keyable⟩ := key_completes hk (n := m) (by omega) env s
      (keyed.sub fun z hz => by simp [keyReadsProps, hz])
    obtain ⟨name, hname⟩ := toKey_keyable keyable s
    obtain ⟨vv, hvv, plain⟩ : ∃ vv, evalExpr m env v s = .ok vv s ∧ vv.plain = true := by
      rcases hv with literal | arith
      · obtain ⟨vv, run, plain, _⟩ := literal_eval (W := W) (env := env) literal
          (n := m) (by have := v.need_pos; omega) s
        exact ⟨vv, run, plain⟩
      · obtain ⟨x, hx⟩ := evalExpr_literalArithmetic_ok (W := W) env m v arith (by
          have : v.need = v.arithDepth := by cases v <;> simp_all [Expr.literalArithmetic, Expr.need, Expr.arithDepth]
          omega)
        exact ⟨.num x, by rw [hx]; rfl, rfl⟩
    obtain ⟨t, created, ht, cells, openT⟩ := createData_plainOpen (name := name) opened plain hs
    obtain ⟨u, final, hu⟩ := keyedProps_completes env a ps m t rest (by omega) ht
      ((keyed.sub fun z hz => by simp [keyReadsProps, hz]).of_cells
        fun c b hc => by rw [State.cellAt, cells]; exact hc) openT
    refine ⟨u, ?_, hu⟩
    unfold evalProps
    simp only [M.bind_apply, hkv, hname, hvv, created]
    exact final
  | .method .. :: _, _, _, hr, _, _, _, _ | .getter .. :: _, _, _, hr, _, _, _, _
  | .setter .. :: _, _, _, hr, _, _, _, _ | .proto .. :: _, _, _, hr, _, _, _, _
  | .spread .. :: _, _, _, hr, _, _, _, _ => by simp [keyedProps] at hr

/-- The total fragment completes above its fuel bound, from a state whose
running region has rows, whose read bindings are initialized, and whose
bindings read as computed keys hold `keyable` values. -/
theorem total_completes (n : Nat) :
    (∀ env e (s : State W), e.total = true → e.allocOnly = true → e.need ≤ n → Sized s →
        Initialized s env e.readsNow → Keyed s env e.keyReads →
          ∃ v t, evalExpr n env e s = .ok v t ∧ Sized t) ∧
      (∀ env es (s : State W), totalAll es = true → allocOnlyAll es = true → needAll es ≤ n →
        Sized s → Initialized s env (readsNowAll es) → Keyed s env (keyReadsAll es) →
          ∃ vs t, evalArgs n env es s = .ok vs t ∧ Sized t) ∧
      (∀ env a ps (s : State W), totalProps ps = true → allocOnlyProps ps = true →
        needProps ps ≤ n → Sized s → Initialized s env (readsNowProps ps) →
          Keyed s env (keyReadsProps ps) → Fresh s a (propNames ps) → (propNames ps).Nodup →
          ∃ t, evalProps n env a ps s = .ok () t ∧ Sized t) := by
  induction n with
  | zero =>
    refine ⟨fun _ e _ _ _ hn _ _ _ => ?_, fun _ es _ _ _ hn _ _ _ => ?_,
      fun _ _ ps _ _ _ hn _ _ _ _ _ => ?_⟩
    · have := e.need_pos; omega
    · have := needAll_pos es; omega
    · have := needProps_pos ps; omega
  | succ n ih =>
    obtain ⟨ihE, ihA, ihP⟩ := ih
    refine ⟨fun env e s hr he hn hs hi hk => ?_, fun env es s hr he hn hs hi hk => ?_,
      fun env a ps s hr he hn hs hi hk fresh nodup => ?_⟩
    · cases e <;> simp only [Expr.total, Bool.false_eq_true] at hr
      all_goals try unfold evalExpr
      case undef | null | bool | num | str | host | this => exact ⟨_, s, rfl, hs⟩
      case var x =>
        obtain ⟨v, hv⟩ := readVar_ok (hi.sub fun _ h => by simpa [Expr.readsNow] using h)
        exact ⟨v, s, hv, hs⟩
      case func f =>
        obtain ⟨v, t, run, ht, _⟩ := total_makeFunc (W := W) env f f.display s hs
        exact ⟨v, t, run, ht⟩
      case regexp data =>
        exact ok_bind ((total_alloc _).run hs) fun a t _ ht => ⟨_, t, rfl, ht.1⟩
      case binary op a b =>
        change ∃ v t, evalExpr (n + 1) env (.binary op a b) s = .ok v t ∧ Sized t
        obtain ⟨x, hx⟩ := evalExpr_literalArithmetic_ok (W := W) env (n + 1) _ hr
          (by simpa [Expr.need] using hn)
        exact ⟨_, s, by rw [hx]; rfl, hs⟩
      case seq a b =>
        change ∃ v t, evalExpr (n + 1) env (.seq a b) s = .ok v t ∧ Sized t
        rcases evalExpr_padded (W := W) (n + 1) env _ hr with ⟨small, _⟩ | ⟨v, hv⟩
        · simp only [Expr.need] at hn; omega
        · exact ⟨v, s, by rw [hv]; rfl, hs⟩
      case unary op operand =>
        simp only [Bool.and_eq_true] at hr
        change ∃ v t, evalExpr (n + 1) env (.unary op operand) s = .ok v t ∧ Sized t
        rw [evalExpr_localUnary hr.1]
        have hn2 : 2 ≤ n + 1 := by simpa [Expr.need] using hn
        obtain ⟨v, hv, _, unops⟩ := literal_eval (W := W) (n := n) (env := env) hr.2 (by omega) s
        obtain ⟨r, hrv⟩ := unops op hr.1
        exact ⟨r, s, by rw [M.bind_apply, hv]; simp [hrv, lift, pure], hs⟩
      case arr elems =>
        simp only [Expr.need] at hn
        refine ok_bind (ihA env elems s hr he (by omega) hs (by simpa [Expr.readsNow] using hi)
          (by simpa [Expr.keyReads] using hk)) fun vs t _ ht => ?_
        exact ok_bind ((total_alloc _).run ht) fun a u _ hu => ⟨_, u, rfl, hu.1⟩
      case obj props =>
        simp only [Bool.or_eq_true, Bool.and_eq_true] at hr
        simp only [Expr.need] at hn
        refine ok_bind ((total_alloc _).run hs) fun a t h1 ht => ?_
        have keys : Keyed t env (keyReadsProps props) :=
          (by simpa [Expr.keyReads] using hk : Keyed s env _).of_cells (alloc_ok h1).2.cells
        rcases hr with hr | keyed
        · have fresh : Fresh t a (propNames props) :=
            ⟨_, alloc_objAt h1, rfl, rfl, alloc_region h1 ▸ hs.2.2, fun _ _ => rfl⟩
          obtain ⟨u, hu, hsu⟩ := ihP env a props t hr.1 he (by omega) ht.1
            ((by simpa [Expr.readsNow] using hi : Initialized s env _).of_cells
              (alloc_ok h1).2.cells) keys fresh (of_decide_eq_true hr.2)
          exact ok_bind (Q := fun _ u => Sized u) ⟨(), u, hu, hsu⟩ fun _ u' _ hu' => ⟨_, u', rfl, hu'⟩
        · have opened : PlainOpen t a [] := ⟨_, alloc_objAt h1, rfl, rfl, alloc_region h1 ▸ hs.2.2, by simp⟩
          obtain ⟨u, hu, hsu⟩ := keyedProps_completes env a props n t keyed (by omega) ht.1 keys
            opened
          exact ok_bind (Q := fun _ u => Sized u) ⟨(), u, hu, hsu⟩ fun _ u' _ hu' => ⟨_, u', rfl, hu'⟩
      case cls name self ctor members =>
        simp only [Bool.and_eq_true, List.all_eq_true, Bool.not_eq_true', List.contains_eq_mem,
          decide_eq_false_iff_not] at hr
        obtain ⟨⟨hm, nodup⟩, apart⟩ := hr
        simp only [Expr.need] at hn
        have classAlloc : allocOnlyClassMembers members = true := by
          simpa [Expr.allocOnly] using he
        refine ok_bind ((total_selfScope env self name.spelling).run hs) fun env1 s1 h1 hs1 => ?_
        refine ok_bind ((total_alloc _).run hs1.1) fun proto s2 h2 hs2 => ?_
        refine ok_bind ((total_alloc _).run hs2.1) fun c s3 h3 hs3 => ?_
        have protoAt := alloc_objAt h2
        have cAt := alloc_objAt h3
        have distinct : proto ≠ c := by
          rintro rfl
          rw [(alloc_ok h3).1] at protoAt
          cases protoAt
        refine ok_bind ((total_modifyObj _ _).run hs3.1) fun _ s4 h4 hs4 => ?_
        have F := staticFieldNames members
        have inv : ClassInv proto c (staticFieldNames members) s4 := by
          have hc4 : s4.objAt c = s3.objAt c := by
            cases h4; exact objAt_modify s3 proto _ c (fun h => distinct h.symm)
          rw [cAt] at hc4
          have protoRegion : proto.region ≠ 0 := alloc_region h2 ▸ hs1.1.2.2
          have cRegion : c.region ≠ 0 := alloc_region h3 ▸ hs2.1.2.2
          refine ⟨hs4.1, distinct,
            ⟨_, modifyObj_self ((alloc_ok h3).2.objs _ _ protoAt) h4, rfl, rfl, protoRegion, ?_⟩,
            ⟨_, hc4, rfl, rfl, cRegion, ?_⟩, ⟨_, hc4, rfl, rfl, cRegion, fun x hx => ?_⟩⟩
          · simp [Property.configurable, Property.plain, Val.plain]
          · cases name <;> simp [DisplayName.property, Property.configurable, Property.plain, Val.plain]
          · have h := apart x hx
            simp only [List.mem_cons, List.not_mem_nil, or_false, not_or] at h
            obtain ⟨_, h1, h2, h3⟩ := h
            simp [List.lookup, beq_eq_false_iff_ne.mpr h1, beq_eq_false_iff_ne.mpr h2,
              beq_eq_false_iff_ne.mpr h3]
        refine ok_bind ((evalMembers_total env1 proto c _ n members hm
          (fun x hx hF => (apart x hF).1 hx) (by omega)).run inv) fun keys s5 h5 hs5 => ?_
        obtain ⟨inv5, keysEq⟩ := hs5
        subst keysEq
        obtain ⟨hsized5, -, -, -, o, ho, frozen, array, cRegion, freshC⟩ := inv5
        refine ok_bind ((total_modifyObj _ _).run hsized5) fun _ s6 h6 hs6 => ?_
        have fresh6 : Fresh s6 c (staticFieldNames members) :=
          ⟨_, modifyObj_self ho h6, frozen, array, cRegion, freshC⟩
        refine ok_bind ((total_initSelf hs1.2 _).run hs6.1) fun _ s7 h7 hs7 => ?_
        have fresh7 : Fresh s7 c (staticFieldNames members) := fresh6.of_eq (initSelf_objAt h7 c)
        rw [staticInitializers_fieldKeys hm]
        obtain ⟨t, run⟩ := staticInits_total (steps := staticSteps members)
          (eval := evalExpr n { env1 with this := .obj c, home := some c })
          (fun init ⟨x, hx⟩ st hst => by
            obtain ⟨ready, reads, keyReads⟩ := staticSteps_mem hm hx
            have alloc : init.allocOnly = true :=
              (staticInitializers_allocOnly classAlloc (fieldKeys members)
                (step := (some (PropertyKey.str x), init))
                (by rw [staticInitializers_fieldKeys hm]; exact List.mem_map.mpr ⟨_, hx, rfl⟩)).1
            have needs : init.need ≤ n := by
              have := need_le_needStatic hx
              simp only at this
              omega
            obtain ⟨v, t, run, ht⟩ := ihE _ init st ready alloc needs hst (by simp [reads, Initialized])
              (by simp [keyReads, Keyed])
            have k := (allocOnly_keeps n).1 { env1 with this := .obj c, home := some c } init st st
              alloc (Extends.refl st)
            rw [run] at k
            exact ⟨v, t, run, ht, k.objs⟩)
          (staticSteps members) (fun _ h => h) (by rw [staticSteps_names]; exact of_decide_eq_true nodup) s7 hs7.1
          (by rw [staticSteps_names]; exact fresh7)
        exact ok_bind (Q := fun _ u => Sized u) ⟨(), t, run.1, run.2⟩ fun _ u _ hu => ⟨_, u, rfl, hu⟩
    · cases es with
      | nil => unfold evalArgs; exact ⟨[], s, rfl, hs⟩
      | cons e es =>
        simp only [totalAll, allocOnlyAll, Bool.and_eq_true] at hr he
        simp only [needAll] at hn
        simp only [evalArgs, Expr.argument_of_allocOnly he.1, Bool.false_eq_true, ↓reduceIte]
        refine ok_bind (ihE env e s hr.1 he.1 (by omega) hs
          (hi.sub fun z hz => by simp [readsNowAll, hz])
          (hk.sub fun z hz => by simp [keyReadsAll, hz])) fun v s1 h1 hs1 => ?_
        have keep : Extends s s1 := by
          have k := (allocOnly_keeps n).1 env e s s he.1 (Extends.refl s)
          rw [h1] at k
          exact k
        refine ok_bind (Q := fun _ u => Sized u) ⟨_, s1, rfl, hs1⟩ fun _ s2 h2 hs2 => ?_
        cases h2
        obtain ⟨vs, t, run, ht⟩ := ihA env es s1 hr.2 he.2 (by omega) hs1
          ((hi.sub fun z hz => by simp [readsNowAll, hz]).of_cells keep.cells)
          ((hk.sub fun z hz => by simp [keyReadsAll, hz]).of_cells keep.cells)
        exact ok_bind (Q := fun _ u => Sized u) ⟨vs, t, run, ht⟩ fun _ u _ hu => ⟨_, u, rfl, hu⟩
    · cases ps with
      | nil => unfold evalProps; exact ⟨s, rfl, hs⟩
      | cons p ps =>
        obtain ⟨m, rfl⟩ : ∃ m, n = m + 1 := ⟨n - 1, by
          cases p <;> simp only [needProps] at hn <;> have := needProps_pos ps <;> omega⟩
        cases p with
        | init k v =>
          cases k <;> simp only [totalProps, Bool.and_eq_true, Bool.false_eq_true] at hr
          rename_i key
          simp only [allocOnlyProps, Bool.and_eq_true] at he
          obtain ⟨name, hname⟩ := Option.isSome_iff_exists.mp hr.1.1
          simp only [needProps] at hn
          simp only [propNames, Expr.keyName?, hname, Option.toList_some, List.singleton_append,
            List.nodup_cons] at fresh nodup
          unfold evalProps
          refine ok_unit ?_
          refine ok_bind (Q := fun _ u => Sized u) ⟨Val.str key, s, rfl, hs⟩
            fun kv s1 h1 hs1 => ?_
          obtain ⟨rfl, rfl⟩ := evalExpr_str_ok' h1
          refine ok_bind (Q := fun _ u => Sized u) ⟨_, s1, toKey_literal hname s1, hs1⟩
            fun nm s2 h2 hs2 => ?_
          rw [toKey_literal hname] at h2
          injection h2 with hnm hs12
          subst hnm hs12
          refine ok_bind (ihE env v s1 hr.1.2 he.1.2 (by omega) hs2
            (hi.sub fun z hz => by simp [readsNowProps, hz])
            (hk.sub fun z hz => by simp [keyReadsProps, hz])) fun vv s3 h3 hs3 => ?_
          have keep : Extends s1 s3 := by
            have k := (allocOnly_keeps (m + 1)).1 env v s1 s1 he.1.2 (Extends.refl s1)
            rw [h3] at k
            exact k
          obtain ⟨o, ho, frozen, array, region, absent⟩ := fresh
          obtain ⟨t, run, ht, cells, _, freshT⟩ :=
            createData_fresh (v := vv) (⟨o, keep.objs _ _ ho, frozen, array, region, absent⟩ :
              Fresh s3 a (name :: propNames ps)) nodup.1 hs3
          refine ok_bind (Q := fun _ u => Sized u) ⟨(), t, run, ht⟩ fun _ u hu hsu => ?_
          rw [run] at hu
          cases hu
          obtain ⟨w, final, hw⟩ := ihP env a ps t hr.2 he.2 (by omega) ht
            (((hi.sub fun z hz => by simp [readsNowProps, hz]).of_cells keep.cells).of_cells
              fun c b hc => by rw [State.cellAt, cells]; exact hc)
            (((hk.sub fun z hz => by simp [keyReadsProps, hz]).of_cells keep.cells).of_cells
              fun c b hc => by rw [State.cellAt, cells]; exact hc) freshT nodup.2
          exact ⟨(), w, final, hw⟩
        | method k f =>
          cases k <;> simp only [totalProps, Bool.and_eq_true, Bool.false_eq_true] at hr
          rename_i key
          simp only [allocOnlyProps] at he
          obtain ⟨name, hname⟩ := Option.isSome_iff_exists.mp hr.1
          simp only [needProps] at hn
          simp only [propNames, Expr.keyName?, hname, Option.toList_some, List.singleton_append,
            List.nodup_cons] at fresh nodup
          unfold evalProps
          refine ok_unit ?_
          refine ok_bind (Q := fun _ u => Sized u) ⟨Val.str key, s, rfl, hs⟩
            fun kv s1 h1 hs1 => ?_
          obtain ⟨rfl, rfl⟩ := evalExpr_str_ok' h1
          refine ok_bind (Q := fun _ u => Sized u) ⟨_, s1, toKey_literal hname s1, hs1⟩
            fun nm s2 h2 hs2 => ?_
          rw [toKey_literal hname] at h2
          injection h2 with hnm hs12
          subst hnm hs12
          obtain ⟨vv, s3, h3, hs3, _⟩ := total_makeFunc (W := W) { env with home := some a } f
            (.fixed ("" ++ name)) s1 hs2
          have keep := makeFunc_keeps (W := W) { env with home := some a } f (Extends.refl s1)
            (.fixed ("" ++ name))
          rw [h3] at keep
          refine ok_bind (Q := fun _ u => Sized u) ⟨vv, s3, by simp only [makeClassMethod]; exact h3, hs3⟩
            fun _ s3' h3' _ => ?_
          simp only [makeClassMethod, h3] at h3'
          injection h3' with hv hs33
          subst hv hs33
          obtain ⟨o, ho, frozen, array, region, absent⟩ := fresh
          obtain ⟨t, run, ht, cells, _, freshT⟩ :=
            createData_fresh (v := vv) (⟨o, keep.objs _ _ ho, frozen, array, region, absent⟩ :
              Fresh s3 a (name :: propNames ps)) nodup.1 hs3
          refine ok_bind (Q := fun _ u => Sized u) ⟨(), t, run, ht⟩ fun _ u hu hsu => ?_
          rw [run] at hu
          cases hu
          obtain ⟨w, final, hw⟩ := ihP env a ps t hr.2 he (by omega) ht
            (((by simpa [readsNowProps] using hi : Initialized s1 env _).of_cells keep.cells).of_cells
              fun c b hc => by rw [State.cellAt, cells]; exact hc)
            (((by simpa [keyReadsProps] using hk : Keyed s1 env _).of_cells keep.cells).of_cells
              fun c b hc => by rw [State.cellAt, cells]; exact hc) freshT nodup.2
          exact ⟨(), w, final, hw⟩
        | getter _ _ | setter _ _ | proto _ | spread _ => simp [totalProps] at hr

theorem writeVar_ok {env : Env} {x : Name} {a : Addr} {s : State W} (v : Val)
    (hl : env.vars.lookup x = some a) (hw : Writable s a) (hs : Sized s) :
    ∃ t, writeVar env x v s = .ok () t ∧ Sized t := by
  obtain ⟨old, hc⟩ := hw
  obtain ⟨_, t, run, ht, _⟩ := total_setCell (W := W) a v s hs
  refine ⟨t, ?_, ht⟩
  unfold writeVar
  simp only [hl, M.bind_apply, getState, hc]
  exact run

/-- What a declaration needs to complete besides its initializer: its own
binding resolves, and a `var` binding is writable. -/
def DeclReady (env : Env) (kind : DeclKind) (x : Name) (s : State W) : Prop :=
  ∃ a, env.vars.lookup x = some a ∧ (kind = .var → Writable s a)

/-- A declaration of a total initializer completes above its fuel bound. -/
theorem decl_completes {kind : DeclKind} {x : Name} {e : Expr} (hr : e.total = true)
    (ha : e.allocOnly = true) {n : Nat} (hn : e.need + 1 ≤ n) (env : Env) (s : State W)
    (hs : Sized s) (hi : Initialized s env e.readsNow) (hk : Keyed s env e.keyReads)
    (own : DeclReady env kind x s) :
    ∃ f t, execStmt n env (.decl kind x e) s = .ok f t ∧ Sized t := by
  obtain ⟨n, rfl⟩ : ∃ m, n = m + 1 := ⟨n - 1, by omega⟩
  obtain ⟨a, hl, writable⟩ := own
  obtain ⟨v, s1, h1, hs1⟩ := (total_completes n).1 env e s hr ha (by omega) hs hi hk
  have keep : Extends s s1 := by
    have k := (allocOnly_keeps n).1 env e s s ha (Extends.refl s)
    rw [h1] at k
    exact k
  cases kind
  case var =>
    obtain ⟨old, hc⟩ := writable rfl
    obtain ⟨t, run, ht⟩ := writeVar_ok v hl ⟨old, keep.cells _ _ hc⟩ hs1
    refine ⟨.normal, t, ?_, ht⟩
    rw [show execStmt (n + 1) env (.decl .var x e) s =
      (evalExpr n env e >>= fun v => writeVar env x v >>= fun _ => pure Flow.normal) s from rfl,
      M.bind_apply, h1]
    simp only []
    rw [M.bind_apply, run]
    rfl
  all_goals
    obtain ⟨_, t, run, ht, _⟩ := total_initVar (W := W) (env := env) (x := x) (by simp [hl]) v s1 hs1
    refine ⟨.normal, t, ?_, ht⟩
    rw [show execStmt (n + 1) env (.decl _ x e) s =
      (evalExpr n env e >>= fun v => initVar env x v >>= fun _ => pure Flow.normal) s from rfl,
      M.bind_apply, h1]
    simp only []
    rw [M.bind_apply, run]
    rfl

theorem total_makeOpaque (code part : Nat) (cells : List (Option Addr)) (name : DisplayName)
    (length : Nat) (constructor : Bool) (proto : Addr) :
    Total (Sized (W := W)) (makeOpaque code part cells name length constructor proto) := by
  unfold makeOpaque
  refine (total_alloc _).bind fun _ _ => TotalR.bind (Q := fun _ => True) ?_ fun _ _ =>
    total_pure _ _
  split
  · exact total_addPrototype _ _
  · exact total_pure _ _

/-- Opaque closures complete when every binding resolves and each `var`
binding is writable. -/
theorem initClosures_completes (code : Nat) (cells : List (Option Addr)) (env : Env) :
    ∀ (decls : List (Name × DeclKind)) (fns : List (String × Nat × Bool)) (part : Nat)
      (s : State W), decls.length = fns.length → Sized s →
      (∀ x kind, (x, kind) ∈ decls → DeclReady env kind x s) →
        ∃ t, initClosures code cells env decls fns part s = .ok () t ∧ Sized t
  | [], [], _, s, _, hs, _ => ⟨s, rfl, hs⟩
  | (x, kind) :: decls, (name, length, constructor) :: fns, part, s, hlen, hs, ready => by
    simp only [List.length_cons, Nat.add_right_cancel_iff] at hlen
    obtain ⟨v, s1, h1, hs1, _⟩ := total_makeOpaque (W := W) code part cells (.fixed name) length constructor
      functionProto s hs
    have ready1 : ∀ y k, (y, k) ∈ (x, kind) :: decls → DeclReady env k y s1 := by
      intro y k hy
      obtain ⟨a, hl, w⟩ := ready y k hy
      exact ⟨a, hl, fun hk => let ⟨old, hc⟩ := w hk; ⟨old, makeOpaque_cells h1 a _ hc⟩⟩
    obtain ⟨a, hl, w⟩ := ready1 x kind List.mem_cons_self
    have step : ∃ s2, (if kind == .var then writeVar env x v else initVar env x v : M W Unit) s1 =
        .ok () s2 ∧ Sized s2 ∧ ∀ b, Writable s1 b → Writable s2 b := by
      cases hk : kind == .var
      · simp only [Bool.false_eq_true, ↓reduceIte]
        obtain ⟨_, s2, run, hs2, _⟩ := total_initVar (W := W) (env := env) (x := x) (by simp [hl]) v s1 hs1
        refine ⟨s2, run, hs2, fun b hb => ?_⟩
        unfold initVar at run
        rw [hl] at run
        exact setCell_writable hb run
      · simp only [↓reduceIte]
        have isVar : kind = .var := by simpa using hk
        obtain ⟨old, hc⟩ := w isVar
        obtain ⟨s2, run, hs2⟩ := writeVar_ok v hl ⟨old, hc⟩ hs1
        refine ⟨s2, run, hs2, fun b hb => ?_⟩
        unfold writeVar at run
        simp only [hl, M.bind_apply, getState, hc] at run
        exact setCell_writable hb run
    obtain ⟨s2, h2, hs2, keepW⟩ := step
    obtain ⟨t, run, ht⟩ := initClosures_completes code cells env decls fns (part + 1) s2 hlen hs2
      fun y k hy => by
        obtain ⟨b, hb, wb⟩ := ready1 y k (List.mem_cons_of_mem _ hy)
        exact ⟨b, hb, fun hk => keepW b (wb hk)⟩
    refine ⟨t, ?_, ht⟩
    unfold initClosures
    rw [M.bind_apply, h1]
    simp only []
    rw [M.bind_apply, h2]
    exact run
  | [], _ :: _, _, _, hlen, _, _ | _ :: _, [], _, _, hlen, _, _ => by simp at hlen

end CoreJS
