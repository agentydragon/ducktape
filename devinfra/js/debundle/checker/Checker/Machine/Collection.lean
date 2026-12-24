module

public import Checker.Machine.Construction
public import Checker.Machine.Object
public import Checker.Machine.Region
public import EsmSplit.CoreJS.AllocationShape
public import EsmSplit.CoreJS.DenseArraySpread
public import EsmSplit.CoreJS.Machine.Frame.MachineArgumentFrame
public import EsmSplit.CoreJS.Machine.MachineStableIntrinsic

public section

namespace Debundle.Checker.MachineCollection

open CoreJS CoreJS.Machine MachineRegion

variable {w : World} {c : CollectionKind} {env : Env}

/-- The ambient binding supplies the constructor before its arguments run. -/
@[expose] def construction (c : CollectionKind) (es : List Expr) : Expr :=
  .new (.prim (.globalRef c.global) []) es

/-- The property from which the constructor obtains its adder. -/
def adder : CollectionKind → String
  | .map | .weakMap => "set"
  | .set | .weakSet => "add"

/-- With no entries to add, all four
[collection constructors](https://tc39.es/ecma262/#sec-keyed-collections)
return the object they allocated and leave the rest of the store intact. -/
def Constructs (c : CollectionKind) (vs : List Val) (s : State w) : Prop :=
  ∀ n, construct (n+1) (.host c.identity) (.host c.identity) vs s =
    (alloc (collectionObject c) >>= fun a => pure (.obj a)) s

theorem constructEmpty (c : CollectionKind) (s : State w) : Constructs c [] s := by
  intro n
  cases c <;> rfl

/-- An undefined or null iterable returns before the adder lookup. -/
theorem constructNullish (c : CollectionKind) {v : Val} (nullish : isNullish v = true) (s : State w) :
    Constructs c [v] s := by
  intro n
  cases v <;> simp only [isNullish, Bool.false_eq_true] at nullish <;> cases c <;> rfl

private theorem emptyIndices {why : String} {o : Obj} {holes : Nat}
    (hit : denseArrayIndices 0 why o holes = .ok []) (bound : Nat) (why' : String) :
    denseArrayIndices bound why' o holes = .ok [] := by
  unfold denseArrayIndices at hit ⊢
  split at hit <;> try contradiction
  dsimp only at hit ⊢
  split at hit <;> try contradiction
  rename_i valid
  simp only [Bool.and_eq_true, decide_eq_true_eq] at valid
  have zero := Nat.le_zero.mp valid.1.2
  rw [ite_eq_left (by simp only [Bool.and_eq_true, decide_eq_true_eq]; exact ⟨⟨valid.1.1, by omega⟩, valid.2⟩), zero]
  rfl

/-- The live heap facts that make a fresh empty array an empty iterable:
an intrinsic adder and native array iteration. -/
structure NativeEntries (c : CollectionKind) (s : State w) : Prop where
  iteration : NativeArrayIteration s
  adder : ∃ o writable enumerable configurable, s.objAt (collectionProto c) = some o ∧ o.proxy = none ∧
    o.props.lookup (.str (adder c)) = some (.data
      (.host s!"{c.global}.prototype.{adder c}") writable enumerable configurable)
  length : denseArrayIndices 0 "" (arrayObject []) 4096 = .ok []

def nativeEntries? (c : CollectionKind) (s : State w) : Option (PLift (NativeEntries c s)) := do
  let ⟨iteration⟩ ← nativeArrayIteration? s
  let ⟨o,found⟩ ← (s.objAt (collectionProto c)).attach
  let .isTrue plain := decEq o.proxy none | none
  match own : o.props.lookup (.str (adder c)), length : denseArrayIndices 0 "" (arrayObject []) 4096 with
  | some (.data (.host name) writable enumerable configurable), .ok [] =>
    if same : name = s!"{c.global}.prototype.{adder c}" then
      return ⟨iteration,⟨o,writable,enumerable,configurable,found,plain,same ▸ own⟩,length⟩
    else none
  | _, _ => none

private theorem emptyRead {α : Type} {s : State w} {a : Addr} (array : s.objAt a = some (arrayObject []))
    (native : NativeArrayIteration s) (length : denseArrayIndices 0 "" (arrayObject []) 4096 = .ok [])
    (read : Val → M w α) (bound : Nat) (why : String) :
    readDenseArrayWith read bound why (.obj a) s = .ok [] s := by
  obtain ⟨⟨p,hp,op,values⟩, ⟨q,hq,oq,next⟩⟩ := native
  have iter : lookupProp a arrayIteratorKey s =
      .ok (some (.data (.host "Array.prototype.values") true false true)) s := by
    unfold lookupProp
    have counted := index_lt_objectCount hq
    have index : 1 ≤ arrayIteratorProto.index := by decide
    obtain ⟨n,count⟩ : ∃ n, s.objectCount = n+2 := ⟨s.objectCount-2, by omega⟩
    have different : arrayProto ≠ functionProto := by decide
    simp [count, findProp, proxyLookup, proxyLookupStep, hostConstructorLookup, hostConstructorLookupStep,
      different, findOnPrototype, op, propertyAt, array, hp, values, arrayObject, integerIndex,
      arrayIteratorKey, PropertyKey.string?]
    rfl
  have advance : (checkArrayIteratorNext : M w Unit) s = .ok () s := by
    simp [checkArrayIteratorNext, checkOwnDataMethod, M.bind_apply, getNonProxyObj, hq, oq, next, arrayIteratorNextValue]
    rfl
  have getA : getNonProxyObj a s = .ok (arrayObject []) s := by simp [getNonProxyObj, array, arrayObject]
  simp only [readDenseArrayWith, M.bind_apply, iter, ite_true, advance, getA, emptyIndices length bound why]
  rfl

private theorem guardNative {α : Type} {s : State w} {a : Addr} (native : NativeEntries c s)
    (empty : α) (read : M w α) :
    guardCollectionInput c (adder c) (.obj a) empty read s = read s := by
  obtain ⟨o,_,_,_,found,plain,own⟩ := native.adder
  have get : getNonProxyObj (collectionProto c) s = .ok o s := by simp [getNonProxyObj, found, plain]
  simp only [guardCollectionInput, isNullish, Bool.false_eq_true, ↓reduceIte, M.bind_apply, get, own, beq_self_eq_true]

/-- [AddEntriesFromIterable](https://tc39.es/ecma262/#sec-add-entries-from-iterable)
over an empty array. The constructor still reads its adder and acquires the
iterator, so the caller must establish both at the reached store. -/
theorem constructArray {s : State w} {a : Addr} (array : s.objAt a = some (arrayObject []))
    (native : NativeEntries c s) : Constructs c [.obj a] s := by
  intro n
  have enter {α : Type} (empty : α) (read : M w α) := guardNative (a := a) native empty read
  have entries {α : Type} (read : Val → M w α) := emptyRead array native.iteration native.length read
  cases c with
  | map =>
    change constructMap (.obj a) s = _
    simp only [adder] at enter
    simp only [constructMap, mapEntries, M.bind_apply, enter, entries, map_eq_pure_bind]
    rfl
  | set =>
    change constructPrimitiveSet (.obj a) s = _
    simp only [adder] at enter
    simp only [constructPrimitiveSet, primitiveSetEntries, primitiveSetInput, readDenseArray, M.bind_apply,
      enter, entries, map_eq_pure_bind]
    rfl
  | weakMap =>
    change (guardCollectionInput .weakMap "set" (.obj a) ()
      (readDenseArray Val.primitive? 0 "WeakMap requires an empty Array iterable" (.obj a) >>= fun _ => pure ()) >>=
        fun _ => Val.obj <$> alloc (collectionObject .weakMap)) s = _
    simp only [adder] at enter
    simp only [readDenseArray, M.bind_apply, enter, entries, map_eq_pure_bind]
    rfl
  | weakSet =>
    change constructWeakSet (.obj a) s = _
    simp only [adder] at enter
    simp only [constructWeakSet, weakSetKeys, readDenseArray, M.bind_apply, enter, entries, map_eq_pure_bind]
    rfl

abbrev Native (w : World) (c : CollectionKind) :=
  w.StableRead (.binding c.global) (.identity c.identity)

private theorem callee (native : Native w c) (env : Env) (es : List Expr) (k : List Frame) (n : Nat) :
    (Machine.run (n+5) (.expr env (construction c es), k) : M w Ret) =
      Machine.run n (.args env es, .newArgs (.host c.identity) :: k) :=
  MachineConstruction.callee native (by cases c <;> decide) env es k n

/-- Construction starts in the store left by the arguments, and allocates
only after the constructor has consumed them. -/
theorem evaluates {s mid t : State w} {es : List Expr} {vs : List Val} {ticks : Nat} {a : Addr}
    (native : Native w c)
    (args : ∀ k n, Machine.run (n+ticks) (.args env es, k) s = Machine.run n (.ret (.vals vs), k) mid)
    (empty : Constructs c vs mid) (made : alloc (collectionObject c) mid = .ok a t) :
    Evaluates s env (construction c es) (ticks+6) (.obj a) t := by
  intro k n
  rw [show n+(ticks+6) = n+1+ticks+5 by omega, callee native, args, run_newArgs]
  cases n with
  | zero => rfl
  | succ n =>
    apply resumeValue
    rw [empty, M.bind_apply, made]
    rfl

/-- Arguments whose evaluation and consumption read no store. Construction
then depends only on the ambient binding, so it can cross a peer's writes. -/
structure Closed (c : CollectionKind) (es : List Expr) where
  ticks : Nat
  values : List Val
  args : ∀ {w} env k n, (Machine.run (n+ticks) (.args env es, k) : M w Ret) = Machine.run n (.ret (.vals values), k)
  short : ∀ {w} env k n, n < ticks → (Machine.run n (.args env es, k) : M w Ret) = outOfFuel
  empty : ∀ {w} (s : State w), Constructs c values s

def closed? (c : CollectionKind) : (es : List Expr) → Option (Closed c es)
  | [] => some ⟨1,[],fun _ _ _ => rfl,fun _ _ n lt => match n, lt with | 0, _ => rfl,constructEmpty c⟩
  | [.null] => some ⟨5,[.null],fun _ _ _ => rfl,
      fun _ _ n lt => match n, lt with | 0, _ | 1, _ | 2, _ | 3, _ | 4, _ => rfl,constructNullish c rfl⟩
  | [.undef] => some ⟨5,[.undef],fun _ _ _ => rfl,
      fun _ _ n lt => match n, lt with | 0, _ | 1, _ | 2, _ | 3, _ | 4, _ => rfl,constructNullish c rfl⟩
  | _ => none

theorem operand {r R es} (native : Native w c) (x : Closed c es) : Operand w r R env (construction c es) := by
  intro k h cont n
  match n with
  | 0 | 1 | 2 | 3 => exact local_outOfFuel
  | 4 =>
    have early : (Machine.run (0+4) (.expr env (construction c es),k) : M w Ret) =
        Machine.run 0 (.ret (.val (.host c.identity)), .newCallee env es :: k) := by
      funext s
      exact Evaluates.stableBinding native (by cases c <;> decide) _ 0
    rw [show 4 = 0+4 from rfl, early]
    exact local_outOfFuel
  | n+5 =>
    rw [callee native]
    by_cases low : n < x.ticks
    · rw [x.short env _ n low]
      exact local_outOfFuel
    · obtain ⟨m,rfl⟩ : ∃ m, n = m+x.ticks := ⟨n-x.ticks, by omega⟩
      rw [x.args]
      match m with
      | 0 => exact local_outOfFuel
      | 1 => rw [run_newArgs]; exact local_outOfFuel
      | m+2 =>
        rw [run_newArgs, show construct (m+1) (.host c.identity) (.host c.identity) x.values = _ from
          funext fun s => x.empty s m]
        refine advance (next := fun v => (.ret (.val v), [])) h ?_ fun v _ => cont (m+1) v
        exact (local_alloc _).bind' fun _ => local_pure _

open CoreJS.LinkedBehavior

/-- One evaluation at the reached probe state, replayed in every admitted
world. It carries no claim about running in a different state. -/
structure Evaluation (ps : List HostPromise) (s : State World.probe) (env : Env) (e : Expr) where
  cost : Nat
  value : Val
  next : State World.probe
  step : ∀ w, HostPromise.Worlds ps w → ∀ d,
    Evaluates (linkState w d s) env e cost value (linkState w d next)

/-- An evaluation that also reads nothing outside its own region. -/
structure Initializer (ps : List HostPromise) (s : State World.probe) (env : Env) (e : Expr)
    extends Evaluation ps s env e where
  own : ∀ w, HostPromise.Worlds ps w → ∀ r, Operand w r (fun _ => False) env e

/-- Arguments evaluated at the reached state to an empty iterable. -/
private structure Input (c : CollectionKind) (s : State World.probe) (env : Env) (es : List Expr) where
  ticks : Nat
  values : List Val
  next : State World.probe
  args : ∀ w d k n, Machine.run (n+ticks) (.args env es, k) (linkState w d s) =
    Machine.run n (.ret (.vals values), k) (linkState w d next)
  empty : ∀ w d, Constructs c values (linkState w d next)

private def Closed.input {es : List Expr} (x : Closed c es) (s : State World.probe) (env : Env) : Input c s env es :=
  ⟨x.ticks,x.values,s,fun _ _ k n => congrFun (x.args env k n) _,fun _ _ => x.empty _⟩

private def input? (c : CollectionKind) (s : State World.probe) (env : Env) :
    (es : List Expr) → Option (Input c s env es)
  | [.arr []] => do
    match made : alloc (arrayObject []) s with
    | .ok a t =>
      let ⟨native⟩ ← nativeEntries? c t
      have linked w d := (wi_alloc (display := d) w (arrayObject []) s).trans (congrArg (transportResult w d) made)
      return ⟨7,[.obj a],t,by
        intro w d k n
        change ((Next.over (.argHead env false [] :: k) <$> guarded (do
          give (.val (.obj (← alloc (arrayObject [])))))) >>= Machine.run (n+3)) (linkState w d s) = _
        simp only [map_eq_pure_bind,guarded,attempt,M.bind_apply,linked,transportResult]
        exact congrFun (run_lastArg env (.obj a) k n) _,
        fun w d => constructArray (alloc_objAt (linked w d)) ⟨native.iteration,native.adder,native.length⟩⟩
    | _ => none
  | es => (closed? c es).map (·.input s env)

private def Input.evaluation? {ps : List HostPromise} {s : State World.probe} {es : List Expr}
    (mem : HostPromise.unreplacedCollection c ∈ HostPromise.closure ps) (x : Input c s env es) :
    Option (Evaluation ps s env (construction c es)) :=
  match made : alloc (collectionObject c) x.next with
  | .ok a t => some ⟨x.ticks+6,.obj a,t,by
      intro w hw d
      have linked := wi_alloc (display := d) w (collectionObject c) x.next
      rw [made,transportResult] at linked
      exact evaluates (HostPromise.closure_worlds hw _ mem) (x.args w d) (x.empty w d) linked⟩
  | _ => none

/-- [EvaluateNew](https://tc39.es/ecma262/#sec-evaluatenew) of an unreplaced
collection constructor whose iterable supplies no entries. -/
def evaluation? (ps : List HostPromise) (s : State World.probe) (env : Env) :
    (e : Expr) → Option (Evaluation ps s env e)
  | .new (.prim (.globalRef binding) []) es => do
    let ⟨c,same,mem⟩ ← HostPromise.collection? ps binding
    let x ← input? c s env es
    let v ← x.evaluation? mem
    return by subst same; exact v
  | _ => none

def direct? (ps : List HostPromise) (s : State World.probe) (env : Env) :
    (e : Expr) → Option (Initializer ps s env e)
  | .new (.prim (.globalRef binding) []) es => do
    let ⟨c,same,mem⟩ ← HostPromise.collection? ps binding
    let x ← closed? c es
    let v ← (x.input s env).evaluation? mem
    let h : Initializer ps s env (construction c es) :=
      {v with own := fun _ hw _ => operand (HostPromise.closure_worlds hw _ mem) x}
    return by subst same; exact h
  | _ => none

/-- A collection as the first value of a fresh object. The remaining
fields run on the store containing both allocations and the first write. -/
def record? (ps : List HostPromise) (s : State World.probe) (env : Env) :
    (e : Expr) → Option (Initializer ps s env e)
  | .obj (.init (.str text) rhs :: tail) => do
    let ⟨key,decoded⟩ ← text.toString?.attach
    match made : alloc { proto := some objectProto, props := [] } s with
    | .ok a t =>
      let .isTrue own := (inferInstance : Decidable (a.region ≠ 0)) | none
      let field ← direct? ps t env rhs
      match put : createData a (.str key) field.value field.next with
      | .ok () mid =>
        let rest ← MachineObject.remaining? a own mid env tail
        return ⟨⟨field.cost+5+rest.cost+1,.obj a,rest.next,by
          intro w hw d k n
          have linked := wi_alloc (display := d) w { proto := some objectProto, props := [] } s
          rw [made,transportResult] at linked
          let enter : M w Next := do
            let addr ← alloc { proto := some objectProto, props := [] }
            pure (.props env addr (.init (.str text) rhs :: tail), [.objectDone addr])
          change ((Next.over k <$> guarded enter) >>= Machine.run (n+(field.cost+5+rest.cost))) (linkState w d s) = _
          simp only [enter,map_eq_pure_bind,guarded,attempt,M.bind_apply,linked]
          change Machine.run (n+(field.cost+5+rest.cost))
            (.props env a (.init (.str text) rhs :: tail),.objectDone a :: k) (linkState w d t) = _
          rw [MachineObject.initStep decoded (field.step w hw d) (createData_from_probe own put w d),
            ite_eq_right (by omega), show n+(field.cost+5+rest.cost)-(field.cost+5) = n+rest.cost by omega]
          exact rest.step w d k n⟩,
          fun w hw r => Operand.record (Fields.init (Operand.literal (v := .str text) rfl)
            (field.own w hw r) (rest.operand w r))⟩
      | _ => none
    | _ => none
  | _ => none

theorem finish {s t u : State w} {x : Name} {e : Expr} {kind : DeclKind} {v : Val} {cost : Nat}
    (hit : Evaluates s env e cost v t)
    (write : (if kind == .var then writeVar env x v else initVar env x v) t = .ok () u) (n : Nat) :
    Machine.execStmt (n+3+cost+1) env (.decl kind x e) s = .ok .normal u := by
  change (Machine.run (n+3+cost) (.expr env e,[.declStmt env kind x]) >>= Ret.flow?) s = _
  rw [M.bind_apply,hit,← M.bind_apply,SharedPrefix.finish,M.bind_apply,write]
  rfl

/-- Normal completion of a declaration at every sufficient budget. -/
structure Completion (ps : List HostPromise) (s : State World.probe) (u : LinkedUnit) where
  ticks : Nat
  next : State World.probe
  step : ∀ w, HostPromise.Worlds ps w → ∀ d n, ticks ≤ n →
    CoreJS.inRegion u.id (Machine.execStmt n u.env u.stmt) (linkState w d s) =
      .ok .normal (linkState w d next)

structure Declaration (ps : List HostPromise) (s : State World.probe) (u : LinkedUnit)
    extends Completion ps s u where
  localStep : ∀ w, HostPromise.Worlds ps w → ∀ n,
    Local (u.id+1) (fun _ => False) (Machine.execStmt n u.env u.stmt : M w Flow)

/-- Publish an evaluated initializer: InitializeReferencedBinding for a
lexical declaration, or PutValue on a live writable cell for `var`. -/
def Evaluation.publish? {ps : List HostPromise} {s : State World.probe} {id : Nat} {e : Expr}
    (h : Evaluation ps {s with region := id+1} env e) (kind : DeclKind) (x : Name) :
    Option (Completion ps s (id, .decl kind x e, env)) := do
  let ⟨dest,bound⟩ ← (env.vars.lookup x).attach
  guard (s.cellAt dest).isSome
  let ⟨_,written⟩ ← MachineObject.publish? h.next kind env x dest h.value bound
  return ⟨h.cost+4, {h.next.assign dest h.value with region := 0},by
    intro w hw d n enough
    obtain ⟨k,rfl⟩ : ∃ k, n = k+3+h.cost+1 := ⟨n-(h.cost+4),by omega⟩
    have ran := finish (h.step w hw d) (written w d) k
    rw [CoreJS.inRegion_result]
    change Machine.execStmt _ env (.decl kind x e) {linkState w d s with region := id+1} = _ at ran
    simp only [LinkedUnit.id, LinkedUnit.stmt, LinkedUnit.env, ran]
    rfl⟩

def complete? (ps : List HostPromise) (s : State World.probe) : (u : LinkedUnit) → Option (Completion ps s u)
  | (id, .decl kind x e, env) => do
    (← evaluation? ps {s with region := id+1} env e).publish? kind x
  | _ => none

def publish? (ps : List HostPromise) (s : State World.probe)
    (check : ∀ t env e, Option (Initializer ps t env e)) : (u : LinkedUnit) → Option (Declaration ps s u)
  | (id, .decl kind x e, env) => do
    let .isTrue own := (inferInstance : Decidable (LinkedBehavior.inRegion (id+1) env x)) | none
    let h ← check {s with region := id+1} env e
    let done ← h.publish? kind x
    return {done with localStep := fun w hw =>
      MachineRegion.declaration (h.own w hw _) (fun _ hit => inRegion_owns own hit) kind}
  | _ => none

def check? (ps : List HostPromise) (s : State World.probe) : (u : LinkedUnit) → Option (Declaration ps s u) :=
  publish? ps s fun t env e => direct? ps t env e <|> record? ps t env e

end Debundle.Checker.MachineCollection

end
