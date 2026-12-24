module

public import Checker.Machine.ClassWorld
public import Checker.Machine.IteratorKey
public import Checker.Machine.Region
public import EsmSplit.CoreJS.Machine.ReadEval

public section

namespace Debundle.Checker.MachineClassMembers

open CoreJS CoreJS.Machine CoreJS.LinkedBehavior

variable {G : World → Prop} {env : Env} {proto c : Addr} {s : State World.probe}

/-- Enter the key expression, evaluate it and install the member. The
membersCons frame will collect the field key after the remaining members. -/
structure Head (G : World → Prop) (env : Env) (proto c : Addr) (s : State World.probe) (m : ClassMember) where
  ticks : Nat
  next : State World.probe
  field : Option (Bool × PropertyKey)
  short : ∀ (w : World), G w → ∀ d ms k n, n < ticks →
    Machine.run n (.members env proto c (m :: ms), k) (linkState w d s) = .fuel
  step : ∀ (w : World), G w → ∀ d ms k n,
    Machine.run (n+ticks) (.members env proto c (m :: ms), k) (linkState w d s) =
      Machine.run n (.members env proto c ms, .membersCons field :: k) (linkState w d next)

abbrev SymbolRead (G : World → Prop) := ∀ w, G w → MachineIteratorKey.Stable w

structure Key (G : World → Prop) (e : Expr) where
  ticks : Nat
  value : Val
  key : PropertyKey
  short : ∀ w, G w → ∀ (s : State w) env k n, n < ticks →
    Machine.run n (.expr env e,k) s = .fuel
  read : ∀ w, G w → ∀ (s : State w) env, Evaluates s env e ticks value s
  convert : ∀ w, (toKey value : M w PropertyKey) = pure key

def key? (stable : Option (PLift (SymbolRead G))) : (e : Expr) → Option (Key G e)
  | .str a => do
    let some key := a.toString?.attach | none
    return ⟨1,.str a,.str key.val,by
      intro w hw s env k n low
      obtain rfl : n = 0 := by omega
      rfl, fun _ _ _ _ _ _ => rfl,fun _ => stringKey key.property⟩
  | .get (.prim (.globalRef "Symbol") []) (.str name) => do
    let ⟨native⟩ ← stable
    if h : name = "iterator" then
      return by
        subst name
        exact ⟨7,.symbol (.wellKnown .iterator),.symbol (.wellKnown .iterator),
          fun w hw s _ => MachineIteratorKey.short (native w hw) s,
          fun w hw s _ => MachineIteratorKey.evaluates (native w hw) s,fun _ => rfl⟩
    else none
  | _ => none

theorem Key.operand {w : World} {e : Expr} {r : Nat} {R : Addr → Prop}
    (key : Key G e) (hw : G w) : MachineRegion.Operand w r R env e := by
  intro k _ cont n
  by_cases low : n < key.ticks
  · intro s t v u _ hit
    rw [key.short w hw s env k n low] at hit
    cases hit
  obtain ⟨j,rfl⟩ : ∃ j, n = j + key.ticks := ⟨n - key.ticks, by omega⟩
  have done : (Machine.run (j+key.ticks) (.expr env e,k) : M w Ret) =
      Machine.run j (.ret (.val key.value),k) := by
    funext s
    exact key.read w hw s env k j
  rw [done]
  exact cont j _

def operands? (stable : Option (PLift (SymbolRead G))) : (ms : List ClassMember) →
    Option (PLift (∀ w, G w → ∀ r R env, MachineRegion.MemberOperands w r R env ms))
  | [] => some ⟨fun _ _ _ _ _ => True.intro⟩
  | .method _ e _ :: ms | .getter _ e _ :: ms | .setter _ e _ :: ms | .field _ e _ :: ms => do
    let key ← key? stable e
    let ⟨tail⟩ ← operands? stable ms
    return ⟨fun w hw r R env => ⟨key.operand hw, tail w hw r R env⟩⟩
  | _ => none

/-- A lexical key is known at the current member's entry, after creating
the class name binding and installing all preceding members. -/
structure KeyAt (G : World → Prop) (s : State World.probe) (env : Env) (e : Expr) where
  ticks : Nat
  value : Val
  key : PropertyKey
  eval : ∀ w, G w → ∀ d, ExactEval (linkState w d s) env e ticks value (linkState w d s)
  convert : ∀ w, (toKey value : M w PropertyKey) = pure key

/-- Only primitive property keys pass. In particular this never calls
ToPrimitive on an object or inspects a host value. -/
def propertyKey? : (v : Val) → Option {k : PropertyKey // ∀ w, (toKey v : M w PropertyKey) = pure k}
  | .str a => do
    let ⟨name, hit⟩ ← a.toString?.attach
    return ⟨.str name, fun _ => stringKey hit⟩
  | .symbol sym =>
    if ok : sym.keyable then
      some ⟨.symbol sym, by intro w; simp only [toKey, ok, ↓reduceIte]; rfl⟩
    else none
  | _ => none

def keyAt? (stable : Option (PLift (SymbolRead G))) (s : State World.probe) (env : Env) :
    (e : Expr) → Option (KeyAt G s env e)
  | .var x => do
    let read ← ReadEval.check? s env (.var x)
    let ⟨key, convert⟩ ← propertyKey? read.value
    return ⟨read.cost, read.value, key,
      fun w _ d => read.exactRun (linkState w d s) (fun _ _ => rfl), convert⟩
  | e => do
    let key ← key? stable e
    return ⟨key.ticks, key.value, key.key,
      fun w hw d => ⟨key.read w hw (linkState w d s) env, key.short w hw _ _⟩, key.convert⟩

open MachineRegion in
private def scopedKey? (allows live : Name → Bool) : (e : Expr) →
    Option (PLift (∀ w r R env, Readable r R env allows → Operand w r R env e))
  | .str a => some ⟨fun _ _ _ _ _ => Operand.literal (v := .str a) rfl⟩
  | .var x => do
    guard (live x)
    if ok : allows x then return ⟨fun _ _ _ _ h => Operand.readLocal (h x ok)⟩
    else none
  | _ => none

open MachineRegion in
private def scopedKeys? (allows live : Name → Bool) : (ms : List ClassMember) →
    Option (PLift (∀ w r R env, Readable r R env allows → MemberOperands w r R env ms))
  | [] => some ⟨fun _ _ _ _ _ => True.intro⟩
  | .method _ e _ :: ms | .getter _ e _ :: ms | .setter _ e _ :: ms | .field _ e _ :: ms => do
    let ⟨key⟩ ← scopedKey? allows live e
    let ⟨tail⟩ ← scopedKeys? allows live ms
    return ⟨fun w r R env h => ⟨key w r R env h, tail w r R env h⟩⟩
  | _ => none

open MachineRegion in
/-- A key reads the inner scope before initSelf. A matching class name
therefore shadows even a live outer binding. The peer may change neither
the key's cell nor any input read by an eager static initializer. -/
def scoped? {w : World} (s : State w) (r peer : Nat) (env : Env) (name : DisplayName)
    (self : Bool) (ms : List ClassMember) :
    Option (PLift (ClassOperands w r (fun a => a.region ≠ peer+1) env name self ms)) := do
  let allows := fun z => (env.vars.lookup z).any (fun c => c.region != peer+1)
  let live := fun z => !(self && z == name.spelling) &&
    match readVar env z s with
    | .ok v _ => (propertyKey? v).isSome
    | _ => false
  let ⟨keys⟩ ← scopedKeys? (classReads allows self name.spelling) live ms
  let ⟨fields⟩ ← statics (classReads allows self name.spelling) ms
  have reads : Readable r (fun a => a.region ≠ peer+1) env allows :=
    fun _ allowed _ found => .inl (by simpa [allows, found] using allowed)
  return ⟨⟨fun region scope => keys w _ _ _ (reads.innerScope region scope),
    fun region scope c => fields w _ _ _ (reads.classScope region scope c)⟩⟩

open MachineRegion in
def local? {w : World} (s : State w) (n peer : Nat) : (u : LinkedUnit) →
    Option (PLift (Local (u.id+1) (fun c => c.region ≠ peer+1)
      (Machine.execStmt (n+8) u.env u.stmt : M w Flow)))
  | (id, .decl kind x (.cls name self ctor ms), env) => do
    if own : LinkedBehavior.inRegion (id+1) env x then
      let ⟨checked⟩ ← scoped? s (id+1) peer env name self ms
      return ⟨declaration (Operand.baseClassScoped name self ctor checked)
        (fun _ found => inRegion_owns own found) kind _⟩
    else none
  | _ => none

/-- [ClassElementEvaluation](https://tc39.es/ecma262/#sec-runtime-semantics-classelementevaluation)
charges one transition on each side of the key expression. The member
frame either installs a method or retains a field key for initialization. -/
private def KeyAt.head {e : Expr} (key : KeyAt G s env e) (m : ClassMember)
    (field : Option (Bool × PropertyKey)) (t : State World.probe)
    (enter : ∀ {w} (u : State w) ms k n,
      Machine.run (n+1) (.members env proto c (m :: ms),k) u =
        Machine.run n (.expr env e,.memberKey env proto c m ms :: k) u)
    (install : ∀ w d ms n, resume (hooks w n) (.val key.value)
      (.memberKey env proto c m ms) (linkState w d s) =
        .ok (.members env proto c ms, [.membersCons field]) (linkState w d t)) :
    Head G env proto c s m :=
  ⟨key.ticks+2, t, field, by
    intro w hw d ms k n low
    cases n with
    | zero => rfl
    | succ n =>
      rw [enter]
      by_cases small : n < key.ticks
      · exact (key.eval w hw d).short _ _ small
      rw [show n = 0 + key.ticks by omega, (key.eval w hw d).done]
      rfl, by
    intro w hw d ms k n
    rw [show n + (key.ticks+2) = (n+1+key.ticks)+1 by omega, enter, (key.eval w hw d).done]
    change ((Next.over k <$> guarded (resume (hooks w n) (.val key.value)
      (.memberKey env proto c m ms))) >>= Machine.run n) (linkState w d s) = _
    simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, install] <;> rfl⟩

private def member (st : Bool) (a : Expr) (f : Func) : MethodKind → ClassMember
  | .method => .method st a f
  | .getter => .getter st a f
  | .setter => .setter st a f

private def method? (stable : Option (PLift (SymbolRead G))) (env : Env) (proto c : Addr) (s : State World.probe)
    (st : Bool) (a : Expr) (f : Func) (kind : MethodKind) :
    Option (Head G env proto c s (member st a f kind)) := do
  let key ← keyAt? stable s env a
  let home := if st then c else proto
  let .isTrue own := (inferInstance : Decidable (home.region ≠ 0)) | none
  match made : defineMethod env home home key.key false kind f s with
  | .ok () t =>
    return key.head (member st a f kind) none t (by intros; cases kind <;> rfl) (by
      intro w d ms n
      have done := defineMethod_from_probe own made w d
      unfold home at done
      cases kind <;> simp only [member, resume, Ret.val?, pure_bind, key.convert w,
        M.bind_apply, done] <;> rfl)
  | _ => none

private def head? (stable : Option (PLift (SymbolRead G))) (env : Env) (proto c : Addr) (s : State World.probe) :
    (m : ClassMember) → Option (Head G env proto c s m)
  | .method st a f => method? stable env proto c s st a f .method
  | .getter st a f => method? stable env proto c s st a f .getter
  | .setter st a f => method? stable env proto c s st a f .setter
  | .field st a init => do
    let key ← keyAt? (G := G) none s env a
    return key.head (.field st a init) (some (st, key.key)) s (by intros; rfl) (by
      intro w d ms n
      simp only [resume, Ret.val?, pure_bind, key.convert w]
      rfl)
  | _ => none

/-- One return per member after its key and installation, plus the final
empty-list tick. No method body runs while creating its closure. -/
structure Budget (G : World → Prop) (env : Env) (proto c : Addr) (s : State World.probe) (ms : List ClassMember) where
  ticks : Nat
  next : State World.probe
  keys : List (Bool × PropertyKey)
  short : ∀ (w : World), G w → ∀ d k n, n < ticks →
    Machine.run n (.members env proto c ms, k) (linkState w d s) = .fuel
  run : ∀ (w : World), G w → ∀ d k n,
    Machine.run (n + ticks) (.members env proto c ms, k) (linkState w d s) =
      Machine.run n (.ret (.keys keys), k) (linkState w d next)

-- Inline so the caller can release the head before recursion. Keeping
-- first.next live across the call copies the heap on every method install.
@[inline]
private def prepend {m ms} (first : Head G env proto c s m)
    (tail : Budget G env proto c first.next ms) : Budget G env proto c s (m :: ms) :=
  ⟨first.ticks + tail.ticks + 1, tail.next, first.field.toList ++ tail.keys, by
    intro w hw d k n low
    by_cases tiny : n < first.ticks
    · exact first.short w hw d ms k n tiny
    obtain ⟨j, rfl⟩ : ∃ j, n = j+first.ticks := ⟨n-first.ticks, by omega⟩
    rw [first.step w hw]
    by_cases short : j < tail.ticks
    · exact tail.short w hw d _ j short
    rw [show j = 0 + tail.ticks by omega, tail.run w hw]
    rfl, by
    intro w hw d k n
    rw [show n + (first.ticks + tail.ticks + 1) = (n+1 + tail.ticks) + first.ticks by
      omega, first.step w hw, tail.run w hw]
    rfl⟩

def check? (stable : Option (PLift (SymbolRead G))) (env : Env) (proto c : Addr) (s : State World.probe) :
    (ms : List ClassMember) → Option (Budget G env proto c s ms)
  | [] => some ⟨1, s, [], by
      intro w _ d k n low
      have : n = 0 := by simpa using low
      subst n; rfl, by intro w _ d k n; rfl⟩
  | m :: ms => do
    let first ← head? stable env proto c s m
    let rest ← check? stable env proto c first.next ms
    return prepend first rest

end Debundle.Checker.MachineClassMembers

end
