module

public import Checker.Machine.Advance
public import EsmSplit.CoreJS.Fragment
public import EsmSplit.CoreJS.Machine.MachineExpression
public import EsmSplit.CoreJS.Modules.ProgramLink
public import EsmSplit.CoreJS.PrimitiveLiteral
public import EsmSplit.CoreJS.RegionLocal
import EsmSplit.CoreJS.SuspendingFuel

@[expose] public section

namespace Debundle.Checker.MachineRegion

open CoreJS CoreJS.Machine

variable {w : World} {r : Nat} {R : Addr → Prop} {k : List Frame} {env : Env}

/-- An initializer cannot recover from an abrupt completion. This is
essential: Local only constrains successful executions. -/
def Uncaught (w : World) (k : List Frame) : Prop :=
  ∀ n err (s : State w) v t, Machine.run n (.raise err, k) s ≠ .ok v t

theorem Uncaught.cons (h : Uncaught w k) (f : Frame)
    (pop : ∀ n err, (Machine.run (n+1) (.raise err, f :: k) : M w Ret) =
      Machine.run n (.raise err, k)) : Uncaught w (f :: k) := by
  intro n err s v t
  cases n with
  | zero => intro eq; cases eq
  | succ n => rw [pop]; exact h n err s v t

/-- Compose one local runtime operation with its successful machine
continuation. The result may locate freshly allocated storage in r. -/
theorem advanceBind {α : Type} {m : M w α} {next : α → M w Next} {n : Nat}
    (h : Uncaught w k) (op : Local r R m)
    (cont : ∀ x, (∃ s t, s.region = r ∧ m s = .ok x t) →
      Local r R (Next.over k <$> guarded (next x) >>= Machine.run n)) :
    Local r R (Next.over k <$> guarded (m >>= next) >>= Machine.run n) := by
  intro s t v u sees ok
  rw [MachineScope.advance_bind, M.attempt_bind_apply] at ok ⊢
  cases hit : m s with
  | ok x a =>
    rw [hit] at ok
    obtain ⟨H, C, ha, ht⟩ := op s t x a sees hit
    rw [ht]
    subst a
    obtain ⟨H', C', endS, endT⟩ := cont x ⟨s, _, sees.region, hit⟩ _ _ v u (sees.put H C) ok
    rw [State.put_put] at endS endT
    exact ⟨H', C', endS, endT⟩
  | throw err a =>
    rw [hit] at ok
    exact absurd ok (h n err a v u)
  | _ => rw [hit] at ok; cases ok

theorem advance {α : Type} {m : M w α} {next : α → Next} {n : Nat}
    (h : Uncaught w k) (op : Local r R m)
    (cont : ∀ x, (∃ s t, s.region = r ∧ m s = .ok x t) →
      Local r R (Machine.run n ((next x).over k) : M w Ret)) :
    Local r R (Next.over k <$> guarded (m >>= fun x => pure (next x)) >>= Machine.run n) :=
  advanceBind h op fun x hit => cont x hit

def Operand (w : World) (r : Nat) (R : Addr → Prop) (env : Env) (e : Expr) : Prop :=
  ∀ {k}, Uncaught w k →
    (∀ n v, Local r R (Machine.run n (.ret (.val v), k) : M w Ret)) →
    ∀ n, Local r R (Machine.run n (.expr env e, k) : M w Ret)

/-- An evaluation with the same value and cost in every store is local.
Fuel monotonicity excludes a result before the evaluation completes, so
the law does not depend on the steps the expression takes. -/
theorem Operand.evaluates {e : Expr} {v : Val} {cost : Nat}
    (read : ∀ s : State w, Evaluates s env e cost v s) : Operand w r R env e := by
  intro k _ cont n
  by_cases short : n < cost
  · have exhausted : (Machine.run n (.expr env e, k) : M w Ret) = fun _ => .fuel := by
      funext s
      have last : Machine.run cost (.expr env e, k) s = .fuel := by
        rw [← Nat.zero_add cost]
        exact (read s k 0).trans rfl
      exact ((Machine.Suspending.mono n cost (by omega)).run _ s).elim id (·.trans last)
    rw [exhausted]
    exact local_outOfFuel
  · rw [show n = n - cost + cost by omega]
    have resume : (Machine.run (n - cost + cost) (.expr env e, k) : M w Ret) =
        Machine.run (n - cost) (.ret (.val v), k) := funext fun s => read s k _
    rw [resume]
    exact cont _ _

theorem Operand.func (f : Func) : Operand w r R env (.func f) := by
  intro k h cont n
  cases n with
  | zero => exact local_outOfFuel
  | succ n =>
    exact advance (n := n) (next := fun v => (.ret (.val v), []))
      h (local_makeFunc env f) fun v _ => cont n v

theorem Operand.literal {e : Expr} {v : Val} (hit : e.literalValue? = some v) :
    Operand w r R env e := by
  intro k _ cont n
  cases n with
  | zero => exact local_outOfFuel
  | succ n =>
    cases e <;> simp only [Expr.literalValue?, Option.some.injEq, reduceCtorEq] at hit <;>
      subst v <;> exact cont n _

theorem Operand.readLocal {x : Name} (ok : ∀ c, env.vars.lookup x = some c → R c ∨ c.region = r) :
    Operand w r R env (.var x) := by
  intro k h cont n
  cases n with
  | zero => exact local_outOfFuel
  | succ n =>
    exact advance (n := n) (next := fun v => (.ret (.val v), []))
      h (local_readVar ok) fun v _ => cont n v

theorem Operand.read {x : Name} (ok : ∀ c, env.vars.lookup x = some c → R c) :
    Operand w r R env (.var x) :=
  Operand.readLocal fun c hc => .inl (ok c hc)

theorem Operand.regexp (data : RegExpData) : Operand w r R env (.regexp data) := by
  intro k h cont n
  cases n with
  | zero => exact local_outOfFuel
  | succ n =>
    exact advance (n := n) (next := fun a => (.ret (.val (.obj a)), []))
      h (local_alloc (regexpObject data)) fun a _ => cont n (.obj a)

/-- [Unary Operators](https://tc39.es/ecma262/#sec-unary-operators)
on a local operand. Only typeof can consult another region's heap for
callability or use a special identifier lookup. -/
theorem Operand.unary {op : UnOp} {e : Expr} (plain : op ≠ .typeof)
    (operand : Operand w r R env e) : Operand w r R env (.unary op e) := by
  intro k h cont n
  cases n with
  | zero => exact local_outOfFuel
  | succ n =>
    have frame := h.cons (.unaryOperand op) (fun _ _ => rfl)
    have step : (Machine.run (n+1) (.expr env (.unary op e), k) : M w Ret) =
        Machine.run n (.expr env e, .unaryOperand op :: k) := by
      cases op <;> first | rfl | contradiction
    rw [step]
    refine operand frame ?_ n
    intro m v
    cases m with
    | zero => exact local_outOfFuel
    | succ m =>
      refine advance (n := m) (m := do lift (unop (← getState) op v))
        (next := fun val => (.ret (.val val), [])) h ?_ fun val _ => cont m val
      apply local_getState_bind
      intro s t _
      exact ⟨by cases op <;> first | rfl | contradiction, local_lift _⟩

/-- [EvaluateStringOrNumericBinaryExpression](https://tc39.es/ecma262/#sec-evaluatestringornumericbinaryexpression)
evaluates the left operand before the right. In the modeled subset, only
addition has an object-conversion path that can invoke user code. The other
operators lift a state-independent result or abort. Neither operand nor
the operator may recover a throw on the way to the initializer. -/
theorem Operand.binary {op : BinOp} {a b : Expr} (plain : op ≠ .add)
    (left : Operand w r R env a) (right : Operand w r R env b) :
    Operand w r R env (.binary op a b) := by
  intro k h cont n
  cases n with
  | zero => exact local_outOfFuel
  | succ n =>
    refine left (h.cons (.binaryLeft env op b) (fun _ _ => rfl)) ?_ n
    intro m x
    cases m with
    | zero => exact local_outOfFuel
    | succ m =>
      refine right (h.cons (.binaryRight op x) (fun _ _ => rfl)) ?_ m
      intro j y
      cases j with
      | zero => exact local_outOfFuel
      | succ j =>
        refine advance (n := j) (m := applyBinary (Machine.call j) op x y)
          (next := fun v => (.ret (.val v), [])) h ?_ fun v _ => cont j v
        simp only [applyBinary, objectAddition, Bool.and_eq_true, beq_iff_eq, plain,
          and_false, ↓reduceIte]
        exact local_lift _

def Elements (w : World) (r : Nat) (R : Addr → Prop) (env : Env) (es : List Expr) : Prop :=
  ∀ {k}, Uncaught w k →
    (∀ n vs, Local r R (Machine.run n (.ret (.vals vs), k) : M w Ret)) →
    ∀ n, Local r R (Machine.run n (.args env es, k) : M w Ret)

theorem Elements.nil : Elements w r R env [] := by
  intro k _ cont n
  cases n with
  | zero => exact local_outOfFuel
  | succ n => exact cont n []

theorem Elements.cons {e : Expr} {es : List Expr} (plain : e.argument.1 = false)
    (head : Operand w r R env e) (tail : Elements w r R env es) : Elements w r R env (e :: es) := by
  intro k h cont n
  cases n with
  | zero => exact local_outOfFuel
  | succ n =>
    have arg : e.argument = (false, e) := by cases e <;> first | rfl | contradiction
    have step : (Machine.run (n+1) (.args env (e :: es), k) : M w Ret) =
        Machine.run n (.expr env e, .argHead env false es :: k) := by
      simp only [Machine.run, Config.stop?, Config.finished?, Config.pause?, Machine.step, enter, arg]
      rfl
    rw [step]
    refine head (h.cons _ (fun _ _ => rfl)) ?_ n
    intro m v
    cases m with
    | zero => exact local_outOfFuel
    | succ m =>
      refine tail (h.cons (.argTail [v]) (fun _ _ => rfl)) ?_ m
      intro i vs
      cases i with
      | zero => exact local_outOfFuel
      | succ i =>
        match vs with
        | [] => exact cont i (v :: [])
        | [a] => exact cont i (v :: [a])
        | a :: b :: tail => exact cont i (v :: (a :: b :: tail))

/-- [ArrayAccumulation](https://tc39.es/ecma262/#sec-runtime-semantics-arrayaccumulation)
with elisions but without iteration. -/
theorem Operand.array {es : List Expr} (elems : Elements w r R env es) (holes : Option (List Nat)) :
    Operand w r R env (match holes with
      | none => .arr es
      | some hs => .prim (.sparseArray hs) es) := by
  intro k h cont n
  cases n with
  | zero => exact local_outOfFuel
  | succ n =>
    have done (i : Nat) (o : Obj) := advance (n := i) (next := fun a => (.ret (.val (.obj a)), []))
      h (local_alloc o) (r := r) (R := R) fun a _ => cont i (.obj a)
    cases holes with
    | none =>
      refine elems (h.cons .arrayDone (fun _ _ => rfl)) ?_ n
      intro m vs
      cases m with
      | zero => exact local_outOfFuel
      | succ m =>
        match vs with
        | [] => exact done m (arrayObject [])
        | [a] => exact done m (arrayObject [a])
        | a :: b :: tail => exact done m (arrayObject (a :: b :: tail))
    | some hs =>
      refine elems (h.cons (.primArgs (.sparseArray hs)) (fun _ _ => rfl)) ?_ n
      intro m vs
      cases m with
      | zero => exact local_outOfFuel
      | succ m =>
        have sparse (xs : List Val) := advance (n := m) (next := fun v => (.ret (.val v), []))
          (m := Val.obj <$> alloc (sparseArrayObject hs xs)) h
          ((local_alloc _).bind' (fun _ => local_pure _)) (r := r) (R := R) fun v _ => cont m v
        match vs with
        | [] => exact sparse []
        | [a] => exact sparse [a]
        | a :: b :: tail => exact sparse (a :: b :: tail)

def Fields (w : World) (r : Nat) (R : Addr → Prop) (env : Env) (ps : List PropDef) : Prop :=
  ∀ {a : Addr}, a.region = r → ∀ {k}, Uncaught w k →
    (∀ n, Local r R (Machine.run n (.ret .unit, k) : M w Ret)) →
    ∀ n, Local r R (Machine.run n (.props env a ps, k) : M w Ret)

theorem Fields.nil : Fields w r R env [] := by
  intro a _ k _ cont n
  cases n with
  | zero => exact local_outOfFuel
  | succ n => exact cont n

/-- [PropertyDefinitionEvaluation](https://tc39.es/ecma262/#sec-runtime-semantics-propertydefinitionevaluation):
evaluate key and value in order, then define an own data property
on the fresh object, without invoking a setter. -/
theorem Fields.init {key value : Expr} {ps : List PropDef} (name : Operand w r R env key)
    (rhs : Operand w r R env value) (tail : Fields w r R env ps) :
    Fields w r R env (.init key value :: ps) := by
  intro a own k h cont n
  cases n with
  | zero => exact local_outOfFuel
  | succ n =>
    have rest := h.cons (.propsRest env a ps) (fun _ _ => rfl)
    refine name (rest.cons (.propKey env a (.init key value)) (fun _ _ => rfl)) ?_ n
    intro i v
    cases i with
    | zero => exact local_outOfFuel
    | succ i =>
      refine advance (n := i) (m := toKey v)
        (next := fun x => (.expr env value, [.propValue a x])) rest (local_lift _) ?_
      intro key _
      refine rhs (rest.cons (.propValue a key) (fun _ _ => rfl)) ?_ i
      intro j val
      cases j with
      | zero => exact local_outOfFuel
      | succ j =>
        refine advance (n := j) (m := createData a key val)
          (next := fun _ => (.ret .unit, [])) rest (local_defineOwn own key _) ?_
        intro _ _
        cases j with
        | zero => exact local_outOfFuel
        | succ j => exact tail own h cont j

theorem Operand.record {ps : List PropDef} (fields : Fields w r R env ps) :
    Operand w r R env (.obj ps) := by
  intro k h cont n
  cases n with
  | zero => exact local_outOfFuel
  | succ n =>
    refine advance (n := n) (next := fun a => (.props env a ps, [.objectDone a]))
      h (local_alloc { proto := some objectProto, props := [] }) ?_
    rintro a ⟨s, t, region, hit⟩
    refine fields ((alloc_region hit).trans region) (h.cons (.objectDone a) (fun _ _ => rfl)) ?_ n
    intro m
    cases m with
    | zero => exact local_outOfFuel
    | succ m => exact cont m (.obj a)

/-- Class keys run in the class's inner environment. -/
def MemberOperands (w : World) (r : Nat) (R : Addr → Prop) (env : Env) : List ClassMember → Prop
  | [] => True
  | .method _ e _ :: ms | .getter _ e _ :: ms | .setter _ e _ :: ms | .field _ e _ :: ms =>
    Operand w r R env e ∧ MemberOperands w r R env ms
  | .staticBlock _ :: _ => False

theorem literalMembers {ms : List ClassMember} (plain : literalClassMembers ms = true) :
    MemberOperands w r R env ms := by
  induction ms with
  | nil => exact True.intro
  | cons m ms ih =>
    cases m with
    | staticBlock => simp [literalClassMembers] at plain
    | method st key f | getter st key f | setter st key f | field st key f =>
      cases key <;> simp only [literalClassMembers, Bool.false_eq_true] at plain
      rename_i name
      exact ⟨Operand.literal (v := .str name) rfl, ih plain⟩

/-- [ClassElementEvaluation](https://tc39.es/ecma262/#sec-runtime-semantics-classelementevaluation).
A local expression is converted to a key, then a method or accessor is installed
on the fresh home object. Field keys are collected in source order. -/
theorem members {proto c : Addr} (hp : proto.region = r) (hc : c.region = r)
    (env : Env) {ms : List ClassMember} (plain : MemberOperands w r R env ms)
    (h : Uncaught w k) (cont : ∀ n keys, Local r R (Machine.run n (.ret (.keys keys), k) : M w Ret))
    (n : Nat) : Local r R (Machine.run n (.members env proto c ms, k) : M w Ret) := by
  induction ms generalizing k n with
  | nil =>
    cases n with
    | zero => exact local_outOfFuel
    | succ n => exact cont n []
  | cons m ms ih =>
    have tail (ok : MemberOperands w r R env ms) (field : Option (Bool × PropertyKey)) (i : Nat) :
        Local r R (Machine.run i (.members env proto c ms, .membersCons field :: k) : M w Ret) := by
      refine ih ok (h.cons _ (fun _ _ => rfl)) ?_ i
      intro j keys
      cases j with
      | zero => exact local_outOfFuel
      | succ j => exact cont j (field.toList ++ keys)
    cases m with
    | staticBlock => exact False.elim plain
    | method st key f | getter st key f | setter st key f | field st key f =>
      obtain ⟨operand,plain⟩ := plain
      cases n with
      | zero => exact local_outOfFuel
      | succ n =>
        refine operand (h.cons _ (fun _ _ => rfl)) ?_ n
        intro j value
        cases j with
        | zero => exact local_outOfFuel
        | succ n =>
          refine advanceBind (n := n) (m := toKey value) h (local_lift _) ?_
          intro key _
          first
          | exact tail plain (some (st, key)) n
          | have own : (if st then c else proto).region = r := by cases st <;> assumption
            refine advanceBind (n := n) h ?_ ?_
            · unfold defineMethod
              refine (local_makeClassMethod env (if st then c else proto) key _ f).bind' ?_
              exact fun _ => local_defineOwn own key _
            exact fun _ _ => tail plain none n

def simpleStatic : ClassMember → Bool
  | .field true _ init => (ClosedEval.check? (initialState World.probe 0 []) init).isSome
  | .staticBlock _ => false
  | _ => true

private theorem closedOperand {key init : Expr} (safe : simpleStatic (.field true key init) = true) :
    Operand w r R env init := by
  obtain ⟨cert, _⟩ := Option.isSome_iff_exists.mp
    (show (ClosedEval.check? (initialState World.probe 0 []) init).isSome = true from safe)
  exact Operand.evaluates fun s => (cert.exactRun w s env).done

/-- A static field runs during class evaluation. Instance fields and method
bodies are deferred. Static blocks require a separate call proof. -/
def StaticOperand (w : World) (r : Nat) (R : Addr → Prop) (env : Env) : ClassMember → Prop
  | .field true _ init => Operand w r R env init
  | .staticBlock _ => False
  | _ => True

theorem simpleStatic_operand {m : ClassMember} (safe : simpleStatic m = true) :
    StaticOperand w r R env m := by
  cases m with
  | staticBlock => contradiction
  | field st _ _ => cases st with
    | false => trivial
    | true => exact closedOperand safe
  | _ => trivial

theorem staticFields {c : Addr} (own : c.region = r) (env : Env) (n : Nat)
    {ms : List ClassMember} (safe : ∀ m ∈ ms, StaticOperand w r R env m) (keys : List (Bool × PropertyKey)) :
    Local r R (evalStaticInitializers (fun e => Machine.run n (.expr env e, []) >>= Ret.val?)
      c (staticInitializers ms keys) : M w Unit) := by
  induction ms generalizing keys with
  | nil => exact local_pure _
  | cons m ms ih =>
    obtain ⟨head, rest⟩ := List.forall_mem_cons.mp safe
    cases m with
    | method | getter | setter => exact ih rest keys
    | staticBlock => exact False.elim head
    | field st key init =>
      cases keys with
      | nil => exact ih rest []
      | cons pair ks =>
        cases st with
        | false => exact ih rest ks
        | true =>
          simp only [staticInitializers, ↓reduceIte, List.cons_append, List.nil_append, evalStaticInitializers]
          refine Local.bind' ?_ fun v => (local_defineOwn own _ _).bind' fun _ => ih rest ks
          change Operand w r R env init at head
          refine Local.bind' (head (k := []) ?_ ?_ n) ?_
          · intro m err s v t
            cases m <;> intro eq <;> cases eq
          · intro m v
            cases m <;> first | exact local_outOfFuel | exact local_pure _
          · intro v
            cases v <;> first | exact local_unknown _ | exact local_pure _

theorem localInitSelf {s t : State w} {inner : Env} {name : Name} {self : Bool}
    (region : s.region = r) (scope : selfScope env self name s = .ok inner t) (v : Val) :
    Local r R (initSelf inner self name v : M w Unit) := by
  unfold initSelf
  split
  · rename_i yes
    rw [yes] at scope
    obtain ⟨cell, found, own⟩ := selfScope_lookup scope
    apply local_initVar
    intro a lookup
    rw [found] at lookup
    cases lookup
    exact own.trans region
  · exact local_pure _

/-- Class keys run before the class name is initialized. Static fields
run afterward, with the constructor as both receiver and home object. -/
structure ClassOperands (w : World) (r : Nat) (R : Addr → Prop) (env : Env)
    (name : DisplayName) (bindName : Bool) (ms : List ClassMember) : Prop where
  keys : ∀ {s t : State w} {inner}, s.region = r → selfScope env bindName name.spelling s = .ok inner t →
    MemberOperands w r R inner ms
  fields : ∀ {s t : State w} {inner}, s.region = r → selfScope env bindName name.spelling s = .ok inner t →
    ∀ (c : Addr) (m : ClassMember), m ∈ ms →
      StaticOperand w r R {inner with this := .obj c, home := some c} m

/-- [ClassDefinitionEvaluation](https://tc39.es/ecma262/#sec-runtime-semantics-classdefinitionevaluation)
for base classes with local keys and static field initializers.
Member bodies and instance field initializers are stored, not executed. -/
theorem Operand.baseClassScoped (name : DisplayName) (self : Bool) (ctor : Func)
    {ms : List ClassMember} (checked : ClassOperands w r R env name self ms) :
    Operand w r R env (.cls name self ctor ms) := by
  intro k h cont n
  cases n with
  | zero => exact local_outOfFuel
  | succ n =>
    refine advanceBind (n := n) h (local_selfScope env self name.spelling) ?_
    rintro inner ⟨s, t, region, scope⟩
    simp only [baseClassStart, bind_assoc, pure_bind]
    refine advanceBind (n := n) h (local_alloc _) ?_
    rintro proto ⟨_, _, hr, hp⟩
    have protoOwn := (alloc_region hp).trans hr
    refine advanceBind (n := n) h (local_alloc _) ?_
    rintro c ⟨_, _, hr, hc⟩
    have ctorOwn := (alloc_region hc).trans hr
    refine advanceBind (n := n) h (local_initializeObj protoOwn _) ?_
    intro _ _
    let closed := { inner with home := some proto }.capture (ctor.free ++ freeMembers ms)
    refine members protoOwn ctorOwn inner (checked.keys region scope)
      (h.cons (.baseClassMembers inner name self ctor ms c closed) (fun _ _ => rfl)) ?_ n
    intro i keys
    cases i with
    | zero => exact local_outOfFuel
    | succ i =>
      refine advance (n := i) (next := fun v => (.ret (.val v), [])) h ?_ (fun v _ => cont i v)
      unfold baseClassFinish
      refine (local_modifyObj ctorOwn _).bind' fun _ => ?_
      refine Local.bind' ?_ fun _ => ?_
      · exact localInitSelf region scope _
      · exact (staticFields ctorOwn _ i (checked.fields region scope c) keys).bind' fun _ => local_pure _

/-- Host-backed keys still use closed static field initializers. -/
theorem Operand.baseClassWith (name : DisplayName) (self : Bool) (ctor : Func)
    {ms : List ClassMember} (plain : ∀ inner, MemberOperands w r R inner ms) (safe : ms.all simpleStatic = true) :
    Operand w r R env (.cls name self ctor ms) :=
  Operand.baseClassScoped name self ctor ⟨fun _ _ => plain _, fun _ _ _ m mem =>
    simpleStatic_operand (List.all_eq_true.mp safe m mem)⟩

theorem Operand.baseClass (name : DisplayName) (self : Bool) (ctor : Func)
    {ms : List ClassMember} (plain : literalClassMembers ms = true) (safe : ms.all simpleStatic = true) :
    Operand w r R env (.cls name self ctor ms) :=
  Operand.baseClassWith name self ctor (fun _ => literalMembers plain) safe

theorem uncaughtNil : Uncaught w [] := by
  intro m err s v t
  cases m <;> intro he <;> cases he

theorem declarationFrame {x : Name} (own : ∀ c, env.vars.lookup x = some c → c.region = r)
    (kind : DeclKind) (m : Nat) (v : Val) :
    Local r R (Machine.run m (.ret (.val v), [.declStmt env kind x]) : M w Ret) := by
  cases m with
  | zero => exact local_outOfFuel
  | succ m =>
    have finish {op : M w Unit} (action : Local r R op) :=
      advance (n := m) (next := fun _ => (.ret (.flow .normal), [])) uncaughtNil action fun _ _ => by
        cases m with
        | zero => exact local_outOfFuel
        | succ m => exact local_pure _
    cases kind <;> first | exact finish (local_writeVar own v) | exact finish (local_initVar own v)

theorem declaration {e : Expr} {x : Name} (operand : Operand w r R env e)
    (own : ∀ c, env.vars.lookup x = some c → c.region = r) (kind : DeclKind) (n : Nat) :
    Local r R (Machine.execStmt n env (.decl kind x e) : M w Flow) := by
  unfold Machine.execStmt
  apply Local.bind'
  · cases n with
    | zero => exact local_outOfFuel
    | succ n =>
      exact operand (uncaughtNil.cons (.declStmt env kind x) (fun _ _ => rfl)) (declarationFrame own kind) n
  · intro v
    cases v <;> first | exact local_unknown _ | exact local_pure _

/-- Class evaluation can extend the lexical environment before the address
of its self binding is known. Check reads by name and discharge their
addresses in the environment where the operand actually runs. -/
def Readable (r : Nat) (R : Addr → Prop) (env : Env) (allows : Name → Bool) : Prop :=
  ∀ x, allows x = true → ∀ c, env.vars.lookup x = some c → R c ∨ c.region = r

def classReads (allows : Name → Bool) (self : Bool) (name x : Name) : Bool :=
  (self && x == name) || allows x

theorem Readable.innerScope {allows : Name → Bool} {self : Bool} {name : Name}
    {s t : State w} {inner : Env} (reads : Readable r R env allows) (region : s.region = r)
    (scope : selfScope env self name s = .ok inner t) :
    Readable r R inner (classReads allows self name) := by
  cases self with
  | false =>
    change Res.ok env s = _ at scope
    cases scope
    exact reads
  | true =>
    simp only [selfScope, ↓reduceIte, declare] at scope
    obtain ⟨frame, u, made, scope⟩ := bind_ok scope
    unfold newCells at made
    obtain ⟨a, _, alloc, rest⟩ := bind_ok made
    unfold newCells at rest
    cases rest
    cases scope
    intro x allowed c found
    by_cases same : x = name
    · subst x
      simp at found
      subst c
      exact .inr ((newCell_region alloc).trans region)
    · simp [classReads, same] at allowed
      simp [List.lookup_cons, show (x == name) = false by simpa using same] at found
      exact reads x allowed c found

theorem Readable.classScope {allows : Name → Bool} {self : Bool} {name : Name}
    {s t : State w} {inner : Env} (reads : Readable r R env allows) (region : s.region = r)
    (scope : selfScope env self name s = .ok inner t) (ctor : Addr) :
    Readable r R {inner with this := .obj ctor, home := some ctor} (classReads allows self name) :=
  reads.innerScope (inner := inner) region scope

mutual
/-- Capture saves addresses. Only actual GetBindingValue operations
must exclude the region of the unit we cross. -/
def checkUnder (allows : Name → Bool) : (e : Expr) →
    Option (PLift (∀ w r R env, Readable r R env allows → Operand w r R env e))
  | .var x =>
    if safe : allows x then some ⟨fun _ _ _ _ reads => Operand.readLocal (reads x safe)⟩
    else none
  | .unary op e => do
    if plain : op ≠ .typeof then
      let ⟨operand⟩ ← checkUnder allows e
      return ⟨fun w r R env h => Operand.unary plain (operand w r R env h)⟩
    else none
  | .binary op a b => do
    if plain : op ≠ .add then
      let ⟨left⟩ ← checkUnder allows a
      let ⟨right⟩ ← checkUnder allows b
      return ⟨fun w r R env h => Operand.binary plain (left w r R env h) (right w r R env h)⟩
    else none
  | .func f => some ⟨fun _ _ _ _ _ => Operand.func f⟩
  | .cls name self ctor ms => do
    if keys : literalClassMembers ms then
      let ⟨safe⟩ ← statics (classReads allows self name.spelling) ms
      return ⟨fun w r R _ h => Operand.baseClassScoped name self ctor ⟨fun _ _ => literalMembers keys,
        fun region scope c => safe w r R _ (h.classScope region scope c)⟩⟩
    else none
  | .regexp data => some ⟨fun _ _ _ _ _ => Operand.regexp data⟩
  | .arr es => do
    let ⟨ok⟩ ← elements allows es
    return ⟨fun w r R env h => Operand.array (ok w r R env h) none⟩
  | .prim (.sparseArray holes) es => do
    let ⟨ok⟩ ← elements allows es
    return ⟨fun w r R env h => Operand.array (ok w r R env h) (some holes)⟩
  | .obj ps => do
    let ⟨ok⟩ ← fields allows ps
    return ⟨fun w r R env h => Operand.record (ok w r R env h)⟩
  | e =>
    match hit : e.literalValue? with
    | some _ => some ⟨fun _ _ _ _ _ => Operand.literal hit⟩
    | none => none

def elements (allows : Name → Bool) : (es : List Expr) →
    Option (PLift (∀ w r R env, Readable r R env allows → Elements w r R env es))
  | [] => some ⟨fun _ _ _ _ _ => Elements.nil⟩
  | e :: es => do
    if plain : e.argument.1 = false then
      let ⟨head⟩ ← checkUnder allows e
      let ⟨tail⟩ ← elements allows es
      return ⟨fun w r R env h => Elements.cons plain (head w r R env h) (tail w r R env h)⟩
    else none

def fields (allows : Name → Bool) : (ps : List PropDef) →
    Option (PLift (∀ w r R env, Readable r R env allows → Fields w r R env ps))
  | [] => some ⟨fun _ _ _ _ _ => Fields.nil⟩
  | .init k v :: ps => do
    let ⟨key⟩ ← checkUnder allows k
    let ⟨value⟩ ← checkUnder allows v
    let ⟨tail⟩ ← fields allows ps
    return ⟨fun w r R env h => Fields.init (key w r R env h) (value w r R env h) (tail w r R env h)⟩
  | _ => none

def statics (allows : Name → Bool) : (ms : List ClassMember) →
    Option (PLift (∀ w r R env, Readable r R env allows → ∀ m ∈ ms, StaticOperand w r R env m))
  | [] => some ⟨by simp⟩
  | m :: ms => do
    let ⟨tail⟩ ← statics allows ms
    if simple : simpleStatic m then
      return ⟨fun w r R env h => List.forall_mem_cons.mpr ⟨simpleStatic_operand simple, tail w r R env h⟩⟩
    else
      match member : m with
      | .field true _ init => do
        let ⟨head⟩ ← checkUnder allows init
        return ⟨fun w r R env h => List.forall_mem_cons.mpr
          ⟨by rw [member]; exact head w r R env h, tail w r R env h⟩⟩
      | _ => none
end

def checkWith (r : Nat) (reads : Addr → Prop) [DecidablePred reads] (env : Env) (e : Expr) :
    Option (PLift (∀ w, Operand w r reads env e)) := do
  let ⟨checked⟩ ← checkUnder (fun x => (env.vars.lookup x).any (fun c => decide (reads c))) e
  return ⟨fun w => checked w r reads env fun _ safe _ found => .inl (by simpa [found] using safe)⟩

def check (r peer : Nat) (env : Env) :=
  checkWith r (fun c => c.region ≠ peer+1) env

/-- Syntax and linked ownership determine locality independently of the
host world and budget. The same evidence is usable after suspension. -/
def localFor? (peer : Nat) : (u : LinkedUnit) →
    Option (PLift (∀ w fuel, Local (u.id+1) (fun c => c.region ≠ peer+1)
      (Machine.execStmt fuel u.env u.stmt : M w Flow)))
  | (id, .decl kind x e, env) => do
    if own : LinkedBehavior.inRegion (id+1) env x then
      let ⟨h⟩ ← check (id+1) peer env e
      return ⟨fun w fuel => declaration (h w) (fun _ found => LinkedBehavior.inRegion_owns own found) kind fuel⟩
    else none
  | _ => none

def local? (w : World) (n peer : Nat) (u : LinkedUnit) :=
  (localFor? peer u).map fun h => PLift.up (h.down w (n+8))

end Debundle.Checker.MachineRegion
end
