module

import EsmSplit.CoreJS.Machine.Frame.MachineArgumentFrame
import Operations.Machine.CallBoundary
public import Operations.Machine.Segments
import Operations.Reached.Record
import EsmSplit.CoreJS.DenseArraySpread
import EsmSplit.CoreJS.Equivalence.StateMatch
public import EsmSplit.CoreJS.Equivalence.SuspendingEquivalence
public import EsmSplit.CoreJS.Host.HostPromise

namespace EsmSplit.Approaches.Operations.WeakMapMachine

open CoreJS CoreJS.LinkedBehavior CoreJS.Machine

abbrev ps : List HostPromise := [.ecmascript]
abbrev rhs : Expr := .new (.prim (.globalRef "WeakMap") []) [.arr []]

/-- A direct read of the adder and the two iterator descriptors on the reached heap. -/
private theorem emptyInput {s : State w} {a : Addr} (array : s.objAt a = some (arrayObject []))
    (native : NativeArrayIteration s) {proto : Obj}
    (found : s.objAt (collectionProto .weakMap) = some proto) (plain : proto.proxy = none)
    (adder : proto.props.lookup (.str "set") = some (.data (.host "WeakMap.prototype.set") true false true))
    (length : denseArrayIndices 0 "WeakMap requires an empty Array iterable" (arrayObject []) 4096 = .ok []) :
    checkEmptyWeakMapInput (.obj a) s = .ok () s := by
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
  have getP : getNonProxyObj (collectionProto .weakMap) s = .ok proto s := by simp [getNonProxyObj, found, plain]
  have getA : getNonProxyObj a s = .ok (arrayObject []) s := by simp [getNonProxyObj, array, arrayObject]
  simp only [checkEmptyWeakMapInput, guardCollectionInput, isNullish, Bool.false_eq_true, ↓reduceIte,
    M.bind_apply, getP]
  rw [adder]
  change (readDenseArray Val.primitive? 0 "WeakMap requires an empty Array iterable" (.obj a) >>= fun _ => pure ()) s = _
  simp only [readDenseArray, readDenseArrayWith, M.bind_apply, iter, ite_true, advance, getA, length]
  rfl

/-- The machine visits the ambient binding once, allocates the empty array,
checks the intrinsic constructor's live heap guards, then binds the result. -/
theorem declaration {s t last : State w} {a b : Addr} {env : Env} {name : Name}
    (stable : w.StableRead (.binding "WeakMap") (.identity "%WeakMap%"))
    (made : alloc (arrayObject []) s = .ok a t)
    (guardedInput : checkEmptyWeakMapInput (.obj a) t = .ok () t)
    (built : alloc (collectionObject .weakMap) t = .ok b last) :
    Machine.execStmt 24 env (.decl .const name rhs) s =
      (initVar env name (.obj b) >>= fun _ => pure .normal) last := by
  let frames := [Frame.declStmt env .const name]
  have get := congrFun (stable.readObservedRef_eq_pure (by decide)) s
  have enter : Machine.execStmt 24 env (.decl .const name rhs) s =
      ((Next.over (.newCallee env [.arr []] :: frames) <$>
        guarded (do give (.val (← readObservedRef (.binding "WeakMap"))))) >>=
        Machine.run 19 >>= Ret.flow?) s := by rfl
  rw [enter, M.bind_apply, M.bind_apply, MachineSites.read_ok get]
  have arrayOK : (Next.over (.argHead env false [] :: .newArgs (.host "%WeakMap%") :: frames) <$>
      guarded (do give (.val (.obj (← alloc (arrayObject [])))))) s =
      .ok (.ret (.val (.obj a)), .argHead env false [] :: .newArgs (.host "%WeakMap%") :: frames) t := by
    simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, made]; rfl
  change ((Next.over (.argHead env false [] :: .newArgs (.host "%WeakMap%") :: frames) <$> guarded (do give (.val (.obj (← alloc (arrayObject [])))))) >>=
    Machine.run 14 >>= Ret.flow?) s = _
  rw [M.bind_apply, M.bind_apply, arrayOK]
  have constructOK : Machine.construct 10 (.host "%WeakMap%") (.host "%WeakMap%") [.obj a] t =
      .ok (.obj b) last := by
    change (constructEmptyWeakMap (.obj a)) t = _
    simp only [constructEmptyWeakMap, M.bind_apply, guardedInput, map_eq_pure_bind, built]; rfl
  change (Machine.run (11+3) (.ret (.val (.obj a)), .argHead env false [] ::
    .newArgs (.host "%WeakMap%") :: frames) >>= Ret.flow?) t = _
  rw [run_lastArg, run_newArgs, M.bind_apply, M.bind_apply, MachineSites.read_ok constructOK]
  exact congrFun (MachineSites.finish env name (.obj b) 7) last

abbrev At (s : State World.probe) (u : LinkedUnit) (t : State World.probe) :=
  ∀ w, HostPromise.Worlds ps w → ∀ d, inRegion u.id (Machine.execStmt 24 u.env u.stmt)
    (linkState w d s) = .ok .normal (linkState w d t)

def weak (s : State World.probe) (id : Nat) (env : Env) (name : Name) :
    Option ((t : State World.probe) × PLift (At s (id, .decl .const name rhs, env) t)) := do
  let ⟨stable⟩ ← HostPromise.observedBinding? ps "WeakMap" "%WeakMap%"
  let ⟨dest,bound⟩ ← (env.vars.lookup name).attach
  match made : alloc (arrayObject []) {s with region := id+1} with
  | .ok a t =>
    let ⟨native⟩ ← nativeArrayIteration? t
    let ⟨proto,found⟩ ← (t.objAt (collectionProto .weakMap)).attach
    let .isTrue plain := decEq proto.proxy none | none
    if adder : proto.props.lookup (.str "set") = some (.data (.host "WeakMap.prototype.set") true false true) then
      match len : denseArrayIndices 0 "WeakMap requires an empty Array iterable" (arrayObject []) 4096 with
      | .ok [] =>
        match built : alloc (collectionObject .weakMap) t with
        | .ok b last =>
          return ⟨{last.assign dest (.obj b) with region := 0}, ⟨by
            intro w hw d
            have mk := wi_alloc (display := d) w (arrayObject []) {s with region := id+1}
            rw [made] at mk
            have mc := wi_alloc (display := d) w (collectionObject .weakMap) t
            rw [built] at mc
            have guardOK := emptyInput (w := w) (s := linkState w d t) (a := a)
              (alloc_objAt mk) native found plain adder len
            have run := declaration (env := env) (name := name) (stable w hw) mk guardOK mc
            simp only [CoreJS.inRegion, M.bind_apply, modifyState, LinkedUnit.id, LinkedUnit.env, LinkedUnit.stmt]
            rw [show ({linkState w d s with region := id+1} : State w) =
              linkState w d {s with region := id+1} from rfl, run]
            simp only [M.bind_apply, initVar, bound]
            rfl⟩⟩
        | _ => none
      | _ => none
    else none
  | _ => none

def row (s : State World.probe) : (u : LinkedUnit) →
    Option ((t : State World.probe) × PLift (At s u t))
  | (id, .decl .const name (.new (.prim (.globalRef "WeakMap") []) [.arr []]), env) => weak s id env name
  | other => do
    let ⟨t, _, ⟨built⟩⟩ ← ReachedRecord.build? s other
    if fits : ReachedRecord.width other * 6 + 6 ≤ 24 then
      return ⟨t, ⟨fun w _ d => by simpa only [ite_eq_right (Nat.not_lt.mpr fits)] using built.machine w d 24⟩⟩
    else none

abbrev Prefix (link : CheckedLink p World.probe []) := (unitsOf link.linked).take 2

abbrev Run (l : CheckedLink p World.probe []) (t : State World.probe) :=
  ∀ w, HostPromise.Worlds ps w → ∀ d, Machine.runUnits 24 (Prefix l) (l.forWorld w d).ready =
    .ok () (linkState w d t)

def two (l : CheckedLink p World.probe []) :
    Option ((t : State World.probe) × PLift (Run l t)) := do
  match shape : Prefix l with
  | [a,b] =>
    let ⟨mid, ⟨first⟩⟩ ← row l.ready a
    let ⟨t, ⟨last⟩⟩ ← row mid b
    return ⟨t, ⟨by
      intro w hw d
      rw [shape]
      change (inRegion a.id (Machine.execStmt 24 a.env a.stmt) >>= fun _ =>
        inRegion b.id (Machine.execStmt 24 b.env b.stmt) >>= fun _ => pure ()) (linkState w d l.ready) = _
      simp only [M.bind_apply, first w hw d, last w hw d]
      rfl⟩⟩
  | _ => none

/-- The ordered tail runs from the state reached by this actual prefix.
A normal prefix at 24 ticks stays normal at every larger budget. -/
private theorem afterTwo {w : World} {us : List LinkedUnit} {s mid : State w}
    (hit : Machine.runUnits 24 (us.take 2) s = .ok () mid) (n : Nat) :
    Machine.runUnits (n+24) us s = Machine.runUnits (n+24) (us.drop 2) mid := by
  have more := Machine.Suspending.runUnits_le (W := w) (show 24 ≤ n+24 by omega) (us.take 2) s
  rw [hit] at more
  have done := (more.resolve_left (by simp)).symm
  calc
    _ = Machine.runUnits (n+24) (us.take 2 ++ us.drop 2) s := by rw [List.take_append_drop]
    _ = _ := by rw [MachineExchange.append, M.bind_apply, done]

/-- Check the two initializers on each link and compare the full states
before continuing with the common suffix and the machine's job drain. -/
public def check (pair : CheckedProbePair p q) :
    Option (PLift (Machine.Suspending.Equivalent .upToStop (HostPromise.Worlds [.ecmascript]) p q)) := do
  let ⟨tail⟩ ← (MachineExchange.checkOrdered ((unitsOf pair.before.linked).drop 2)
    ((unitsOf pair.after.linked).drop 2)).toOption
  let ⟨l, ⟨left⟩⟩ ← two pair.before
  let ⟨r, ⟨right⟩⟩ ← two pair.after
  let ⟨equal⟩ ← StateMatch.probe l r
  return ⟨by
    subst r
    apply Machine.Suspending.Equivalent.of_offset (k := 24)
    intro w hw d n
    apply Machine.Suspending.run_eq_of_units (pair.before.forWorld w d) (pair.after.forWorld w d)
    exact (afterTwo (left w hw d) n).trans
      ((congrFun (tail.runs w (n+22)) (linkState w d l)).trans (afterTwo (right w hw d) n).symm)⟩

end EsmSplit.Approaches.Operations.WeakMapMachine
