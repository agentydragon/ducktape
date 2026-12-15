module

public import EsmSplit.CoreJS.ClassOrigin
public import EsmSplit.CoreJS.ClassParents
public import EsmSplit.CoreJS.DenseArraySpread
public import EsmSplit.CoreJS.EvaluatorFrame
public import EsmSplit.CoreJS.FactoryFrame
public import EsmSplit.CoreJS.HostPromise
public import EsmSplit.CoreJS.LinkWorld
public import EsmSplit.CoreJS.LinkedCells
public import EsmSplit.CoreJS.LinkedPivotReads
public import EsmSplit.CoreJS.Move
public import EsmSplit.CoreJS.PropertyReadFootprint
public import EsmSplit.CoreJS.ReadyCompletion
public import EsmSplit.CoreJS.RecordOrigin
public import EsmSplit.CoreJS.SetConstructorFrame
public import EsmSplit.CoreJS.StringInitializer

public section

/-! After a schedule check fails, prove selected own reads against the two
actual linked prefixes. The replacements exist only in the scheduling proof.
Unrecognized operations forget values and shapes, including aliased receivers. -/

namespace CoreJS.PrefixProjection

private def staticReceiver : Expr → Bool
  | .var _ => true
  | .get base (.str (.text _)) => staticReceiver base
  | _ => false

/-- A fixed-key path rooted in a variable, or a literal membership test. -/
def memberRead : Expr → Bool
  | .hasProp (.str (.text _)) (.var _)
  | .cond (.hasProp (.str (.text _)) (.var _)) _ _ => true
  | .get base (.str (.text _)) => staticReceiver base
  | _ => false

/-- An array literal with a spread of a resolved variable. -/
def variableSpread : Expr → Bool
  | .arr es => es.any fun | .spreadArg (.var _) => true | _ => false
  | _ => false

private def arrayReadShape : List Expr → Bool
  | [] => true
  | .arr inner :: rest => arrayReadShape inner && arrayReadShape rest
  | e :: rest => (e.allocOnly || memberRead e) && arrayReadShape rest
termination_by es => sizeOf es

/-- An object or array literal with member reads among keys and values that otherwise
only allocate: the projection may replace each read. -/
def nestedReads : Expr → Bool
  | .obj ps =>
    ps.any (fun | .init k v => memberRead k || memberRead v | _ => false) &&
      ps.all fun
        | .init k v => (k.propertyKey || memberRead k) && (v.allocOnly || memberRead v)
        | p => allocOnlyProps [p]
  | .arr es => !(Expr.arr es).allocOnly && arrayReadShape es
  | _ => false

private inductive Shape where
  | number (value : Float)
  | text (value : JSString)
  | denseStrings (values : List JSString)
  /-- Primitive fields and nested records of a record literal, keyed by name. -/
  | fields (fields : List (String × Expr)) (absent : List String)

private def OwnLiterals (fs : List (String × Expr)) (o : Obj) : Prop :=
  ∀ k e x, fs.lookup k = some e → e.literalValue? = some x →
    o.props.lookup (.str k) = some (.data x true true true)

private def OwnFields (s : State w) (fs : List (String × Expr)) (o : Obj) : Prop :=
  ∀ k e, fs.lookup k = some e → ∃ v, o.props.lookup (.str k) = some (.data v true true true) ∧
    RecordOrigin.ValueOrigin s e v

private def Shape.Holds (s : State w) : Shape → Val → Prop
  | .number x, v => v = .num x
  | .text str, v => v = .str str
  | .denseStrings values, v => ∃ a, v = .obj a ∧ s.objAt a = some (arrayObject (values.map Val.str))
  | .fields fs missing, v =>
    ∃ a o, v = .obj a ∧ s.objAt a = some o ∧ o.proto = some objectProto ∧ o.integerView = none ∧ o.proxy = none ∧
      (∀ k ∈ missing, o.props.lookup (.str k) = none) ∧ OwnFields s fs o

private theorem Shape.transport {s t : State w} {shape : Shape} (h : shape.Holds s v)
    (objects : ∀ a o, s.objAt a = some o → t.objAt a = some o) : shape.Holds t v := by
  cases shape with
  | number
  | text => exact h
  | denseStrings =>
    obtain ⟨a, value, atObj⟩ := h
    exact ⟨a, value, objects _ _ atObj⟩
  | fields =>
    obtain ⟨a, o, value, atObj, proto, noView, ordinary, absent, fields⟩ := h
    refine ⟨a, o, value, objects _ _ atObj, proto, noView, ordinary, absent, ?_⟩
    intro k e found
    obtain ⟨v, own, origin⟩ := fields k e found
    exact ⟨v, own, origin.transport objects⟩

private structure Facts where
  live : Addr → Bool
  immutable : Addr → Bool
  entries : Std.HashMap Addr Shape := {}
  nativeIteration : Bool := false
  absentKeys : List String := []
  unreplacedSet : Bool := false

/-- The linked root has been inspected for these keys. The explicit per-key
promise lets a successful opaque prefix preserve each observation. -/
private def RootFacts (keys : List String) (s : State w) : Prop :=
  ∀ k ∈ keys, s.RootOwnAbsent (.str k) ∧ (HostPromise.objectPrototypeOwnAbsent k).Satisfied w

private theorem RootFacts.transport {s t : State w} (h : RootFacts keys s)
    (keeps : ∀ o, s.objAt objectProto = some o → t.objAt objectProto = some o) : RootFacts keys t := by
  intro k mem
  obtain ⟨⟨o, atRoot, proto, noView, ordinary, absent⟩, offered⟩ := h k mem
  exact ⟨⟨o, keeps o atRoot, proto, noView, ordinary, absent⟩, offered⟩

private structure Holds (p : Facts) (s : State w) : Prop where
  live : ∀ c, p.live c = true → (s.cellAt c).isSome
  entry : ∀ c sh, p.entries[c]? = some sh → ∃ v m, s.cellAt c = some ⟨some v, m⟩ ∧ sh.Holds s v
  roots : RootFacts p.absentKeys s
  setBinding : p.unreplacedSet = true → (HostPromise.unreplacedCollection .set).Satisfied w
  native : p.nativeIteration = true → NativeArrayIteration s ∧ HostPromise.nativeArrayIteration.Satisfied w

private theorem Holds.region {s : State w} (h : Holds p s) (r : Nat) :
    Holds p { s with region := r } := by
  refine ⟨h.live, ?_, h.roots, h.setBinding, fun flag => ⟨(h.native flag).1.extend (fun _ _ h => h), (h.native flag).2⟩⟩
  intro c sh mem
  obtain ⟨v, m, cell, value⟩ := h.entry c sh mem
  exact ⟨v, m, cell, sh.transport value (fun _ _ h => h)⟩

private theorem Holds.read {s : State w} (h : Holds p s) (lk : env.vars.lookup x = some c)
    (fact : p.entries[c]? = some sh) : ∃ v, readVar env x s = .ok v s ∧ sh.Holds s v := by
  obtain ⟨v, m, bound, hs⟩ := h.entry c sh fact
  exact
    ⟨v, by
      simp only [readVar, lk, M.bind_apply, getState, bound]; rfl, hs⟩

private theorem Holds.extend {s t : State w} (h : Holds p s) (ext : Extends s t) : Holds p t :=
  ⟨fun c hc => by
      obtain ⟨b, hb⟩ := Option.isSome_iff_exists.mp (h.live c hc)
      simp [ext.cells _ _ hb],
    fun c sh mem => by
      obtain ⟨v, m, cell, value⟩ := h.entry c sh mem
      exact ⟨v, m, ext.cells _ _ cell, sh.transport value ext.objs⟩,
    h.roots.transport (ext.objs _), h.setBinding, fun flag => ⟨(h.native flag).1.extend ext.objs, (h.native flag).2⟩⟩

-- A global binding lookup can change the host's private state. The model
-- observes that state before evaluating arguments, without updating JS rows.
private theorem Holds.afterGlobalRead {s t : State w} (h : Holds p s)
    (read : readObservedRef (.binding name) s = .ok v t) : Holds p t := by
  cases observed : w.hostRef (.binding name) s.world.state with
  | none =>
    have missing : w.observeRef (.binding name) s.world.state = none := by simp [World.observeRef, observed]
    simp [readObservedRef, M.bind_apply, readHostRef_missing s missing] at read
  | some pair =>
    obtain ⟨value, state⟩ := pair
    simp only [readObservedRef, M.bind_apply, readHostRef_direct s observed] at read
    cases functionToString : (value.val == .host IntrinsicName.functionPrototypeToString) <;>
      simp only [functionToString, Bool.false_eq_true, ↓reduceIte] at read
    all_goals (
      obtain ⟨_, rfl⟩ := Res.ok.inj read
      exact ⟨h.live, h.entry, h.roots, h.setBinding, h.native⟩)

private theorem read_own {s : State w} (receiver : evalExpr (n + 1) env e s = .ok (.obj a) s)
    (atObj : s.objAt a = some o) (ordinary : o.proxy = none)
    (descriptor : o.props.lookup (.str key) = some (.data value true true true)) :
    evalExpr (n + 2) env (.get e (.str (.text key))) s = .ok value s := by
  have prop := getProp_ownData (callFn (W := w) (n + 1)) atObj ordinary descriptor
  have keyResult : evalExpr (n + 1) env (.str (.text key)) s = .ok (.str key) s := rfl
  rw [evalExpr]
  simp only [M.bind_apply, receiver, keyResult, prop]

/-- The receiver and prototype both lack this key in this prefix. A read
and its padded undefined stand-in use the same fuel at every depth. -/
private theorem read_absent_padded {s : State w} (h : Holds p s) (lk : env.vars.lookup x = some c)
    (fact : p.entries[c]? = some (.fields fs missing)) (own : key ∈ missing)
    (root : key ∈ p.absentKeys) (n : Nat) :
    evalExpr n env (.get (.var x) (.str (.text key))) s = evalExpr n env (.seq .undef .undef) s := by
  obtain ⟨_, read, a, o, rfl, atObj, proto, noView, ordinary, absent, _⟩ := h.read lk fact
  have miss : AbsentProperty s a objectProto key := ⟨⟨o, atObj, proto, noView, ordinary, absent key own⟩, (h.roots key root).1⟩
  match n with
  | 0 | 1 => rfl
  | n + 2 =>
    have base : evalExpr (n + 1) env (.var x) s = .ok (.obj a) s := read
    have name : evalExpr (n + 1) env (.str (.text key)) s = .ok (.str key) s := rfl
    rw [evalExpr]
    simp only [M.bind_apply, base, name, (miss.observe (by decide) (callFn (n + 1))).1]
    rfl

private theorem evalExpr_doublePadded {e : Expr} (lit : e.literalValue? = some v) :
    (evalExpr (n + 3) env (.seq .undef (.seq .undef e)) : M w Val) = pure v := by
  rw [evalExpr, evalExpr, pure_bind, evalExpr_paddedLiteral lit]

/-- Only normal paths continue through a prefix. A read replacement has to
agree even on failure, at the same evaluator fuel. -/
private structure ExprStep (p : Facts) (env : Env) (e : Expr) where
  replacement : Expr
  shape : Option Shape
  same : ∀ {w} n (s : State w), Holds p s → evalExpr n env e s = evalExpr n env replacement s
  result :
    ∀ {w} n (s t : State w) v,
      Holds p s → evalExpr n env e s = .ok v t → Extends s t ∧ ∀ sh, shape = some sh → sh.Holds t v

private def keep (p : Facts) (env : Env) (e : Expr) (h : e.allocOnly = true) : ExprStep p env e :=
  ⟨e, none, fun _ _ _ => rfl, by
    intro w n s t v _ run
    have preserves := allocOnly_extends (fuel := n) (env := env) (s := s) h
    change (evalExpr n env e s).Keeps s at preserves
    rw [run] at preserves
    exact ⟨preserves, by simp⟩⟩

private def found? (o : Option α) : Option ((v : α) × PLift (o = some v)) :=
  match o with
  | some v => some ⟨v, ⟨rfl⟩⟩
  | none => none

/-- Recover the key/initializer pairs of a record with static string keys. -/
private def staticRecord? :
    (ps : List PropDef) →
      Option ((fs : List (String × Expr)) × PLift (ps = fs.map RecordOrigin.property))
  | [] => some ⟨[], ⟨rfl⟩⟩
  | .init (.str (.text k)) e :: ps => do
    let ⟨fs, ⟨eq⟩⟩ ← staticRecord? ps
    return ⟨(k, e) :: fs,
        ⟨by
          rw [eq]; rfl⟩⟩
  | _ => none

mutual
/-- Admit a record fact only when it contains a statically reachable primitive.
Opening every record on a proposed path checks its distinct literal keys again. -/
private def knownField : Expr → Bool
  | .obj ps =>
    match staticRecord? ps with
    | some ⟨fs, _⟩ => knownProperty ps && decide (fs.map Prod.fst).Nodup
    | none => false
  | e => e.literalValue?.isSome
private def knownProperty : List PropDef → Bool
  | [] => false
  | .init _ v :: rest => knownField v || knownProperty rest
  | _ :: rest => knownProperty rest
end

/-- A computed key reads only a string cell. -/
private structure Key (p : Facts) (env : Env) (e : Expr) where
  text : String
  run : ∀ {w} n (s : State w), Holds p s → evalExpr (n + 1) env e s = .ok (.str text) s

private def key? (p : Facts) (env : Env) : (e : Expr) → Option (Key p env e)
  | .str (.text k) => some ⟨k, fun _ _ _ => rfl⟩
  | .var x => do
    let ⟨c, ⟨lk⟩⟩ ← found? (env.vars.lookup x)
    let ⟨.text (.text k), ⟨fact⟩⟩ ← found? (p.entries[c]?) | none
    return ⟨k, by
        intro w n s h
        obtain ⟨v, mutable, cell, equals⟩ := h.entry c _ fact
        change v = .str k at equals
        subst v
        simp only [evalExpr, readVar, lk, M.bind_apply, getState, cell]; rfl⟩
  | _ => none

private theorem literal_isLiteral {literal : Expr} (lit : literal.literalValue? = some value) :
    literal.isLiteral = true := by
  cases literal <;> simp_all [Expr.literalValue?, Expr.isLiteral]

/-- A value admitted during creation of a fresh record or array. The literal
costs the evaluator steps of the source leaf and leaves the state unchanged:
primitive literals, string reads, and paths of own data properties ending in a primitive. -/
private structure Leaf (p : Facts) (env : Env) (e : Expr) where
  literal : Expr
  value : Val
  allocs : literal.allocOnly = true
  plain : e.argument = (false, e)
  fixed : ∀ {w} n (s : State w), evalExpr n env literal s = .fuel ∨ evalExpr n env literal s = .ok value s
  same : ∀ {w} n (s : State w), Holds p s → evalExpr n env e s = evalExpr n env literal s

private def keyLeaf (p : Facts) (env : Env) (e : Expr) (plain : e.argument = (false, e)) :
    Option (Leaf p env e) := do
  let key ← key? p env e
  return ⟨.str key.text, .str key.text, rfl, plain,
    fun n _ => by cases n <;> first | exact Or.inl rfl | exact Or.inr rfl, by
    intro w n s h
    cases n with
    | zero => rfl
    | succ n => rw [key.run n s h]; rfl⟩

/-- `undefined`, `null`, a boolean or a Number stays as written. -/
private def literalLeaf (p : Facts) (env : Env) (e : Expr) (lit : e.literalValue? = some value)
    (allocs : e.allocOnly = true) (plain : e.argument = (false, e)) : Leaf p env e :=
  ⟨e, value, allocs, plain, fun n _ => by
      cases n with
      | zero => exact Or.inl rfl
      | succ n => exact Or.inr (by rw [evalExpr_literalValue lit]; rfl),
    fun _ _ _ => rfl⟩

/-- Evaluate a literal membership test against the linked receiver. An own
undefined field is present. A miss needs evidence for the prototype too. -/
private structure Membership (p : Facts) (env : Env) (key : String) (x : Name) where
  present : Bool
  run : ∀ {w} n (s : State w), Holds p s →
    evalExpr (n + 2) env (.hasProp (.str (.text key)) (.var x)) s = .ok (.bool present) s

private theorem evalMembership {key : String} {s : State w} (read : readVar env x s = .ok (.obj a) s)
    (test : hasProp (.str key) (.obj a) s = .ok (.bool b) s) (n : Nat) :
    evalExpr (n + 2) env (.hasProp (.str (.text key)) (.var x)) s = .ok (.bool b) s := by
  have name : evalExpr (n + 1) env (.str (.text key)) s = .ok (.str key) s := rfl
  have base : evalExpr (n + 1) env (.var x) s = .ok (.obj a) s := read
  rw [evalExpr]
  simp only [M.bind_apply, name, base, test]

private def membership? (p : Facts) (env : Env) (key : String) (x : Name) :
    Option (Membership p env key x) := do
  let ⟨c, ⟨lk⟩⟩ ← found? (env.vars.lookup x)
  let ⟨.fields fs missing, ⟨fact⟩⟩ ← found? (p.entries[c]?) | none
  if absent : key ∈ missing ∧ key ∈ p.absentKeys then
    return ⟨false, by
      intro w n s h
      obtain ⟨_, read, a, o, rfl, obj, proto, noView, ordinary, own, _⟩ := h.read lk fact
      have miss : AbsentProperty s a objectProto key :=
        ⟨⟨o, obj, proto, noView, ordinary, own key absent.1⟩, (h.roots key absent.2).1⟩
      exact evalMembership read (miss.observe (by decide) (callFn (n + 1))).2 n⟩
  let ⟨literal, ⟨field⟩⟩ ← found? (fs.lookup key)
  let ⟨v, ⟨lit⟩⟩ ← found? literal.literalValue?
  return ⟨true, by
    intro w n s h
    obtain ⟨_, read, a, o, rfl, obj, _, _, ordinary, _, fields⟩ := h.read lk fact
    obtain ⟨actual, own, origin⟩ := fields _ _ field
    rw [origin.literal lit] at own
    have present : hasProp (.str key) (.obj a) s = .ok (.bool true) s := by
      simp only [hasProp, M.bind_apply, show toKey (.str key) s = .ok (.str key) s from rfl, lookupProp]
      have enough := State.objectCount_pos_of_objAt obj
      cases count : s.objectCount with
      | zero => simp [count] at enough
      | succ n => simp [findProp, proxyLookup, findOnPrototype, proxyLookupStep, hostConstructorLookup,
          hostConstructorLookupStep, count, ordinary, propertyAt, obj, own, pure]
    exact evalMembership read present n⟩

/-- A receiver needs one evaluator step for its variable and one for each
own-data lookup. Running out of fuel at any hop leaves exactly the same result. -/
private def ReadsAt (s : State w) (env : Env) (e : Expr) (hops : Nat) (v : Val) : Prop :=
  ∀ n, evalExpr n env e s = if hops + 1 ≤ n then .ok v s else .fuel

private theorem ReadsAt.field {s : State w} (receiver : ReadsAt s env e hops (.obj a))
    (atObj : s.objAt a = some o) (ordinary : o.proxy = none) (own : o.props.lookup (.str key) = some (.data v true true true)) :
    ReadsAt s env (.get e (.str (.text key))) (hops + 1) v := by
  intro n
  match n with
  | 0 => rfl
  | 1 =>
    simp only [show ¬ hops + 1 + 1 ≤ 1 by omega, ite_false]
    rfl
  | n + 2 =>
    by_cases enough : hops + 1 ≤ n + 1
    · have h := read_own (by simpa only [enough, ite_true] using receiver (n + 1)) atObj ordinary own
      simpa only [Nat.succ_le_succ_iff, enough, ite_true] using h
    · have exhausted := receiver (n + 1)
      simp only [enough, ite_false] at exhausted
      rw [evalExpr]
      simp only [M.bind_apply, exhausted]
      simp only [show ¬ hops + 1 + 1 ≤ n + 2 by omega, ite_false]

private structure RecordRead (p : Facts) (env : Env) (e : Expr) where
  fields : List (String × Expr)
  hops : Nat
  run : ∀ {w} (s : State w), Holds p s → ∃ a o,
    ReadsAt s env e hops (.obj a) ∧ s.objAt a = some o ∧ o.proxy = none ∧ OwnFields s fields o

private structure FieldRead (p : Facts) (env : Env) (e : Expr) where
  initializer : Expr
  hops : Nat
  run : ∀ {w} (s : State w), Holds p s → ∃ v,
    ReadsAt s env e hops v ∧ RecordOrigin.ValueOrigin s initializer v

private def RecordRead.field? (r : RecordRead p env e) (k : String) :
    Option (FieldRead p env (.get e (.str (.text k)))) := do
  let ⟨init, ⟨found⟩⟩ ← found? (r.fields.lookup k)
  return ⟨init, r.hops + 1, by
    intro w s hs
    obtain ⟨a, o, read, atObj, ordinary, fields⟩ := r.run s hs
    obtain ⟨v, own, origin⟩ := fields k init found
    exact ⟨v, read.field atObj ordinary own, origin⟩⟩

private def recordRead? (p : Facts) (env : Env) : (e : Expr) → Option (RecordRead p env e)
  | .var x => do
    let ⟨c, ⟨lk⟩⟩ ← found? (env.vars.lookup x)
    let ⟨.fields fs _, ⟨fact⟩⟩ ← found? (p.entries[c]?) | none
    return ⟨fs, 0, by
      intro w s hs
      obtain ⟨_, read, a, o, rfl, atObj, _, _, ordinary, _, fields⟩ := hs.read lk fact
      refine ⟨a, o, ?_, atObj, ordinary, fields⟩
      intro n
      cases n with
      | zero => rfl
      | succ n => exact read⟩
  | .get base (.str (.text k)) => do
    let r ← recordRead? p env base
    let child ← r.field? k
    let ⟨.obj props, ⟨obj⟩⟩ ← found? (some child.initializer) | none
    let ⟨fs, ⟨eq⟩⟩ ← staticRecord? props
    if unique : (fs.map Prod.fst).Nodup then
      return ⟨fs, child.hops, by
        intro w s hs
        obtain ⟨v, read, origin⟩ := child.run s hs
        rw [Option.some.inj obj, eq] at origin
        obtain ⟨a, o, rfl, atObj, ordinary, fields⟩ := origin.recordFields fs unique
        exact ⟨a, o, read, atObj, ordinary, fun k e h => fields k e (lookup_mem h)⟩⟩
    else none
  | _ => none

private theorem paddedValue_allocs (literal : e.literalValue? = some v) (hops : Nat) :
    (paddedValue hops e).allocOnly = true := by
  have fits : ∀ n, (paddedValue n e).isLiteral || (paddedValue n e).padded := by
    intro n
    induction n with
    | zero => simp only [paddedValue, literal_isLiteral literal, Bool.true_or]
    | succ n ih => exact ih
  cases hops with
  | zero => cases e <;> simp_all [Expr.literalValue?, paddedValue, Expr.allocOnly]
  | succ n => exact fits n

private def ownLeaf? (p : Facts) (env : Env) (base : Expr) (k : String) :
    Option (Leaf p env (.get base (.str (.text k)))) := do
  let r ← recordRead? p env base
  let field ← r.field? k
  let ⟨v, ⟨lit⟩⟩ ← found? field.initializer.literalValue?
  return ⟨paddedValue field.hops field.initializer, v, paddedValue_allocs lit _, rfl, by
    intro w n s
    rw [evalExpr_paddedValue lit field.hops n env s]
    split <;> simp, by
    intro w n s hs
    obtain ⟨actual, read, origin⟩ := field.run s hs
    rw [read n, origin.literal lit, evalExpr_paddedValue lit field.hops n env s]⟩

private def absentLeaf? (p : Facts) (env : Env) : (base : Expr) → (k : String) →
    Option (Leaf p env (.get base (.str (.text k))))
  | .var x, key => do
    let ⟨c, ⟨lk⟩⟩ ← found? (env.vars.lookup x)
    let ⟨.fields _ missing, ⟨fact⟩⟩ ← found? (p.entries[c]?) | none
    if absent : key ∈ missing ∧ key ∈ p.absentKeys then
      return ⟨.seq .undef .undef, .undef, rfl, rfl, fun n s => by
        match n with
        | 0 | 1 => exact Or.inl rfl
        | n + 2 => exact Or.inr rfl,
        fun n _ h => read_absent_padded h lk fact absent.1 absent.2 n⟩
    else none
  | _, _ => none

private def leaf? (p : Facts) (env : Env) : (e : Expr) → Option (Leaf p env e)
  | .undef => literalLeaf p env .undef rfl rfl rfl
  | .null => literalLeaf p env .null rfl rfl rfl
  | .bool b => literalLeaf p env (.bool b) rfl rfl rfl
  | .num x => literalLeaf p env (.num x) rfl rfl rfl
  | .hasProp (.str (.text key)) (.var x) => do
    let m ← membership? p env key x
    return ⟨.seq .undef (.bool m.present), .bool m.present, rfl, rfl, fun n s => by
      match n with
      | 0 | 1 => exact Or.inl rfl
      | n + 2 => exact Or.inr rfl, fun n s h => by
      match n with
      | 0 | 1 => rfl
      | n + 2 => exact m.run n s h⟩
  | .cond (.hasProp (.str (.text key)) (.var x)) yes no => do
    let m ← membership? p env key x
    let selected := if m.present then yes else no
    let ⟨v, ⟨lit⟩⟩ ← found? selected.literalValue?
    return ⟨.seq .undef (.seq .undef selected), v, by
      change (selected.isLiteral || selected.padded) = true
      simp [literal_isLiteral lit], rfl, fun n s => by
      match n with
      | 0 | 1 | 2 => exact Or.inl rfl
      | n + 3 => exact Or.inr (by rw [evalExpr_doublePadded lit]; rfl), fun n s h => by
      match n with
      | 0 | 1 | 2 => rfl
      | n + 3 =>
        rw [evalExpr_cond, m.run n s h, evalExpr_doublePadded lit]
        change evalExpr (n + 2) env selected s = _
        rw [evalExpr_literalValue lit]⟩
  | .get base (.str (.text key)) => ownLeaf? p env base key <|> absentLeaf? p env base key
  | .str k => keyLeaf p env (.str k) rfl
  | .var x => keyLeaf p env (.var x) rfl
  | _ => none

private structure Cooked (p : Facts) (env : Env) (raw : List PropDef) where
  fields : List PropDef
  allocs : allocOnlyProps fields = true
  same :
    ∀ {w} n a (base s : State w),
      Holds p base → Extends base s → base.objAt a = none →
        evalProps n env a raw s = evalProps n env a fields s

private def cooked? (p : Facts) (env : Env) : (raw : List PropDef) → Option (Cooked p env raw)
  | [] => some ⟨[], rfl, fun _ _ _ _ _ _ _ => rfl⟩
  | .init k v :: raw => do
    let key ← leaf? p env k
    let ⟨.str (.text text), ⟨keyValue⟩⟩ ← found? (some key.value) | none
    let value ← leaf? p env v
    -- An unchanged allocation-only suffix needs no string projection.
    -- Keep its actual key conversions (including arithmetic) and fuel cost.
    let tail ← cooked? p env raw <|>
      if h : allocOnlyProps raw = true then some ⟨raw, h, fun _ _ _ _ _ _ _ => rfl⟩ else none
    if keyAlloc : key.literal.propertyKey = true then
      return ⟨.init key.literal value.literal :: tail.fields, by
          simp only [allocOnlyProps, keyAlloc, value.allocs, tail.allocs, Bool.true_and], by
          intro w fuel a base s hb ext fresh
          have hs := hb.extend ext
          cases fuel with
          | zero => rfl
          | succ n =>
            have keyAsString : toKey (.str (.text text)) s = .ok (.str text) s := rfl
            rw [evalProps, evalProps]
            simp only [M.bind_apply, key.same n s hs]
            rcases key.fixed n s with hf | hk
            · simp only [hf]
            · simp only [hk, Option.some.inj keyValue, keyAsString, value.same n s hs]
              rcases value.fixed n s with hf | hv
              · simp only [hf]
              · simp only [hv]
                cases h : createData (W := w) a (.str text) value.value s with
                | ok _ mid =>
                  have keeps : (createData (W := w) a (.str text) value.value s).Keeps base :=
                    defineOwn_keeps _ _ _ ext fresh
                  rw [h] at keeps
                  exact tail.same _ _ _ _ hb keeps fresh
                | _ => rfl⟩
    else none
  | _ => none

private theorem cookedObject {s : State w} (c : Cooked p env ps) (hs : Holds p s) (n : Nat) :
    evalExpr n env (.obj ps) s = evalExpr n env (.obj c.fields) s := by
  cases n with
  | zero => rfl
  | succ n =>
    rw [evalExpr, evalExpr]
    simp only [M.bind_apply]
    cases h : alloc (W := w) { proto := some objectProto, props := [] } s with
    | ok a mid =>
      obtain ⟨fresh, ext⟩ := alloc_ok h
      simp only [c.same n a s mid hs ext fresh]
    | _ => rfl

/-- Replacing reads in array arguments preserves the same allocation and fuel
order. A nested array extends the heap before the next element is checked. -/
private structure CookedArgs (p : Facts) (env : Env) (raw : List Expr) where
  elems : List Expr
  allocs : allocOnlyAll elems = true
  same : ∀ {w} n (s : State w), Holds p s → evalArgs n env raw s = evalArgs n env elems s

private def CookedArgs.cons {e replacement : Expr} (tail : CookedArgs p env raw)
    (plain : e.argument = (false, e)) (allocs : replacement.allocOnly = true)
    (same : ∀ {w} n (s : State w), Holds p s → evalExpr n env e s = evalExpr n env replacement s) :
    CookedArgs p env (e :: raw) :=
  ⟨replacement :: tail.elems, by
      simp only [allocOnlyAll, allocs, tail.allocs, Bool.true_and], by
      intro w fuel s hs
      cases fuel with
      | zero => rfl
      | succ n =>
        simp only [evalArgs, plain, Expr.argument_of_allocOnly allocs,
          Bool.false_eq_true, ↓reduceIte, M.bind_apply, same n s hs]
        cases done : evalExpr n env replacement s with
        | ok v next =>
          have keeps := allocOnly_extends allocs n env s
          rw [done] at keeps
          have nextHolds := hs.extend keeps
          have singleton : (pure [v] : M w (List Val)) next = .ok [v] next := rfl
          simp only [singleton, tail.same n next nextHolds]
        | _ => rfl⟩

private theorem CookedArgs.array {s : State w} (c : CookedArgs p env es)
    (hs : Holds p s) (n : Nat) :
    evalExpr n env (.arr es) s = evalExpr n env (.arr c.elems) s := by
  cases n with
  | zero => rfl
  | succ n =>
    rw [evalExpr, evalExpr]
    simp only [M.bind_apply, c.same n s hs]

private def cookedArgs? (p : Facts) (env : Env) : (raw : List Expr) → Option (CookedArgs p env raw)
  | [] => some ⟨[], rfl, fun _ _ _ => rfl⟩
  | .arr inner :: raw => do
    let tail ← cookedArgs? p env raw
    let nested ← cookedArgs? p env inner
    return tail.cons (e := .arr inner) (replacement := .arr nested.elems)
      rfl nested.allocs (fun n _ hs => nested.array hs n)
  | e :: raw => do
    let tail ← cookedArgs? p env raw
    if allocs : e.allocOnly = true then
      return tail.cons (Expr.argument_of_allocOnly allocs) allocs (fun _ _ _ => rfl)
    let value ← leaf? p env e
    return tail.cons value.plain value.allocs (fun n s hs => value.same n s hs)
termination_by raw => sizeOf raw

/-- The constructor (including a replacement supplied by the host) sees the
same arguments after the same global lookup. The proof spends the same fuel
on each own read and preserves the original construction. -/
private theorem CookedArgs.globalNew {s : State w} (c : CookedArgs p env args)
    (h : Holds p s) (n : Nat) :
    evalExpr n env (.new (.prim (.globalRef name) []) args) s =
      evalExpr n env (.new (.prim (.globalRef name) []) c.elems) s := by
  cases n with
  | zero => rfl
  | succ n =>
    cases n with
    | zero => rfl
    | succ n =>
      cases n with
      | zero => rfl
      | succ n =>
        change ((readObservedRef (.binding name) >>= fun ctor => evalArgs (n + 2) env args >>=
          fun vs => constructTarget (n + 2) ctor ctor vs) s) =
          ((readObservedRef (.binding name) >>= fun ctor => evalArgs (n + 2) env c.elems >>=
          fun vs => constructTarget (n + 2) ctor ctor vs) s)
        simp only [M.bind_apply]
        cases lookup : readObservedRef (.binding name) s with
        | ok v mid =>
          simp only [c.same (n + 2) mid (h.afterGlobalRead lookup)]
        | _ => rfl

/-- The record a projection proves, possibly after replacing key and leaf
reads by literals (`cooked?`). -/
private structure Record (p : Facts) (env : Env) (e : Expr) where
  props : List PropDef
  allocs : allocOnlyProps props = true
  same : ∀ {w} n (s : State w), Holds p s → evalExpr n env e s = evalExpr n env (.obj props) s

private def record? (p : Facts) (env : Env) (e : Expr) (ps : List PropDef) (he : e = .obj ps) :
    Option (Record p env e) :=
  match cooked? p env ps with
  | some c => some ⟨c.fields, c.allocs, fun n _ hs => he ▸ cookedObject c hs n⟩
  | none =>
    if allocs : allocOnlyProps ps = true then some ⟨ps, allocs, fun _ _ _ => by rw [he]⟩ else none

/-- Substitute only initialized Number cells. The proof expression retains
the operator tree and its fuel cost; the recorded result is available to a
subsequent declaration in this same prefix. -/
private structure Numeric (p : Facts) (env : Env) (e : Expr) where
  value : Float
  closed : Expr
  same : ∀ {w} n (s : State w), Holds p s → evalExpr n env e s = evalExpr n env closed s
  evaluates :
    ∀ {w} n,
      (evalExpr n env closed : M w Val) = outOfFuel ∨
        evalExpr (W := w) n env closed = pure (.num value)

private def numberLeaf (p : Facts) (env : Env) (e : Expr) (x : Float)
    (read : ∀ {w} n (s : State w), Holds p s → evalExpr n env e s = evalExpr n env (.num x) s) :
    Numeric p env e :=
  ⟨x, .num x, @read, by
    intro w n;
    cases n <;>
      first
      | exact Or.inl rfl
      | exact Or.inr rfl⟩

private def numeric? (p : Facts) (env : Env) : (e : Expr) → Option (Numeric p env e)
  | .num x => some (numberLeaf p env _ x (fun _ _ _ => rfl))
  | .var x => do
    let ⟨c, ⟨lk⟩⟩ ← found? (env.vars.lookup x)
    let ⟨.number value, ⟨fact⟩⟩ ← found? (p.entries[c]?) | none
    return numberLeaf p env _ value
        (by
          intro w n s hs
          cases n with
          | zero => rfl
          | succ =>
            obtain ⟨v, read, hv⟩ := hs.read lk fact
            change v = .num value at hv
            subst v; exact read)
  | .binary op left right => do
    guard op.numberArithmetic
    let a ← numeric? p env left
    let b ← numeric? p env right
    match hb : binop op (.num a.value) (.num b.value) with
    | .ok (.num value) =>
      return ⟨value, .binary op a.closed b.closed, by
          intro w n s hs
          cases n with
          | zero => rfl
          | succ n =>
            simp only [evalExpr, M.bind_apply, a.same n s hs]
            rcases a.evaluates (w := w) n with hf | ha
            · rw [hf]; rfl
            · have pureAt : (pure (.num a.value) : M w Val) s = .ok (.num a.value) s := rfl
              simp only [ha, pureAt, b.same n s hs],
          by
          intro w n
          cases n with
          | zero => exact Or.inl rfl
          | succ n =>
            rw [evalExpr]
            rcases a.evaluates (w := w) n with hf | ha
            · rw [hf]; exact Or.inl rfl
            rw [ha, pure_bind]
            rcases b.evaluates (w := w) n with hf | hy
            · rw [hf]; exact Or.inl rfl
            rw [hy, pure_bind, applyBinary, if_neg (by exact Bool.false_ne_true), binop_numericResult hb w.hostObject]
            exact Or.inr rfl⟩
    | _ =>
      none
  | _ => none

private def Numeric.step (a : Numeric p env e) : ExprStep p env e :=
  ⟨a.closed, some (.number a.value), a.same, by
    intro w n s t v hs run
    rw [a.same n s hs] at run
    rcases a.evaluates (w := w) n with hf | hv
    · rw [hf] at run; cases run
    · rw [hv] at run; cases run
      exact
        ⟨Extends.refl _, fun _ h => by
          cases h; rfl⟩⟩

/-- Substitute only immutable string cells established by this linked prefix. -/
private def stringKey? (p : Facts) (env : Env) (x : Name) : Option (Key p env (.var x)) := do
  let c ← env.vars.lookup x
  guard (p.immutable c)
  key? p env (.var x)

/-- A prefix discharges the lexical-cell premises of a string initializer once.
Exact projection uses its depth to match exhaustion. Above that depth a string
literal has the same result directly. -/
private structure LinkedString (p : Facts) (env : Env) (e : Expr) where
  text : JSString
  depth : Nat
  run : ∀ {w} n (s : State w), Holds p s →
    evalExpr n env e s = if depth ≤ n then .ok (.str text) s else .fuel

private def linkedString? (p : Facts) (env : Env) (e : Expr) : Option (LinkedString p env e) := do
  let known := fun x => (stringKey? p env x).map (fun k => JSString.text k.text)
  let a ← stringInitializer? known e
  return ⟨a.text, a.depth, fun n s hs => a.run env s (fun x v hv => by
    obtain ⟨k, _, rfl⟩ := Option.map_eq_some_iff.mp hv
    exact k.run 0 s hs) n⟩

private def LinkedString.original (a : LinkedString p env e) : ExprStep p env e :=
  ⟨e, some (.text a.text), fun _ _ _ => rfl, by
    intro w n s t v hs ok
    rw [a.run n s hs] at ok
    split at ok
    · cases ok
      exact ⟨Extends.refl _, fun sh h => by cases h; rfl⟩
    · contradiction⟩

private def stringStep? (p : Facts) (env : Env) (e : Expr) : Option (ExprStep p env e) := do
  let a ← linkedString? p env e
  match eq : a.depth with
  | 0 => none
  | depth + 1 =>
    return { a.original with
      replacement := paddedString depth a.text
      same := by
        intro w n s hs
        rw [a.run n s hs, eq, evalExpr_paddedString] }

private def stringArgument (n : Nat) (env : Env) (e : Expr) : M W (List Val) := do
  let (spread, operand) := e.argument
  let v ← evalExpr n env operand
  if spread then iteratorValues n (callFn n) v else pure [v]

private structure StringArgument (p : Facts) (env : Env) (e : Expr) where
  values : List JSString
  depth : Nat
  run : ∀ {w} n (s : State w), Holds p s → stringArgument n env e s =
    if depth ≤ n then .ok (values.map Val.str) s else .fuel

private def stringArgument? (p : Facts) (env : Env) : (e : Expr) → Option (StringArgument p env e)
  | .str text => some ⟨[text], 1, fun n _ _ => by cases n <;> rfl⟩
  | .spreadArg (.var x) => do
    let ⟨c, ⟨lk⟩⟩ ← found? (env.vars.lookup x)
    let ⟨.denseStrings values, ⟨fact⟩⟩ ← found? (p.entries[c]?) | none
    let snapshot ← denseStringSnapshot? (arrayObject (values.map Val.str))
    if native : p.nativeIteration then
      return ⟨snapshot.texts, snapshot.texts.length + 1, by
        intro w n s hs
        obtain ⟨_, read, a, rfl, atObj⟩ := hs.read lk fact
        cases n with
        | zero => rfl
        | succ n =>
          change (readVar env x >>= iteratorValues (n + 1) (callFn (n + 1))) s = _
          simp only [M.bind_apply, read]
          exact snapshot.iterate atObj (hs.native native).1 (callFn (n + 1)) (n + 1)⟩
    else none
  | _ => none

private structure StringArguments (p : Facts) (env : Env) (es : List Expr) where
  values : List JSString
  depth : Nat
  run : ∀ {w} n (s : State w), Holds p s → evalArgs n env es s =
    if depth ≤ n then .ok (values.map Val.str) s else .fuel

private def StringArguments.empty (p : Facts) (env : Env) : StringArguments p env [] :=
  ⟨[], 1, fun n _ _ => by cases n <;> rfl⟩

private def StringArguments.cons {p : Facts} {env : Env} {e : Expr} {es : List Expr}
    (head : StringArgument p env e) (tail : StringArguments p env es) : StringArguments p env (e :: es) :=
  ⟨head.values ++ tail.values, max head.depth tail.depth + 1, by
    intro w n s hs
    cases n with
    | zero => rfl
    | succ n =>
      have eq : evalArgs (n + 1) env (e :: es) =
          (stringArgument n env e >>= fun values => (values ++ ·) <$> evalArgs n env es : M w (List Val)) := by
        simp only [evalArgs, stringArgument, bind_assoc]
        apply M.bind_congr rfl
        intro v
        by_cases spread : e.argument.1 = true <;> simp only [spread, ↓reduceIte] <;> rfl
      rw [eq, M.bind_apply, head.run n s hs]
      simp only [List.map_append, Nat.add_le_add_iff_right, Nat.max_le]
      by_cases hx : head.depth ≤ n
      · simp only [hx, ↓reduceIte, true_and]
        change (evalArgs n env es >>= fun vs => pure (head.values.map Val.str ++ vs)) s = _
        rw [M.bind_apply, tail.run n s hs]
        by_cases enough : tail.depth ≤ n <;> simp only [enough, ↓reduceIte] <;> rfl
      · simp [hx]⟩

private def stringArguments? (p : Facts) (env : Env) : (es : List Expr) → Option (StringArguments p env es)
  | [] => some (.empty p env)
  | e :: es => return StringArguments.cons (← stringArgument? p env e) (← stringArguments? p env es)

private def literalStringArgs (p : Facts) (env : Env) :
    (values : List JSString) → { a : StringArguments p env (values.map Expr.str) //
      a.values = values ∧ a.depth = values.length + 1 }
  | [] => ⟨.empty p env, rfl, rfl⟩
  | text :: rest =>
    let ⟨tail, same, depth⟩ := literalStringArgs p env rest
    let head : StringArgument p env (.str text) := ⟨[text], 1, fun n _ _ => by cases n <;> rfl⟩
    ⟨StringArguments.cons head tail, by simp [StringArguments.cons, head, same],
      by simp [StringArguments.cons, head, depth]⟩

private def StringArguments.withPadding {p : Facts} {env : Env} {es : List Expr}
    (a : StringArguments p env es) (text : JSString) (pad : Nat) :
    StringArguments p env (paddedString pad text :: es) :=
  let head : StringArgument p env (paddedString pad text) := ⟨[text], pad + 1, by
    intro w n s _
    have ordinary : (paddedString pad text).argument = (false, paddedString pad text) := by
      cases pad <;> rfl
    simp only [stringArgument, ordinary, Bool.false_eq_true, ↓reduceIte, M.bind_apply, evalExpr_paddedString]
    by_cases enough : pad + 1 ≤ n <;> simp only [enough, ↓reduceIte] <;> rfl⟩
  StringArguments.cons head a

private theorem evalStringArray {p : Facts} {env : Env} {es : List Expr} {w : World}
    (a : StringArguments p env es) (s : State w) (hs : Holds p s) (n : Nat) :
    evalExpr n env (.arr es) s =
      if a.depth + 1 ≤ n then (.obj <$> alloc (arrayObject (a.values.map Val.str)) : M w Val) s else .fuel := by
  cases n with
  | zero => rfl
  | succ n =>
    simp only [evalExpr, M.bind_apply, a.run n s hs, Nat.add_le_add_iff_right]
    by_cases enough : a.depth ≤ n <;> simp only [enough, ↓reduceIte] <;> rfl

private def denseArrayStep (p : Facts) (env : Env) {es : List Expr} (a : StringArguments p env es)
    (replacement : Expr) (same : ∀ {w} n (s : State w), Holds p s →
      evalExpr n env (.arr es) s = evalExpr n env replacement s) : ExprStep p env (.arr es) :=
  ⟨replacement, some (.denseStrings a.values), same, by
    intro w n s t v hs run
    rw [evalStringArray a s hs n] at run
    split at run
    · obtain ⟨addr, mid, allocates, result⟩ := bind_ok run
      cases result
      exact ⟨(alloc_ok allocates).2, by
        intro sh eq
        cases eq
        exact ⟨addr, rfl, alloc_objAt allocates⟩⟩
    · contradiction⟩

private def denseArray? (p : Facts) (env : Env) (es : List Expr) : Option (ExprStep p env (.arr es)) := do
  let a ← stringArguments? p env es
  if !(Expr.arr es).allocOnly then
    let ⟨.cons text rest, ⟨listEq⟩⟩ ← found? (some a.values) | none
    let ⟨tail, tailValues, tailDepth⟩ := literalStringArgs p env rest
    let pad := a.depth - 2
    let flat := tail.withPadding text pad
    if fits : rest.length + 2 ≤ a.depth then
      return denseArrayStep p env a (.arr (paddedString pad text :: rest.map Expr.str)) (by
        intro w n s hs
        rw [evalStringArray a s hs n, evalStringArray flat s hs n]
        have depths : flat.depth = a.depth := by
          change max (pad + 1) tail.depth + 1 = a.depth
          rw [tailDepth, Nat.max_eq_left (by omega)]
          omega
        have values : flat.values = a.values := by
          change [text] ++ tail.values = a.values
          simpa [tailValues] using (Option.some.inj listEq).symm
        simp only [depths, values])
    else none
  else
    some (denseArrayStep p env a (.arr es) fun _ _ _ => rfl)

private def infer? (p : Facts) (env : Env) (e : Expr) : Option (ExprStep p env e) := do
  match he : e with
  | .binary .add .. | .unary .toString _ =>
    if let some str := stringStep? p env e then return str
    return (← numeric? p env e).step
  | .num _ | .binary .. =>
    return (← numeric? p env e).step
  | .str (.text text) =>
    return ⟨e, some (.text text), fun _ _ _ => rfl, by
        intro w n s t v _ run
        rw [he] at run
        cases n with
        | zero => cases run
        | succ =>
          cases run;
          exact
            ⟨Extends.refl _, fun _ h => by
              cases h; rfl⟩⟩
  | .var x =>
    let ⟨c, ⟨lk⟩⟩ ← found? (env.vars.lookup x)
    let ⟨sh, ⟨fact⟩⟩ ← found? (p.entries[c]?)
    return ⟨e, some sh, fun _ _ _ => rfl, by
        intro w n s t v hs run
        rw [he] at run
        cases n with
        | zero => cases run
        | succ =>
          obtain ⟨value, read, hv⟩ := hs.read lk fact
          change readVar env x s = .ok v t at run
          rw [read] at run
          cases run
          exact
            ⟨Extends.refl _, fun _ h => by
              cases h; exact hv⟩⟩
  | .obj ps =>
    let r ← record? p env e ps he
    let basic := keep p env (.obj r.props) r.allocs
    if let some ⟨fs, ⟨eq⟩⟩ := staticRecord? r.props then
      let known := fs.filter (knownField ·.2)
      let missing := p.absentKeys.filter fun key => decide (key ∉ fs.map Prod.fst)
      if fresh : (fs.map Prod.fst).Nodup ∧ (!known.isEmpty || !missing.isEmpty) then
        return ⟨.obj r.props, some (.fields known missing), r.same, by
            intro w n s t v hs run
            rw [r.same n s hs] at run
            refine ⟨(basic.result n s t v hs run).1, ?_⟩
            intro sh shapeEq
            cases shapeEq
            have allocs := RecordOrigin.property_allocs (by rw [← eq]; exact r.allocs)
            rw [eq] at run
            obtain ⟨a, o, rfl, _, _, obj, proto, noView, ordinary, absent, fields⟩ := RecordOrigin.literalRecord_origin fs fresh.1 allocs run
            refine ⟨a, o, rfl, obj, proto, noView, ordinary, ?_, ?_⟩
            · intro k hk
              exact absent k (of_decide_eq_true (List.mem_filter.mp hk).2)
            · intro k e found
              have member := (List.mem_filter.mp (lookup_mem found)).1
              obtain ⟨value, descriptor, evaluated⟩ := fields k e member
              exact ⟨value, descriptor, evaluated.origin (allocs _ member) (fun _ _ _ h => h)⟩⟩
    return ⟨.obj r.props, none, r.same, by
        intro w n s t v hs run
        rw [r.same n s hs] at run
        exact ⟨(basic.result n s t v hs run).1, by simp⟩⟩
  | .new (.prim (.globalRef "Set") []) args =>
    if stable : p.unreplacedSet = true then
      let cooked ← cookedArgs? p env args
      return ⟨e, none, fun _ _ _ => rfl, by
        intro w n s t v hs run
        rw [he] at run
        refine ⟨intrinsicSet_extends (hs.setBinding stable) (fun m vs mid evaluated => ?_) run, by simp⟩
        rw [cooked.same m s hs] at evaluated
        have keeps := (allocOnly_keeps m).2.1 env cooked.elems s s cooked.allocs (Extends.refl s)
        rw [evaluated] at keeps
        exact keeps⟩
    else none
  | .arr es =>
    if p.nativeIteration then
      if let some checked := denseArray? p env es then
        return he ▸ checked
    -- An allocation-only array stays as written (`keep`); only reads need cooking.
    guard !(Expr.arr es).allocOnly
    let c ← cookedArgs? p env es
    have same {w} n (s : State w) (hs : Holds p s) :
        evalExpr n env e s = evalExpr n env (.arr c.elems) s :=
      he ▸ c.array hs n
    let basic := keep p env (.arr c.elems) c.allocs
    return ⟨.arr c.elems, none, @same, by
        intro w n s t v hs run
        rw [same n s hs] at run
        exact ⟨(basic.result n s t v hs run).1, by simp⟩⟩
  | .hasProp (.str (.text _)) (.var _)
  | .cond (.hasProp (.str (.text _)) (.var _)) _ _
  | .get _ (.str (.text _)) =>
    let read ← leaf? p env e
    return ⟨read.literal, none, fun n s h => read.same n s h, by
        intro w n s t v h run
        rw [read.same n s h] at run
        rcases read.fixed n s with hf | hv
        · rw [hf] at run; cases run
        · rw [hv] at run; cases run; exact ⟨Extends.refl _, by simp⟩⟩
  | _ =>
    pure ()
  none

private def expr? (p : Facts) (env : Env) (e : Expr) :=
  infer? p env e <|> if h : e.allocOnly = true then some (keep p env e h) else none

/-- One fact per linked cell. A new declaration replaces or invalidates
the fact for its own cell without evicting unrelated bindings. -/
private def updated (p : Facts) (c : Addr) (info : Option Shape) : Facts :=
  { p with entries := match info with
      | some sh => p.entries.insert c sh
      | none => p.entries.erase c }

private theorem updated_lookup (p : Facts) (c d : Addr) (info : Option Shape) :
    (updated p c info).entries[d]? = if d = c then info else p.entries[d]? := by
  cases info <;> simp only [updated, Std.HashMap.getElem?_insert, Std.HashMap.getElem?_erase,
    beq_iff_eq] <;> grind

private def assignDecl (env : Env) (kind : DeclKind) (x : Name) (value : Val) : M w Unit :=
  match kind with
  | .var => writeVar env x value
  | _ => initVar env x value

private theorem execDecl (env : Env) (kind : DeclKind) (x : Name) (e : Expr) (n : Nat) :
    (execStmt (n + 1) env (.decl kind x e) : M w Flow) =
      (do
        assignDecl env kind x (← evalExpr n env e);
        pure .normal) := by
  cases kind <;> rfl

private theorem assigned {s t : State w} {env : Env} {x : Name} {value : Val} {c : Addr}
    (lk : env.vars.lookup x = some c) (kind : DeclKind)
    (run : assignDecl env kind x value s = .ok () t) :
    t = s.assign c value ∧ (kind = .var → (s.cellAt c).isSome) := by
  cases kind with
  | let_
  | «const» =>
    simp only [assignDecl, initVar, lk] at run
    cases run; exact ⟨rfl, by simp⟩
  | var =>
    simp only [assignDecl, writeVar, lk, M.bind_apply, getState] at run
    cases hb : s.cellAt c with
    | none => simp [hb, throwErr, throwVal] at run
    | some b =>
      obtain ⟨v, m⟩ := b
      cases v <;> cases m <;> simp only [hb] at run
      all_goals
        first
        | cases run; exact ⟨rfl, by simp⟩
        | contradiction

private structure Step (p : Facts) (u : LinkedUnit) (minimum : Nat := 0) where
  stmt : Stmt
  after : Facts
  same : ∀ {w} n (s : State w), Holds p s → minimum ≤ n → execStmt n u.env u.stmt s = execStmt n u.env stmt s
  post : ∀ {w} n (s t : State w) f, s.region = u.id + 1 → Holds p s →
    execStmt n u.env u.stmt s = .ok f t → Holds after t

private def forgetEntries (p : Facts) (u : LinkedUnit) : Step p u :=
  ⟨u.stmt, { p with entries := {} }, fun _ _ _ _ => rfl, by
    intro w n s t f active hs run
    have keeps := execStmt_preservesLiveAndSealed n u.env u.stmt s
    rw [run] at keeps
    refine ⟨fun c hc => keeps.1 c (hs.live c hc), by simp, ?_, hs.setBinding, ?_⟩
    · intro k mem
      obtain ⟨absent, offered⟩ := hs.roots k mem
      have nonzero : s.region ≠ 0 := by omega
      have kept := execStmt_preservesRootOwnAbsent n u.env u.stmt s nonzero offered absent
      rw [run] at kept
      exact ⟨kept, offered⟩
    intro enabled
    obtain ⟨native, seals⟩ := hs.native enabled
    refine ⟨native.ofProps (keeps.2 arrayProto ?_ ?_) (keeps.2 arrayIteratorProto ?_ ?_), seals⟩
    · change 0 ≠ s.region
      omega
    · show w.sealedBy arrayProto ≠ none
      simp [seals.1]
    · change 0 ≠ s.region
      omega
    · show w.sealedBy arrayIteratorProto ≠ none
      simp [seals.2]⟩

private def declStep (p : Facts) (id : Nat) (env : Env) (kind : DeclKind) (x : Name) (e : Expr)
    (c : Addr) (lk : env.vars.lookup x = some c) (ex : ExprStep p env e) :
    Step p ⟨id, .decl kind x e, env⟩ :=
  let info := if kind == .var || p.live c then ex.shape else none
  ⟨.decl kind x ex.replacement, updated p c info, by
    intro w n s h _
    cases n with
    | zero => rfl
    | succ
      n =>
      change execStmt _ env (.decl kind x e) s = execStmt _ env (.decl kind x ex.replacement) s
      simp only [execDecl, M.bind_apply, ex.same n s h],
    by
    intro w n s t f _ hs run
    cases n with
    | zero => cases run
    | succ
      n =>
      rw [show execStmt (W := w) (n + 1) env (.decl kind x e) = _ from execDecl ..] at run
      obtain ⟨v, mid, he, rest⟩ := bind_ok run
      obtain ⟨_, u, hw, hf⟩ := bind_ok rest
      cases hf
      obtain ⟨ext, described⟩ := ex.result n s mid v hs he
      obtain ⟨rfl, varExists⟩ := assigned lk kind hw
      constructor
      · intro d hd
        obtain ⟨b, hb⟩ := Option.isSome_iff_exists.mp (hs.live d hd)
        by_cases eq : d = c
        · subst d; simp [State.cellAt_assign_self, ext.cells _ _ hb]
        · simp [State.cellAt_assign_other _ _ _ _ eq, ext.cells _ _ hb]
      · intro d sh mem
        rw [updated_lookup] at mem
        split at mem
        · rename_i same
          subst c
          cases hk : kind == .var || p.live d with
          | false => simp [info, hk] at mem
          | true =>
              have shapeEq : ex.shape = some sh := by simpa [info, hk] using mem
              have present : (mid.cellAt d).isSome := by
                change (kind == .var || p.live d) = true at hk
                simp only [Bool.or_eq_true] at hk
                rcases hk with hv | live
                · exact varExists (beq_iff_eq.mp hv)
                · obtain ⟨b, hb⟩ := Option.isSome_iff_exists.mp (hs.live d live)
                  simp [ext.cells _ _ hb]
              obtain ⟨b, hb⟩ := Option.isSome_iff_exists.mp present
              exact
                ⟨v, b.mutable, by simp [State.cellAt_assign_self, hb],
                  sh.transport (described sh shapeEq) (fun _ _ h => h)⟩
        · rename_i different
          obtain ⟨val, m, binding, witness⟩ := hs.entry _ _ mem
          exact
            ⟨val, m, by
              simpa only [State.cellAt_assign_other _ _ _ _ different] using
                ext.cells _ _ binding,
              sh.transport witness (fun a o ho => ext.objs a o ho)⟩
      · exact hs.roots.transport (ext.objs _)
      · exact hs.setBinding
      · intro flag
        exact ⟨(hs.native flag).1.extend ext.objs, (hs.native flag).2⟩⟩

private def step (p : Facts) (recordPivots : Std.HashSet Nat) : (u : LinkedUnit) → Step p u
  | ⟨id, .decl kind x e, env⟩ =>
    match h : env.vars.lookup x, expr? p env e with
    | some c, some ex =>
      -- Retained records can establish facts for later reads without moving.
      -- One prefix may know their fields when the other does not. A record
      -- reading `o.k` cannot run ahead as written, so it is replaced.
      let use :=
        if (e matches .obj _) && e.allocOnly && !recordPivots.contains id then
          { ex with
            replacement := e, same := fun _ _ _ => rfl }
        else ex
      declStep p id env kind x e c h use
    | _, _ => forgetEntries p _
  | ⟨_, .expr e, env⟩ =>
    match expr? p env e with
    | some ex =>
      ⟨.expr e, p, fun _ _ _ _ => rfl, by
        intro w n s t f _ hs run
        cases n with
        | zero => cases run
        | succ n =>
          obtain ⟨v, mid, he, hf⟩ := bind_ok run
          cases hf
          have ext := (ex.result n s t v hs he).1
          constructor
          · intro a ha
            obtain ⟨b, hb⟩ := Option.isSome_iff_exists.mp (hs.live _ ha)
            simp [ext.cells _ _ hb]
          · intro a sh ha
            obtain ⟨v, m, hb, hv⟩ := hs.entry _ _ ha
            exact ⟨v, m, ext.cells _ _ hb, sh.transport hv ext.objs⟩
          · exact hs.roots.transport (ext.objs _)
          · exact hs.setBinding
          · intro flag
            exact ⟨(hs.native flag).1.extend ext.objs, (hs.native flag).2⟩⟩
    | none => forgetEntries p _
  | u =>
    if idle : u.stmt.inert = true then
      ⟨u.stmt, p, fun _ _ _ _ => rfl, by
        intro w n s t f _ hs run
        cases n with
        | zero => cases run
        | succ n =>
          rw [execStmt_inert idle n s] at run
          cases run
          exact hs⟩
    else forgetEntries p u

/-- Lift expression equivalence above a sufficient bound through a declaration.
Facts for following units still come from successful executions of the original. -/
private def declAbove {id : Nat} {p : Facts} {env : Env} {kind : DeclKind} {x : Name} {e : Expr}
    (original : Step p ⟨id, .decl kind x e, env⟩) (replacement : Expr) (minimum : Nat)
    (same : ∀ {w} n (s : State w), Holds p s → minimum ≤ n →
      evalExpr n env e s = evalExpr n env replacement s) :
    Step p ⟨id, .decl kind x e, env⟩ (minimum + 1) :=
  ⟨.decl kind x replacement, original.after, by
    intro w n s hs enough
    cases n with
    | zero => omega
    | succ n =>
      change execStmt _ env (.decl kind x e) s = execStmt _ env (.decl kind x replacement) s
      simp only [execDecl, M.bind_apply, same n s hs (by omega)], original.post⟩

/-- Both initializer rules use unpadded literals in the sufficient-fuel pass. -/
private def initializerAbove? (p : Facts) :
    (u : LinkedUnit) → Option ((n : Nat) ×' Step p u n)
  | ⟨id, .decl kind x (.arr es), env⟩ => do
    guard (p.nativeIteration && variableSpread (.arr es))
    let ⟨c, ⟨lk⟩⟩ ← found? (env.vars.lookup x)
    let a ← stringArguments? p env es
    let ⟨flat, values, _⟩ := literalStringArgs p env a.values
    let source := denseArrayStep p env a (.arr es) fun _ _ _ => rfl
    let step := declStep p id env kind x _ c lk source
    return ⟨_, declAbove step (.arr (a.values.map Expr.str)) (max a.depth flat.depth + 1) (by
      intro w n s hs enough
      have left : a.depth + 1 ≤ n := by omega
      have right : flat.depth + 1 ≤ n := by omega
      simp only [evalStringArray a s hs, evalStringArray flat s hs, left, right, ↓reduceIte, values])⟩
  | ⟨id, .decl kind x e, env⟩ => do
    guard (e matches .binary .add .. | .unary .toString _)
    let a ← linkedString? p env e
    let ⟨c, ⟨lk⟩⟩ ← found? (env.vars.lookup x)
    let step := declStep p id env kind x _ c lk a.original
    return ⟨_, declAbove step (.str a.text) (max a.depth 1) (by
      intro w n s hs enough
      have left : a.depth ≤ n := by omega
      cases n with
      | zero => omega
      | succ n => simp only [a.run _ s hs, left, ↓reduceIte]; rfl)⟩
  | _ => none

private def projectionStep (bounded : Bool) (p : Facts) (recordPivots : Std.HashSet Nat)
    (u : LinkedUnit) : (bound : Nat) ×' Step p u (if bounded then bound else 0) :=
  if enabled : bounded then
    match initializerAbove? p u with
    | some ⟨bound, checked⟩ => ⟨bound, by simpa [enabled] using checked⟩
    | none => ⟨0, by simpa using step p recordPivots u⟩
  else ⟨0, by simpa using step p recordPivots u⟩

/-- A one-hop record fact only depends on its binding and its record object.
The region equality is what allows both to survive the same isolated step. -/
private def LocalRecord (c : Addr) (fs : List (String × Expr)) (s : State w) : Prop :=
  ∃ a o m, s.cellAt c = some ⟨some (.obj a), m⟩ ∧ a.region = c.region ∧
    s.objAt a = some o ∧ o.proto = some objectProto ∧ o.integerView = none ∧ o.proxy = none ∧ OwnLiterals fs o

private theorem LocalRecord.transfer (h : LocalRecord c fs s)
    (heap : t.heap[c.region]? = s.heap[c.region]?) (cells : t.cells[c.region]? = s.cells[c.region]?) :
    LocalRecord c fs t := by
  obtain ⟨a, o, m, bound, same, obj, proto, noView, ordinary, own⟩ := h
  exact ⟨a, o, m, by simpa only [State.cellAt, cells] using bound, same,
    by simpa only [State.objAt, same, heap] using obj, proto, noView, ordinary, own⟩

private theorem localRecord_created {id : Nat} {env : Env} {s t : State w} {c : Addr} (fs : List (String × Expr)) (distinct : (fs.map Prod.fst).Nodup)
    (allocs : allocOnlyProps (fs.map RecordOrigin.property) = true) (bound : env.vars.lookup name = some c)
    (region : id + 1 = c.region) (present : s.cellAt c = some b)
    (run : runUnit n env id (.decl kind name (.obj (fs.map RecordOrigin.property))) s = .ok f t) :
    LocalRecord c fs t := by
  obtain ⟨mid, executed, rfl⟩ := runUnit_ok run
  cases n with
  | zero => cases executed
  | succ n =>
    rw [execDecl] at executed
    obtain ⟨v, evaluated, eval, rest⟩ := bind_ok executed
    obtain ⟨_, assignedState, assign, done_⟩ := bind_ok rest
    cases done_
    obtain ⟨rfl, _⟩ := assigned bound kind assign
    obtain ⟨a, o, rfl, place, _, obj, proto, noView, ordinary, _, fields⟩ :=
      RecordOrigin.literalRecord_origin fs distinct (RecordOrigin.property_allocs allocs) eval
    have base := (allocOnly_keeps n).1 env (.obj (fs.map RecordOrigin.property))
      { s with region := id + 1 } _ allocs (Extends.refl _)
    rw [eval] at base
    refine ⟨a, o, b.mutable, ?_, place.trans region, obj, proto, noView, ordinary, ?_⟩
    · change (evaluated.assign c (.obj a)).cellAt c = _
      simp [State.cellAt_assign_self, base.cells c b present]
    · intro k e x found lit
      obtain ⟨value, descriptor, evaluated⟩ := fields k e (lookup_mem found)
      simpa only [evaluated.literal lit] using descriptor

private def ClassBindingsAt (bases : List Addr) (s : State w) : Prop :=
  ∀ c ∈ bases, ClassBinding c s

def FactoryAt (factory : Option FactoryBinding) (s : State w) : Prop :=
  match factory with
  | none => True
  | some f => f.Holds s

private def FactoryAway (factory : Option FactoryBinding) (r : Nat) : Prop :=
  match factory with
  | none => True
  | some f => f.cell.region ≠ r ∧ f.addr.region ≠ r

private instance (factory : Option FactoryBinding) (r : Nat) : Decidable (FactoryAway factory r) := by
  cases factory <;> unfold FactoryAway <;> infer_instance

private theorem FactoryAt.transferExcept {factory : Option FactoryBinding} {r : Nat} {s t : State w}
    (known : FactoryAt factory s) (away : FactoryAway factory r)
    (rows : ∀ q, q ≠ r → t.heap[q]? = s.heap[q]? ∧ t.cells[q]? = s.cells[q]?) : FactoryAt factory t := by
  cases factory with
  | none => trivial
  | some f => exact f.transfer known (rows _ away.1).2 (rows _ away.2).1

/-- The watched record can have incoming pointers from excluded regions.
Only the regions reachable by an executing unit need a frame. -/
private inductive Watch where
  | off
  | pending (cell : Addr) (binding : Binding)
  | record (cell : Addr) (fields : List (String × Expr)) (primitives : ∀ f ∈ fields, f.2.literalValue?.isSome)
      (bases : List Addr)

private def Watch.Holds (allowed : Nat → Bool) (factory : Option FactoryBinding) (s : State w) : Watch → Prop
  | .off => True
  | .pending c b =>
    Access [] (fun node => allowed node.addr.region = true) s ∧ s.cellAt c = some b ∧ FactoryAt factory s
  | .record c fs _ bases =>
    Access [] (fun node => allowed node.addr.region = true) s ∧ LocalRecord c fs s ∧
      ClassBindingsAt bases s ∧ FactoryAt factory s

open LinkedBehavior in
private def watchRows? (allowed : Nat → Bool) (r : Nat) (u : PreparedUnit) :
    Option (PLift (∀ {w} n (s t : State w) f,
      Access [] (fun node => allowed node.addr.region = true) s →
      runUnit n u.unit.env u.unit.id u.unit.stmt s = .ok f t →
      Access [] (fun node => allowed node.addr.region = true) t ∧
        t.heap[r]? = s.heap[r]? ∧ t.cells[r]? = s.cells[r]?)) := do
  if inert : u.unit.stmt.inert = true then
    return ⟨by
      intro w n s t f access run
      obtain ⟨mid, step, rfl⟩ := runUnit_ok run
      cases n with
      | zero => cases step
      | succ n =>
        rw [execStmt_inert inert n] at step
        cases step
        exact ⟨Access.withRegion access 0, rfl, rfl⟩⟩
  if localRegion : u.unit.id + 1 ≠ r ∧ allowed (u.unit.id + 1) = false then
    if let some ⟨owns⟩ := ownsRegion? u.unit then
      return ⟨by
        intro w n s t f access run
        have rows := owns.rowsIn access (fun node good eq => by
          rw [eq, localRegion.2] at good
          contradiction) run
        exact ⟨rows.1, rows.2 r localRegion.1.symm⟩⟩
  if valid : allowed r = false ∧ allowed 0 = true ∧ allowed (u.unit.id + 1) = true ∧
      u.nodes.get.all (fun node => allowed node.addr.region) = true then
    return ⟨by
      intro w n s t f access run
      let A (node : HeapNode) := allowed node.addr.region = true
      have away : Away r (fun _ => False) A := by
        refine ⟨fun node safe eq => ?_, fun _ _ bad => bad⟩
        change allowed node.addr.region = true at safe
        rw [eq, valid.1] at safe
        contradiction
      have accepted : Admits A (u.unit.id + 1) := by
        intro a eq
        exact ⟨by simpa [A, HeapNode.addr, eq] using valid.2.2.1,
          by simpa [A, HeapNode.addr, eq] using valid.2.2.1⟩
      have different : u.unit.id + 1 ≠ r := by
        intro eq
        simpa [eq, valid.1] using valid.2.2.1
      have runs : Runs (Admits A) r (u.unit.id + 1) := ⟨different, accepted⟩
      have scope : ∀ node ∈ (u.unit.env.capture u.unit.stmt.free).nodes, A node := fun node mem =>
        List.all_eq_true.mp valid.2.2.2 node ((u.exactNodes node).mpr mem)
      have frame := (evaluatorFramesIn w away (fun a (h : Runs (Admits A) r a.region) => h.2 a rfl)
        (fun _ => valid.2.1) n).stmt [] _ u.unit.stmt scope
      rw [capture_faithful n u.unit.env u.unit.stmt u.unit.stmt.free (fun _ h => h)] at frame
      have closed := frame.runUnit_access runs access run
      obtain ⟨mid, step, rfl⟩ := runUnit_ok run
      have kept := frame.preserves { s with region := u.unit.id + 1 } (Access.withRegion access _) runs
      rw [step] at kept
      exact ⟨closed, kept.heap, kept.cells⟩⟩
  none

private def keepFactory? (allowed : Nat → Bool) (factory : Option FactoryBinding)
    (u : LinkedBehavior.PreparedUnit) :
    Option (PLift (∀ {w} n (s t : State w) f,
      Access [] (fun node => allowed node.addr.region = true) s →
      FactoryAt factory s → runUnit n u.unit.env u.unit.id u.unit.stmt s = .ok f t →
      FactoryAt factory t)) :=
  match factory with
  | none => some ⟨fun _ _ _ _ _ _ _ => trivial⟩
  | some binding => do
    let ⟨cell⟩ ← watchRows? allowed binding.cell.region u
    let ⟨heap⟩ ← watchRows? allowed binding.addr.region u
    return ⟨fun n s t f access known run =>
      binding.transfer known (cell n s t f access run).2.2 (heap n s t f access run).2.1⟩

private structure WatchStep (p : Facts) (allowed : Nat → Bool) (factory : Option FactoryBinding)
    (watch : Watch) (u : LinkedUnit) where
  after : Watch
  post : ∀ {w} n (s t : State w) f, watch.Holds allowed factory s → Holds p s →
    runUnit n u.env u.id u.stmt s = .ok f t → after.Holds allowed factory t

private def WatchStep.off : WatchStep p allowed factory watch u := ⟨.off, fun _ _ _ _ _ _ _ => trivial⟩

/-- Record the constructor in the reached heap when its binding and object are in an excluded region. -/
private def rememberClass (p : Facts) (allowed : Nat → Bool) (u : LinkedUnit) :
    (bases : List Addr) × PLift (∀ {w} n (s t : State w) f, Holds p s →
      runUnit n u.env u.id u.stmt s = .ok f t → ClassBindingsAt bases t) := Id.run do
  match hu : u with
  | ⟨id, .decl .let_ x (.cls name self ctor members), env⟩ =>
    if suitable : heritageMembers members = true ∧ ctor.kind = .classCtor ∧
        (Expr.cls name self ctor members).allocOnly = true then
      if let some ⟨c, ⟨bound⟩⟩ := found? (env.vars.lookup x) then
        if watched : p.live c = true ∧ c.region = id + 1 ∧ allowed c.region = false then
          return ⟨[c], ⟨by
            intro w n s t f known run a member
            have same := List.mem_singleton.mp member
            subst a
            exact classBinding_origin suitable.1 suitable.2.1 bound watched.2.1 suitable.2.2 (known.live c watched.1)
              (by simpa only [hu, LinkedUnit.id, LinkedUnit.env, LinkedUnit.stmt] using run)⟩⟩
  | _ => pure ()
  return ⟨[], ⟨fun _ _ _ _ _ _ _ member => nomatch member⟩⟩

/-- Drop constructor facts whose binding and heap rows cannot be framed. -/
private def keepClasses (allowed : Nat → Bool) (u : LinkedBehavior.PreparedUnit) (bases : List Addr) :
    (after : List Addr) × PLift (∀ {w} n (s t : State w) f,
      Access [] (fun node => allowed node.addr.region = true) s →
      ClassBindingsAt bases s →
      runUnit n u.unit.env u.unit.id u.unit.stmt s = .ok f t → ClassBindingsAt after t) :=
  match bases with
  | [] => ⟨[], ⟨fun _ _ _ _ _ _ _ _ member => nomatch member⟩⟩
  | c :: rest =>
    let ⟨kept, ⟨keep⟩⟩ := keepClasses allowed u rest
    match watchRows? allowed c.region u with
    | none => ⟨kept, ⟨fun n s t f access before run =>
        keep n s t f access (fun a mem => before a (List.mem_cons_of_mem _ mem)) run⟩⟩
    | some ⟨frame⟩ => ⟨c :: kept, ⟨by
        intro w n s t f access before run a member
        rcases List.mem_cons.mp member with same | mem
        · subst a
          obtain ⟨_, heap, cells⟩ := frame n s t f access run
          exact (before c (List.mem_cons_self)).transfer heap cells
        · exact keep n s t f access (fun a h => before a (List.mem_cons_of_mem _ h)) run a mem⟩⟩

/-- A recent constructor can be a parent even when an earlier one is still live. -/
private def updateClasses (p : Facts) (allowed : Nat → Bool) (bases : List Addr)
    (u : LinkedBehavior.PreparedUnit) :
    (after : List Addr) × PLift (∀ {w} n (s t : State w) f,
      Access [] (fun node => allowed node.addr.region = true) s →
      ClassBindingsAt bases s → Holds p s →
      runUnit n u.unit.env u.unit.id u.unit.stmt s = .ok f t → ClassBindingsAt after t) :=
  let ⟨old, ⟨keep⟩⟩ := keepClasses allowed u bases
  let ⟨fresh, ⟨origin⟩⟩ := rememberClass p allowed u.unit
  ⟨fresh ++ old, ⟨by
    intro w n s t f access before known run a member
    rcases List.mem_append.mp member with mem | mem
    · exact origin n s t f known run a mem
    · exact keep n s t f access before run a mem⟩⟩

open LinkedBehavior in
private def watchStep (p : Facts) (allowed : Nat → Bool) (factory : Option FactoryBinding)
    (watch : Watch) (u : PreparedUnit) : WatchStep p allowed factory watch u.unit := Id.run do
  match hwatch : watch with
  | .off => return .off
  | .pending c b =>
    if let (some ⟨keep⟩, some ⟨keepFactory⟩) := (watchRows? allowed c.region u, keepFactory? allowed factory u) then
      return ⟨.pending c b, by
        intro w n s t f h _ run
        rw [hwatch] at h
        obtain ⟨closed, _, cells⟩ := keep n s t f h.1 run
        exact ⟨closed, by simpa only [State.cellAt, cells] using h.2.1, keepFactory n s t f h.1 h.2.2 run⟩⟩
    if owner : u.unit.id + 1 = c.region ∧ allowed c.region = false ∧ FactoryAway factory (u.unit.id + 1) then
      if let some ⟨owns⟩ := ownsRegion? u.unit then
        match unitEq : u.unit with
        | ⟨id, .decl kind name (.obj props), env⟩ =>
          if let some ⟨fs, ⟨eq⟩⟩ := staticRecord? props then
            if valid : (fs.map Prod.fst).Nodup ∧ fs.all (fun p => p.2.literalValue?.isSome) ∧
                allocOnlyProps props ∧ env.vars.lookup name = some c then
              return ⟨.record c fs (List.all_eq_true.mp valid.2.1) [], by
                intro w n s t f h _ run
                rw [hwatch] at h
                have rows := owns.rowsIn h.1 (fun node good equal => by
                  rw [equal, owner.1, owner.2.1] at good
                  contradiction) run
                refine ⟨rows.1, ?_, (fun _ member => nomatch member),
                  h.2.2.transferExcept owner.2.2 rows.2⟩
                refine localRecord_created (n := n) (f := f) (kind := kind) (s := s) fs valid.1 (eq ▸ valid.2.2.1)
                  valid.2.2.2 (by simpa [unitEq, LinkedUnit.id] using owner.1) h.2.1 ?_
                simpa [unitEq, eq, LinkedUnit.id, LinkedUnit.env, LinkedUnit.stmt] using run⟩
        | _ => pure ()
    return .off
  | .record c fs primitives bases =>
    if let (some ⟨keep⟩, some ⟨keepFactory⟩) := (watchRows? allowed c.region u, keepFactory? allowed factory u) then
      let ⟨remembered, ⟨origin⟩⟩ := updateClasses p allowed bases u
      return ⟨.record c fs primitives remembered, by
        intro w n s t f h known run
        rw [hwatch] at h
        obtain ⟨closed, heap, cells⟩ := keep n s t f h.1 run
        exact ⟨closed, h.2.1.transfer heap cells, origin n s t f h.1 h.2.2.1 known run,
          keepFactory n s t f h.1 h.2.2.2 run⟩⟩
    match unitEq : u.unit with
    | ⟨id, .decl kind name (.new (.prim (.globalRef globalName) []) args), env⟩ =>
      if let some cooked := cookedArgs? p env args then
        let reduced : LinkedUnit := (id, .decl kind name (.new (.prim (.globalRef globalName) []) cooked.elems), env)
        let prepared := PreparedUnit.ofUnit reduced
        if let (some ⟨keep⟩, some ⟨keepFactory⟩) :=
            (watchRows? allowed c.region prepared, keepFactory? allowed factory prepared) then
          let ⟨remembered, ⟨origin⟩⟩ := updateClasses p allowed bases prepared
          return ⟨.record c fs primitives remembered, by
            intro w n s t f h facts run
            rw [hwatch] at h
            have raw : runUnit n env id (.decl kind name (.new (.prim (.globalRef globalName) []) args)) s = .ok f t := by
              simpa only [unitEq, LinkedUnit.env, LinkedUnit.id, LinkedUnit.stmt] using run
            have cookedRun : runUnit n reduced.env reduced.id reduced.stmt s = .ok f t := by
              cases n with
              | zero => exact raw
              | succ n =>
                simpa only [reduced, LinkedUnit.env, LinkedUnit.id, LinkedUnit.stmt, runUnit, inRegion, M.bind_apply,
                  modifyState, execDecl, cooked.globalNew (facts.region (id + 1)) n] using raw
            obtain ⟨closed, heap, cells⟩ := keep n s t f h.1 cookedRun
            exact ⟨closed, h.2.1.transfer heap cells, origin n s t f h.1 h.2.2.1 facts cookedRun,
              keepFactory n s t f h.1 h.2.2.2 cookedRun⟩⟩
    | ⟨id, .decl kind dest (.call (.var name) args), env⟩ =>
      match actual : factory with
      | some binding =>
        if valid : env.vars.lookup name = some binding.cell ∧ allocOnlyAll args = true ∧
            LinkedBehavior.inRegion (id + 1) env dest = true ∧ allowed (id + 1) = false ∧
            c.region ≠ id + 1 ∧ FactoryAway factory (id + 1) then
          let remaining := bases.filter (fun a => a.region != id + 1)
          return ⟨.record c fs primitives remaining, by
            intro w n s t f h _ run
            rw [hwatch] at h
            have live : binding.Holds s := by simpa only [actual, FactoryAt] using h.2.2.2
            have raw : runUnit n env id (.decl kind dest (.call (.var name) args)) s = .ok f t := by
              simpa only [unitEq, LinkedUnit.id, LinkedUnit.env, LinkedUnit.stmt] using run
            obtain ⟨action, frame, ran⟩ :=
              factoryInitializerLocal live valid.2.1 valid.1 (fun _ => inRegion_owns valid.2.2.1) raw
            have rows := localRowsIn frame h.1 (fun node safe eq => by
              rw [eq, valid.2.2.2.1] at safe
              contradiction) ran
            obtain ⟨heap, cells⟩ := rows.2 c.region valid.2.2.2.2.1
            refine ⟨rows.1, h.2.1.transfer heap cells, ?_, h.2.2.2.transferExcept valid.2.2.2.2.2 rows.2⟩
            intro a mem
            have kept := List.mem_filter.mp mem
            obtain ⟨hheap, hcells⟩ := rows.2 a.region (by simpa using kept.2)
            exact (h.2.2.1 a kept.1).transfer hheap hcells⟩
      | none => pure ()
    | ⟨id, .decl .let_ dest (.derived name self (.var parent) members ctor), env⟩ =>
      match parentBinding : env.vars.lookup parent with
      | some cell =>
        if valid : cell ∈ bases ∧ parent ≠ name.spelling ∧
            plainClassMembers members = true ∧ LinkedBehavior.inRegion (id + 1) env dest = true ∧
            allowed (id + 1) = false ∧ c.region ≠ id + 1 ∧ cell.region ≠ id + 1 ∧
            FactoryAway factory (id + 1) then
          let remaining := bases.filter (fun a => a.region != id + 1)
          return ⟨.record c fs primitives remaining, by
            intro w n s t f h _ run
            rw [hwatch] at h
            have baseFact := h.2.2.1 cell valid.1
            have raw : runUnit n env id (.decl .let_ dest (.derived name self (.var parent) members ctor)) s = .ok f t := by
              simpa only [unitEq, LinkedUnit.id, LinkedUnit.env, LinkedUnit.stmt] using run
            obtain ⟨action, frame, ran⟩ :=
              derivedHeritageLocal valid.2.1 parentBinding baseFact valid.2.2.1
                (fun _ => inRegion_owns valid.2.2.2.1) raw
            have rows := localRowsIn frame h.1 (fun node safe eq => by
              rw [eq, valid.2.2.2.2.1] at safe
              contradiction) ran
            obtain ⟨heap, cells⟩ := rows.2 c.region valid.2.2.2.2.2.1
            refine ⟨rows.1, h.2.1.transfer heap cells, ?_, h.2.2.2.transferExcept valid.2.2.2.2.2.2.2 rows.2⟩
            intro a mem
            have kept := List.mem_filter.mp mem
            obtain ⟨hheap, hcells⟩ := rows.2 a.region (by simpa using kept.2)
            exact (h.2.2.1 a kept.1).transfer hheap hcells⟩
      | none => pure ()
    | _ => pure ()
    return .off

/-- Restore a watched record after a clear only when its frame proof still applies. -/
private def restoreWatch (allowed : Nat → Bool) (factory : Option FactoryBinding)
    (watch : Watch) (before after : Facts) :
    (next : Facts) × PLift (∀ {w} (s : State w), watch.Holds allowed factory s → Holds after s → Holds next s) :=
  match watch with
  | .record c fs primitives _ =>
    if (after.entries[c]?).isNone &&
        ((before.entries[c]?).any fun | .fields .. => true | _ => false) then
      ⟨{ after with entries := after.entries.insert c (.fields fs []) }, ⟨by
        intro w s protected_ hs
        refine ⟨hs.live, ?_, hs.roots, hs.setBinding, hs.native⟩
        intro d sh mem
        rw [Std.HashMap.getElem?_insert] at mem
        split at mem
        · rename_i eq
          have := beq_iff_eq.mp eq
          subst d
          cases mem
          obtain ⟨a, o, m, cell, _, obj, proto, noView, ordinary, own⟩ := protected_.2.1
          refine ⟨.obj a, m, cell, a, o, rfl, obj, proto, noView, ordinary, by simp, ?_⟩
          intro k e found
          obtain ⟨v, lit⟩ := Option.isSome_iff_exists.mp (primitives _ (lookup_mem found))
          exact ⟨v, own _ _ _ found lit, RecordOrigin.ValueOrigin.ofLiteral s ⟨[], .undef, none⟩ lit⟩
        · exact hs.entry d sh mem⟩⟩
    else ⟨after, ⟨fun _ _ h => h⟩⟩
  | _ => ⟨after, ⟨fun _ _ h => h⟩⟩

open LinkedBehavior in
/-- The receiver of a refused initializer and the linked closure of the
regions permitted to execute while preserving its binding and properties. -/
structure RecordReceiver (ready : State World.probe) where
  cell : Addr
  binding : Binding
  bound : ready.cellAt cell = some binding
  allowed : Nat → Bool
  closed : Access [] (fun node => allowed node.addr.region = true) ready
  factory : Option FactoryBinding
  factoryAtLink : FactoryAt factory ready

open LinkedBehavior in
/-- Pick a linked factory used with an argument that captures the watched
record. The subsequent prefix proof checks every intervening unit. -/
private def receiverFactory? (ready : State World.probe) (units : List LinkedUnit)
    (pivot : Nat) (receiver : Addr) :
    Option ((f : FactoryBinding) ×' PLift (f.Holds ready)) :=
  (units.takeWhile (·.id != pivot)).findSome? fun u => do
    let .decl _ _ (.call (.var name) args) := u.stmt | none
    guard (allocOnlyAll args && (freeExprs args).any (fun x => u.env.vars.lookup x == some receiver))
    let cell ← u.env.vars.lookup name
    let ⟨factory, ⟨_, atLink⟩⟩ ← FactoryBinding.atCell? ready cell
    guard (factory.cell.region != 0 && factory.addr.region != 0)
    return ⟨factory, ⟨atLink⟩⟩

/-- Besides linked edges, propose the captures that local allocations might
store in their regions. The owner and frame checks justify each actual step. -/
private def allocationCaptures (incoming : Std.HashMap Nat (Std.HashSet Nat))
    (units : List LinkedUnit) (pivot : Nat) (factory : Option FactoryBinding) :
    Std.HashMap Nat (Std.HashSet Nat) := Id.run do
  let mut edges := incoming
  for u in units do
    if u.id == pivot then break
    let derives := match u.stmt with
      | .decl .let_ _ (.derived _ _ (.var _) members _) => plainClassMembers members
      | _ => false
    let callsFactory := match u.stmt with
      | .decl _ _ (.call (.var name) args) =>
        factory.any (fun f => u.env.vars.lookup name == some f.cell) && allocOnlyAll args
      | _ => false
    if derives || callsFactory || (u.stmt.allocs.isSome && !u.stmt.inert) then
      for node in (u.env.capture u.stmt.free).nodes do
        if node.addr.region != u.id + 1 then
          let owners := (edges.getD node.addr.region {}).insert (u.id + 1)
          edges := edges.insert node.addr.region owners
  return edges

open LinkedBehavior in
def recordReceiver? (ready : State World.probe) (incoming : Thunk (Option (IncomingRegions ready)))
    (units : List LinkedUnit) (pivot : Nat) (checkFactory : Bool := false) : Option (RecordReceiver ready) := do
  let u ← units.find? (fun u => u.id == pivot)
  let .decl _ _ e := u.stmt | none
  guard (memberRead e || nestedReads e)
  let [name] := e.free.eraseDups | none
  let c ← u.env.vars.lookup name
  let ⟨b, ⟨bound⟩⟩ ← found? (ready.cellAt c)
  let ⟨factory, ⟨known⟩⟩ : (factory : Option FactoryBinding) × PLift (FactoryAt factory ready) ←
    if checkFactory then do
      let ⟨f, fact⟩ ← receiverFactory? ready units pivot c
      some ⟨some f, fact⟩
    else some ⟨none, ⟨trivial⟩⟩
  let edges := allocationCaptures ((incoming.get.map (·.incoming)).getD {}) units pivot factory
  let excluded := incomingRegionClosure edges c.region
  let factoryRegions := factory.map fun f =>
    (incomingRegionClosure edges f.cell.region, incomingRegionClosure edges f.addr.region)
  let allowed := fun r => !excluded.contains r &&
    !(factoryRegions.any fun regions => regions.1.contains r || regions.2.contains r)
  guard (allowed 0)
  if closed : accessOk ready [] (fun node => allowed node.addr.region) = true then
    return ⟨c, b, bound, allowed, accessOk_sound closed, factory, known⟩
  none

open LinkedBehavior in
private def initialWatch (receiver : Option (RecordReceiver ready)) :
    (allowed : Nat → Bool) × (factory : Option FactoryBinding) × (watch : Watch) ×
      PLift (∀ w display, watch.Holds allowed factory (linkState w display ready)) :=
  match receiver with
  | none => ⟨fun _ => false, none, .off, ⟨fun _ _ => trivial⟩⟩
  | some r => ⟨r.allowed, r.factory, .pending r.cell r.binding, ⟨by
      intro w display
      refine ⟨Access.linkState r.closed, r.bound, ?_⟩
      cases chosen : r.factory with
      | none => trivial
      | some f =>
        have known : f.Holds ready := by simpa only [chosen, FactoryAt] using r.factoryAtLink
        exact known⟩⟩

open LinkedBehavior in
private def normalize (allowed : Nat → Bool) (factory : Option FactoryBinding) (watch : Watch)
    (bounded : Bool) (recordPivots keepOriginal : Std.HashSet Nat) (p : Facts)
    (units : List LinkedUnit) :
    (result : List LinkedUnit) × (bound : Nat) ×
      PLift (∀ {w} n (s : State w), watch.Holds allowed factory s → Holds p s → (if bounded then bound else 0) ≤ n →
        runUnits n units s = runUnits n result s) :=
  match units with
  | [] => ⟨[], 0, ⟨fun _ _ _ _ _ => rfl⟩⟩
  | u :: rest =>
    let ⟨firstBound, inferred⟩ := projectionStep bounded p recordPivots u
    -- Facts describe the original step, even when its replacement is disabled.
    let a := if keepOriginal.contains u.id then
      { inferred with stmt := u.stmt, same := fun _ _ _ _ => rfl }
      else inferred
    let watched : LinkedUnit := (u.id, inferred.stmt, u.env)
    let region := watchStep p allowed factory watch (PreparedUnit.ofUnit watched)
    let ⟨next, ⟨restore⟩⟩ := restoreWatch allowed factory region.after p a.after
    let ⟨tail, tailBound, ⟨ih⟩⟩ := normalize allowed factory region.after bounded recordPivots keepOriginal next rest
    ⟨(u.id, a.stmt, u.env) :: tail, max firstBound tailBound,
      ⟨by
        intro w n s guarded hs enough
        have first : (if bounded then firstBound else 0) ≤ n := by cases bounded <;> simp_all [Nat.max_le]
        have later : (if bounded then tailBound else 0) ≤ n := by cases bounded <;> simp_all [Nat.max_le]
        obtain ⟨id, st, env⟩ := u
        have eqv : runUnit (W := w) n env id st s = runUnit n env id a.stmt s := by
          simp only [runUnit, inRegion, M.bind_apply, modifyState, a.same n _ (hs.region _) first]
        simp only [LinkedUnit.id, LinkedUnit.env, runUnits, M.bind_apply, ← eqv]
        cases h : runUnit n env id st s with
        | ok f t =>
          have watchedRun : runUnit n watched.env watched.id watched.stmt s = .ok f t := by
            simpa only [watched, LinkedUnit.id, LinkedUnit.env, LinkedUnit.stmt, runUnit, inRegion, M.bind_apply,
              modifyState, inferred.same n _ (hs.region _) first] using h
          have protected_ := region.post n s t f guarded hs watchedRun
          obtain ⟨mid, exec, rfl⟩ := runUnit_ok h
          exact ih n _ protected_ (restore _ protected_ ((a.post n _ _ f rfl (hs.region _) exec).region 0)) later
        | _ => rfl⟩⟩


/-- Exact budgets of the *original* units. Projection can make a spread either
cheaper or more expensive. Only use it later, to compare completed states. -/
private def ExprDepth (p : Facts) (env : Env) (e : Expr) (depth : Nat) : Prop :=
  ∀ {w} n (s : State w), Holds p s → Sized s →
    if depth ≤ n then ∃ v t, evalExpr n env e s = .ok v t ∧ Sized t ∧ Extends s t
    else evalExpr n env e s = .fuel

private def denseExprDepth? (p : Facts) (env : Env) :
    (e : Expr) → Option ((d : Nat) × PLift (ExprDepth p env e d))
  | .arr es => do
    let a ← stringArguments? p env es
    return ⟨a.depth + 1, ⟨by
      intro w n s hs sized
      rw [evalStringArray a s hs n]
      split
      · obtain ⟨addr, t, allocated, ht, _⟩ := total_alloc (arrayObject (a.values.map Val.str)) s sized
        refine ⟨.obj addr, t, ?_, ht, (alloc_ok allocated).2⟩
        change (alloc _ >>= fun x => pure (Val.obj x)) s = _
        rw [M.bind_apply, allocated]
        rfl
      · rfl⟩⟩
  | .str _ | .num _ => some ⟨1, ⟨by
      intro w n s _ hs
      cases n with
      | zero => rfl
      | succ n => exact ⟨_, s, rfl, hs, Extends.refl s⟩⟩⟩
  | _ => none

private def UnitDepth (p : Facts) (u : LinkedUnit) (depth : Nat) : Prop :=
  ∀ {w} n (s : State w), Holds p s → Sized s →
    if depth ≤ n then ∃ f t, execStmt n u.env u.stmt s = .ok f t
    else execStmt n u.env u.stmt s = .fuel

private def denseUnitDepth? (p : Facts) :
    (u : LinkedUnit) → Option ((d : Nat) × PLift (UnitDepth p u d))
  | (_, .decl .const x e, env) => do
    let ⟨c, ⟨lk⟩⟩ ← found? (env.vars.lookup x)
    let ⟨d, ⟨eval⟩⟩ ← denseExprDepth? p env e
    return ⟨d + 1, ⟨by
      intro w n s hs sized
      cases n with
      | zero => rfl
      | succ n =>
        have h := eval n s hs sized
        simp only [Nat.add_le_add_iff_right, LinkedUnit.env, LinkedUnit.stmt]
        split at h
        · rename_i enough
          simp only [enough, ↓reduceIte]
          obtain ⟨v, t, run, ht, keep⟩ := h
          obtain ⟨f, u, done, _⟩ := decl_finish (kind := .const) (x := x) run ht keep ⟨c, lk, nofun⟩
          exact ⟨f, u, done⟩
        · rename_i short
          simp only [short, ↓reduceIte, execDecl, M.bind_apply, h]⟩⟩
  | (_, .expr e, env) => do
    let ⟨d, ⟨eval⟩⟩ ← denseExprDepth? p env e
    return ⟨d + 1, ⟨by
      intro w n s hs sized
      cases n with
      | zero => rfl
      | succ n =>
        have h := eval n s hs sized
        simp only [Nat.add_le_add_iff_right, LinkedUnit.env, LinkedUnit.stmt]
        split at h
        · rename_i enough
          obtain ⟨v, t, run, _⟩ := h
          simp only [enough, ↓reduceIte]
          exact ⟨.normal, t, by simp only [execStmt, M.bind_apply, run]; rfl⟩
        · rename_i short
          simp only [short, ↓reduceIte, execStmt, M.bind_apply, h]⟩⟩
  | _ => none

private def Depth (p : Facts) (ready : State World.probe) (us : List LinkedUnit) (d : Nat) : Prop :=
  ∀ {w} n (s : State w), Holds p s → s.heap.size = ready.heap.size → s.cells.size = ready.cells.size →
    if d ≤ n then ∃ t, runUnits n us s = .ok () t else runUnits n us s = .fuel

private def depth? (ready : State World.probe) (p : Facts) :
    (us : List LinkedUnit) → Option ((d : Nat) × PLift (Depth p ready us d))
  | [] => some ⟨0, ⟨by
      intro w n s _ _ _
      simp only [Nat.zero_le, ↓reduceIte]; exact ⟨s, rfl⟩⟩⟩
  | u :: us => do
    let ⟨d, ⟨first⟩⟩ ← denseUnitDepth? p u
    let a := step p {} u
    let ⟨k, ⟨tail⟩⟩ ← depth? ready a.after us
    if rows : u.id + 1 < ready.heap.size ∧ u.id + 1 < ready.cells.size then
      return ⟨max d k, ⟨by
        intro w n s hs hh hc
        let active := {s with region := u.id + 1}
        have sz : Sized active := by
          exact ⟨by simp [active, hh, rows.1], by simp [active, hc, rows.2], Nat.succ_ne_zero _⟩
        have run := first n active (hs.region _) sz
        obtain ⟨id, st, env⟩ := u
        simp only [Nat.max_le]
        split at run
        · rename_i enough
          obtain ⟨f, t, ran⟩ := run
          have post := (a.post n _ _ f rfl (hs.region _) ran).region 0
          have one : runUnit n env id st s = .ok f {t with region := 0} := runUnit_of ran
          have single : runUnits n [(id, st, env)] s = .ok () {t with region := 0} := by
            simp only [runUnits, M.bind_apply, one]; rfl
          obtain ⟨heap, cells⟩ := runUnits_preservesRegionCounts single
          simp only [enough, true_and, runUnits, M.bind_apply, one]
          exact tail n _ post (heap.trans hh) (cells.trans hc)
        · rename_i short
          simp only [short, false_and, ↓reduceIte, runUnits, runUnit, inRegion, M.bind_apply, modifyState,
            LinkedUnit.env, LinkedUnit.stmt, active, LinkedUnit.id] at run ⊢
          rw [run]⟩⟩
    else none

open LinkedBehavior in
/-- Check a closed schedule containing a native spread declaration and certify
its exact completion threshold in every admitted world. -/
def denseDepth? (promises : List HostPromise) (ready : State World.probe) (us : List LinkedUnit) :
    Option ((d : Nat) × PLift (∀ w, HostPromise.Worlds promises w → ∀ display n,
      if d ≤ n then ∃ t, runUnits n us (linkState w display ready) = .ok () t
      else runUnits n us (linkState w display ready) = .fuel)) := do
  guard (promises.contains .nativeArrayIteration && us.any fun u => match u.stmt with
    | .decl .const _ e => variableSpread e
    | _ => false)
  let ⟨native⟩ ← nativeArrayIteration? ready
  if offered : HostPromise.nativeArrayIteration ∈ promises then
    let p : Facts := { live := fun c => (ready.cellAt c).isSome, immutable := fun _ => false,
                       nativeIteration := true }
    let ⟨d, ⟨proof⟩⟩ ← depth? ready p us
    return ⟨d, ⟨by
      intro w hw display n
      exact proof n _ ⟨fun _ h => h, by simp [p], by simp [RootFacts, p], by simp [p],
        fun _ => by
          obtain ⟨⟨obj, source, ordinary, method⟩, ⟨iter, proto, noProxy, next⟩⟩ := native
          exact ⟨⟨⟨obj, source, ordinary, method⟩, ⟨iter, proto, noProxy, next⟩⟩, hw _ offered⟩⟩ rfl rfl⟩⟩
  else none

private def absentKeys (promises : List HostPromise) (s : State World.probe) : List String :=
  promises.filterMap fun
    | .objectPrototypeOwnAbsent k => do
      let root ← s.objAt objectProto
      if root.proto = none ∧ root.integerView = none ∧ root.proxy = none ∧ root.props.lookup (.str k) = none then some k else none
    | _ => none

private theorem linkedRootFacts (hw : HostPromise.Worlds promises w) :
    RootFacts (absentKeys promises ready) (LinkedBehavior.linkState w display ready) := by
  intro k mem
  obtain ⟨promise, offered, found⟩ := List.mem_filterMap.mp mem
  cases promise <;> try contradiction
  rename_i key
  cases atRoot : ready.objAt objectProto with
  | none => simp [atRoot] at found
  | some root =>
    by_cases valid : root.proto = none ∧ root.integerView = none ∧ root.proxy = none ∧ root.props.lookup (.str key) = none
    · obtain ⟨parent, noView, ordinary, own⟩ := valid
      have eq : key = k := by simpa [atRoot, parent, noView, ordinary, own] using found
      subst k
      exact ⟨⟨_, atRoot, parent, noView, ordinary, own⟩, hw _ offered⟩
    · rw [atRoot] at found
      change (if root.proto = none ∧ root.integerView = none ∧ root.proxy = none ∧ root.props.lookup (.str key) = none then some key else none) = some k at found
      rw [ite_eq_right valid] at found
      contradiction

/-- This proof concerns the actual linked units. It starts with the linked
cell domains and checks the initial iterator descriptors when the host seals
them. Every result, including abrupt completion, is preserved above the returned
bound. Exact mode selects replacements that agree at every fuel. -/
def prepareAtOrAbove (bounded : Bool) (promises : List HostPromise) (recordPivots : Std.HashSet Nat) (ready : State World.probe)
    (units : List LinkedUnit) (keepOriginal : Std.HashSet Nat := {})
    (receiver : Option (RecordReceiver ready) := none) :
    (result : List LinkedUnit) × (bound : Nat) × PLift (∀ w, HostPromise.Worlds promises w → ∀ display n, (if bounded then bound else 0) ≤ n →
      runUnits n units (LinkedBehavior.linkState w display ready) =
        runUnits n result (LinkedBehavior.linkState w display ready)) :=
  let native := if HostPromise.nativeArrayIteration ∈ promises then nativeArrayIteration? ready else none
  let p : Facts := {
    live := fun c => (ready.cellAt c).isSome
    immutable := fun c => (ready.cellAt c).any (!·.mutable)
    nativeIteration := native.isSome
    absentKeys := absentKeys promises ready
    unreplacedSet := HostPromise.closure promises |>.contains (HostPromise.unreplacedCollection .set)
  }
  let ⟨allowed, factory, watch, ⟨initial⟩⟩ := initialWatch receiver
  let ⟨result, bound, ⟨proof⟩⟩ := normalize allowed factory watch bounded recordPivots keepOriginal p units
  ⟨result, bound, ⟨fun w hw display n enough => proof n _ (initial w display) ⟨fun _ h => h, by simp [p], linkedRootFacts hw,
    fun enabled => HostPromise.closure_worlds hw _ (List.contains_iff_mem.mp enabled), fun enabled => by
    have offered : HostPromise.nativeArrayIteration ∈ promises := by
      by_cases offered : HostPromise.nativeArrayIteration ∈ promises
      · exact offered
      · simp [p, native, offered] at enabled
    obtain ⟨⟨known⟩, _⟩ := Option.isSome_iff_exists.mp enabled
    obtain ⟨⟨obj, source, objOrdinary, method⟩, ⟨iterator, prototype, iterOrdinary, next⟩⟩ := known
    exact ⟨⟨⟨obj, source, objOrdinary, method⟩, ⟨iterator, prototype, iterOrdinary, next⟩⟩, hw _ offered⟩⟩ enough⟩⟩

def prepareExact (recordPivots : Std.HashSet Nat) (ready : State World.probe)
    (units : List LinkedUnit) :
    (result : List LinkedUnit) × PLift (∀ w display n,
      runUnits n units (LinkedBehavior.linkState w display ready) =
        runUnits n result (LinkedBehavior.linkState w display ready)) :=
  let ⟨result, _, ⟨proof⟩⟩ := prepareAtOrAbove false [] recordPivots ready units
  ⟨result, ⟨fun w display n => proof w (by simp [HostPromise.Worlds]) display n (Nat.zero_le n)⟩⟩

def prepare (recordPivots : Std.HashSet Nat) (ready : State World.probe)
    (units : List LinkedUnit) :
    (result : List LinkedUnit) × PLift (∀ w display n (final : State w),
      runUnits n units (LinkedBehavior.linkState w display ready) = .ok () final ↔
        runUnits n result (LinkedBehavior.linkState w display ready) = .ok () final) :=
  let ⟨result, ⟨proof⟩⟩ := prepareExact recordPivots ready units
  ⟨result, ⟨fun w display n _ => by rw [proof w display n]⟩⟩

/-- A dense array can read immutable numeric cells established by the prefix.
Keep each argument slot and its fuel cost. Exclude both exchanging regions:
neither declaration may be the supplier, including through an import alias. -/
private def scalarArgs? (p : Facts) (env : Env) (r q : Nat) :
    (es : List Expr) → Option (CookedArgs p env es)
  | [] => some ⟨[], rfl, fun _ _ _ => rfl⟩
  | .var x :: es => do
    let c ← env.vars.lookup x
    guard (c.region != r && c.region != q && p.immutable c)
    let num ← numeric? p env (.var x)
    if allocs : num.closed.allocOnly = true then
      let tail ← scalarArgs? p env r q es
      return tail.cons rfl allocs num.same
    else none
  | e :: es => do
    guard e.isLiteral
    if allocs : e.allocOnly = true then
      let tail ← scalarArgs? p env r q es
      return tail.cons (Expr.argument_of_allocOnly allocs) allocs (fun _ _ _ => rfl)
    else none

/-- Only the successful branch of the unchanged prefix needs a fact set.
Use the existing cell transfer, including its invalidations. -/
private def afterPrefix (p : Facts) : (pre : List LinkedUnit) →
    (q : Facts) × PLift (∀ {w} n (s t : State w), Holds p s → runUnits n pre s = .ok () t → Holds q t)
  | [] => ⟨p, ⟨by intro w n s t hs run; cases run; exact hs⟩⟩
  | (id, st, env) :: rest =>
    let first := step p {} (id, st, env)
    let ⟨q, ⟨ih⟩⟩ := afterPrefix first.after rest
    ⟨q, ⟨by
      intro w n s t hs run
      obtain ⟨f, mid, done, later⟩ := bind_ok run
      obtain ⟨active, exec, rfl⟩ := runUnit_ok done
      exact ih n _ t ((first.post n _ _ f rfl (hs.region _) exec).region 0) later⟩⟩

open LinkedBehavior in
/-- Substitute an array only at the end of this specific linked prefix.
Abrupt prefixes agree without needing any initialization premise. -/
def scalarArrayAfter? (ready : State World.probe) (pre : List LinkedUnit) (other : Nat) :
    (u : LinkedUnit) → Option ((v : LinkedUnit) × PLift (∀ w display n,
      runUnits n (pre ++ [u]) (linkState w display ready) =
        runUnits n (pre ++ [v]) (linkState w display ready)))
  | (id, .decl .const name (.arr es), env) => do
    let p : Facts := { live := fun c => (ready.cellAt c).isSome,
                       immutable := fun c => (ready.cellAt c).any (!·.mutable) }
    let ⟨q, ⟨post⟩⟩ := afterPrefix p pre
    let args ← scalarArgs? q env (id + 1) (other + 1) es
    return ⟨(id, .decl .const name (.arr args.elems), env), ⟨by
      intro w display n
      have initial : Holds p (linkState w display ready) :=
        ⟨fun _ h => h, by simp [p], by simp [RootFacts, p], by simp [p], by simp [p]⟩
      simp only [runUnits_append, M.bind_apply]
      cases run : runUnits n pre (linkState w display ready) with
      | ok _ s =>
        have hs := post n _ s initial run
        cases n with
        | zero => rfl
        | succ n =>
          simp only [runUnits, runUnit, inRegion, M.bind_apply, modifyState, execDecl,
            args.array (hs.region (id + 1)) n]
      | _ => rfl⟩⟩
  | _ => none

end CoreJS.PrefixProjection
