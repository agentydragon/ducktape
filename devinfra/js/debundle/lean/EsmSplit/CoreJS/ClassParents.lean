module

public import EsmSplit.CoreJS.ClassOrigin
public import EsmSplit.CoreJS.Scope

@[expose] public section

namespace CoreJS

variable {W : World}

/-- The intrinsic constructor and its instance prototype remain distinct.
Selecting both parents invokes no program code and leaves the heap unchanged. -/
theorem classParents_collections (call : Call W) (s : State W) :
    classParents call (.host CollectionKind.map.identity) s =
      .ok (mapConstructorLink, some (collectionProto .map)) s ∧
    prototypeValue mapConstructorLink = .host CollectionKind.map.identity ∧
    classParents call (.host CollectionKind.set.identity) s =
      .ok (setConstructorLink, some (collectionProto .set)) s ∧
    prototypeValue setConstructorLink = .host CollectionKind.set.identity := by
  have map : observedHostProperty CollectionKind.map.identity "prototype" = false := by
    have other : CollectionKind.map.identity.startsWith "window." = false :=
      String.startsWith_string_eq_false_iff.mpr (by decide)
    unfold observedHostProperty
    rw [other]
    rfl
  have set : observedHostProperty CollectionKind.set.identity "prototype" = false := by
    have other : CollectionKind.set.identity.startsWith "window." = false :=
      String.startsWith_string_eq_false_iff.mpr (by decide)
    unfold observedHostProperty
    rw [other]
    rfl
  refine ⟨?_, rfl, ?_, rfl⟩
  · have read : getProp call (.host CollectionKind.map.identity) (.str "prototype") s =
        .ok (.obj (collectionProto .map)) s := by
      change hostMember _ _ s = _
      simp only [hostMember, map, Bool.false_eq_true, ↓reduceIte]
      rfl
    have ctor : isConstructor (.host CollectionKind.map.identity) s = .ok true s := by rfl
    simp only [classParents, classParentsNonNull, M.bind_apply, ctor, Bool.not_true, Bool.false_eq_true,
      ↓reduceIte, read]
    rfl
  · have read : getProp call (.host CollectionKind.set.identity) (.str "prototype") s =
        .ok (.obj (collectionProto .set)) s := by
      change hostMember _ _ s = _
      simp only [hostMember, set, Bool.false_eq_true, ↓reduceIte]
      rfl
    have ctor : isConstructor (.host CollectionKind.set.identity) s = .ok true s := by rfl
    simp only [classParents, classParentsNonNull, M.bind_apply, ctor, Bool.not_true, Bool.false_eq_true,
      ↓reduceIte, read]
    rfl

/-- A default subclass dispatches through its current parent link. Allocation
uses the prototype of the original new target and the state *after* reading
it, even when a getter changed that state. -/
theorem constructTarget_derived_collection {s t : State W} {child parent proto : Addr} {c p : Obj}
    {k : CollectionKind} (supported : k = .map ∨ k = .set)
    (classAt : s.objAt child = some c) (plain : c.proxy = none) (derived : c.code = some .derived)
    (link : c.proto = some parent) (baseAt : s.objAt parent = some p) (direct : p.proxy = none)
    (base : p.code = some (.host k.identity)) (n : Nat) (target : Val)
    (read : getProp (callFn n) target (.str "prototype") s = .ok (.obj proto) t) :
    constructTarget (n + 2) target (.obj child) [] s =
      (do return Val.obj (← alloc { collectionObject k with proto := some proto })) t := by
  have capable : isConstructor (.obj parent) s = .ok true s := by
    simp only [isConstructor, M.bind_apply, getNonProxyObj, baseAt, direct, Option.isSome_none,
      Bool.false_eq_true, ↓reduceIte, base]
    rcases supported with rfl | rfl <;> rfl
  have dispatch : constructTarget (n + 2) target (.obj child) [] s =
      constructCollectionParent (callFn n) k.identity target [] s := by
    simp only [constructTarget, dispatchConstruct, M.bind_apply, getNonProxyObj, classAt, plain, derived,
      Option.isSome_none, Bool.false_eq_true, ↓reduceIte, link, constructParent, capable, baseAt, direct, base]
    rcases supported with rfl | rfl <;> rfl
  rw [dispatch]
  simp only [constructCollectionParent, List.isEmpty_nil, ↓reduceIte, M.bind_apply, read]
  rcases supported with rfl | rfl <;> rfl

theorem State.objectCount_pos_of_objAt {s : State W} {a : Addr} {o : Obj}
    (hObj : s.objAt a = some o) : 0 < s.objectCount := by
  unfold State.objAt at hObj
  obtain ⟨region, hRegion, hLookup⟩ := Option.bind_eq_some_iff.mp hObj
  have hIndex := (Array.getElem?_eq_some_iff.mp hLookup).1
  rw [State.objectCount, ← Array.foldl_toList, ← List.foldl_map (f := Array.size) (g := (· + ·)), ←
    List.sum_eq_foldl]
  exact
    List.sum_pos_iff_exists_pos_nat.mpr
      ⟨region.size,
        List.mem_map_of_mem (f := Array.size)
          (Array.mem_toList_iff.mpr (Array.mem_of_getElem? hRegion)),
        Nat.zero_lt_of_lt hIndex⟩

/-- An own data property resolves on the first lookup step in every world. Reading it
returns its value without calling a getter, traversing the prototype, or mutating the heap. -/
theorem getProp_ownData {s : State W} {a : Addr} {o : Obj} {key : String} {v : Val} {w e c : Bool}
    (call : Call W) (hObj : s.objAt a = some o) (ordinary : o.proxy = none)
    (hp : o.props.lookup (PropertyKey.str key) = some (.data v w e c)) :
    getProp call (.obj a) (.str key) s = .ok v s := by
  have noProxy : proxyLookup s a key = none := by
    cases count : s.objectCount with
    | zero => simp [proxyLookup, count, findOnPrototype]
    | succ n => simp [proxyLookup, count, findOnPrototype, hObj, proxyLookupStep, ordinary, propertyAt, hp]
  have hLookup : lookupProp a key s = .ok (some (.data v w e c)) s := by
    simp only [lookupProp, noProxy]
    have hCount := State.objectCount_pos_of_objAt hObj
    cases hFuel : s.objectCount with
    | zero => simp [hFuel] at hCount
    | succ n => simp [findProp, propertyAt, hObj, hp, hostConstructorLookup, hostConstructorLookupStep,
        hFuel, findOnPrototype]
  change getFrom call a (.obj a) key s = _
  rw [getFrom_of_noProxy call _ noProxy]
  simp only [getOrdinaryFromWith, M.bind_apply, hLookup]
  rfl

/-- An own data `prototype` is found at the first lookup step. Heritage evaluation returns its address without
invoking a getter or changing the state. -/
theorem classParents_ownPrototype {s : State W} {a p : Addr} {o : Obj} {f : Func} {closed : Env}
    {fields : List (PropertyKey × Expr)} {w e c : Bool} (call : Call W) (hObj : s.objAt a = some o) (ordinary : o.proxy = none)
    (hCode : o.code = some (.closure f closed fields)) (hKind : f.kind = .classCtor)
    (hProto : o.props.lookup (PropertyKey.str "prototype") = some (.data (.obj p) w e c)) :
    classParents call (.obj a) s = .ok (a, some p) s := by
  have hConstructor : isConstructor (.obj a) s = .ok true s := by
    simp only [isConstructor, M.bind_apply, getNonProxyObj, hObj, ordinary, Option.isSome_none, Bool.false_eq_true, ↓reduceIte, hCode, hKind] <;> rfl
  have hGet := getProp_ownData call hObj ordinary hProto
  simp only [classParents, classParentsNonNull, M.bind_apply, hConstructor, Bool.not_true,
    Bool.false_eq_true, ↓reduceIte, hGet]
  rfl

theorem classParents_extends {s t : State W} {a p : Addr} {o : Obj} {f : Func} {closed : Env}
    {fields : List (PropertyKey × Expr)} {w e c : Bool} (call : Call W) (h : Extends s t)
    (hObj : s.objAt a = some o) (ordinary : o.proxy = none) (hCode : o.code = some (.closure f closed fields))
    (hKind : f.kind = .classCtor)
    (hProto : o.props.lookup (PropertyKey.str "prototype") = some (.data (.obj p) w e c)) :
    classParents call (.obj a) t = .ok (a, some p) t :=
  classParents_ownPrototype call (h.objs a o hObj) ordinary hCode hKind hProto

/-- Either state can replay heritage lookup when both already contain the constructor record. -/
theorem classParents_replay {W' : World} {s : State W} {t : State W'} {a p : Addr} {o : Obj}
    {f : Func} {closed : Env} {fields : List (PropertyKey × Expr)} {w e c : Bool}
    {parents : Addr × Option Addr} (call : Call W) (call' : Call W') (hObj : s.objAt a = some o)
    (hObj' : t.objAt a = some o) (ordinary : o.proxy = none) (hCode : o.code = some (.closure f closed fields))
    (hKind : f.kind = .classCtor)
    (hProto : o.props.lookup (PropertyKey.str "prototype") = some (.data (.obj p) w e c)) :
    classParents call (.obj a) s = .ok parents s ↔
      classParents call' (.obj a) t = .ok parents t := by
  rw [classParents_ownPrototype call hObj ordinary hCode hKind hProto,
    classParents_ownPrototype call' hObj' ordinary hCode hKind hProto]
  simp

private theorem selfScope_other {env localEnv : Env} {self : Bool} {name x : Name}
    {s t : State W} (different : x ≠ name) (run : selfScope env self name s = .ok localEnv t) :
    localEnv.vars.lookup x = env.vars.lookup x := by
  cases self
  · cases run; rfl
  · simp only [selfScope, ↓reduceIte, declare] at run
    obtain ⟨frame, mid, reserve, h⟩ := bind_ok run
    unfold newCells at reserve
    obtain ⟨cell, next, _, rest⟩ := bind_ok reserve
    unfold newCells at rest
    cases rest
    cases h
    have other : (x == name) = false := by simpa using different
    simp [List.lookup, other]

/-- Successful heritage from a known class binding performs a lexical read
and an own data lookup. The remaining work only replaces the subclass's
region, including its inner name. -/
theorem derivedHeritageLocal {n id : Nat} {env : Env} {dest parent : Name} {name : DisplayName}
    {self : Bool} {members : List ClassMember} {ctor : Option (List Stmt × SuperCall × Func)}
    {s t : State W} {f : Flow} {source : Addr}
    (different : parent ≠ name.spelling) (src : env.vars.lookup parent = some source)
    (base : ClassBinding source s) (plain : plainClassMembers members = true)
    (home : ∀ c, env.vars.lookup dest = some c → c.region = id + 1)
    (run : runUnit n env id (.decl .let_ dest (.derived name self (.var parent) members ctor)) s = .ok f t) :
    ∃ action : M W Flow, Local (id + 1) (fun _ => False) action ∧ inRegion id action s = .ok f t := by
  obtain ⟨mid, step, rfl⟩ := runUnit_ok run
  cases n with
  | zero => cases step
  | succ n =>
    change ((evalExpr n env (.derived name self (.var parent) members ctor) >>= fun v =>
      initVar env dest v >>= fun _ => pure .normal) { s with region := id + 1 }) = .ok f mid at step
    obtain ⟨result, built, initializer, assign⟩ := bind_ok step
    cases n with
    | zero => cases initializer
    | succ n =>
      unfold evalExpr at initializer
      obtain ⟨localEnv, ready, scope, heritage⟩ := bind_ok initializer
      obtain ⟨v, first, parentRead, heritage⟩ := bind_ok heritage
      cases n with
      | zero => cases parentRead
      | succ n =>
        have baseAtEntry : ClassBinding source { s with region := id + 1 } := base
        have scopeExt := selfScope_keeps env self name.spelling (Extends.refl { s with region := id + 1 })
        rw [scope] at scopeExt
        obtain ⟨a, proto, ctorFun, closed, fields, mutable, binding, _, kind, obj, objAt, ordinary, code, own⟩ :=
          baseAtEntry.extend scopeExt
        have resolved := (selfScope_other different scope).trans src
        change readVar localEnv parent ready = .ok v first at parentRead
        simp only [readVar, resolved, M.bind_apply, getState, binding] at parentRead
        obtain ⟨sameValue, sameState⟩ := Res.ok.inj parentRead
        subst v
        subst first
        rw [bind_of_ok (classParents_ownPrototype (callFn (n + 1)) objAt ordinary code kind own)] at heritage
        have finish :
            (finishDerived (evalMembers (n + 1)) localEnv name self members (a, some proto) ctor : M W Val) ready =
              .ok result built := by
          simpa only [finishDerived, staticInitializers_plain plain, evalStaticInitializers] using heritage
        let action : M W Flow := do
          let e ← selfScope env self name.spelling
          let v ← finishDerived (evalMembers (n + 1)) e name self members (a, some proto) ctor
          initVar env dest v
          pure .normal
        refine ⟨action, ?_, inRegion_of (by simp only [action, bind_of_ok scope, bind_of_ok finish, assign])⟩
        refine (local_selfScope env self name.spelling).bind fun e ⟨start, _, region, rawScope⟩ => ?_
        have localSelf (v : Val) : Local (id + 1) (fun _ => False) (initSelf e self name.spelling v : M W Unit) := by
          cases self with
          | false => exact local_pure ()
          | true =>
            obtain ⟨cell, atName, localCell⟩ := selfScope_lookup rawScope
            exact local_initVar (fun c hc => by rw [atName] at hc; cases hc; exact localCell.trans region) v
        refine (local_finishDerived_plain (n + 1) e name self members (a, some proto) ctor plain localSelf).bind'
          fun v => (local_initVar home v).bind' fun _ => local_pure _

end CoreJS

end
