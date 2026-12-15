module

public import EsmSplit.CoreJS.DenseArraySpread
public import EsmSplit.CoreJS.LinkWorld
public import EsmSplit.CoreJS.WritableGlobal

@[expose] public section

/-! In a fresh spec realm the global Object and Object.prototype.constructor
initially name the same heap function. Ambient worlds instead use a host
identity for the latter. Select the heap link once, after linking and before
the first unit. This is evidence for standalone startup only. The CLI still
requires an ambient observation for Object. Direct heap construction
also needs to distinguish this intrinsic from a derived new target before
it is handed to the world. -/

namespace CoreJS.FreshObject

open LinkedBehavior

variable {w : World} {p : Program} {d : Display}

def ctor := SpecRealm.addr IntrinsicName.object

def install (o : Obj) : Obj :=
  { o with props := setOwn o.props "constructor" (constructorLink ctor).2 }

/-- Only the linker snapshot can be prepared. Never reinstall the link on
a live heap after a write to either of the two writable properties. -/
def ready (l : CheckedLink p w d) : State w :=
  { l.ready with heap := l.ready.heap.modify objectProto.region (·.modify objectProto.index install) }

theorem other (l : CheckedLink p w d) (a : Addr) (ne : a ≠ objectProto) :
    (ready l).objAt a = l.ready.objAt a :=
  objAt_modify _ _ _ _ ne

def literal : Obj := { proto := some objectProto, props := [] }

/-- A fresh literal takes two steps through the ordinary property walk.
Read the current data property, including a later replacement on the
prototype itself. No call or host observation occurs. -/
theorem inherited {s t : State w} {a : Addr} {root fn : Obj} {value : Val}
    (allocated : alloc literal s = .ok a t)
    (proto : s.objAt objectProto = some root) (plain : root.proxy = none)
    (field : root.props.lookup (.str "constructor") = some (.data value true false true))
    (slot : s.objAt functionProto = some fn) (call : Call w) :
    getProp call (.obj a) (.str "constructor") t = .ok value t := by
  have obj := alloc_objAt allocated
  have ext := (alloc_ok allocated).2
  have parent := ext.objs _ _ proto
  have enough : 1 < t.objectCount := index_lt_objectCount (ext.objs _ _ slot)
  obtain ⟨n, count⟩ : ∃ n, t.objectCount = n + 2 := ⟨t.objectCount - 2, by omega⟩
  have miss : propertyAt t literal "constructor" = none := rfl
  have hit : propertyAt t root "constructor" = some (.known (some (.data value true false true))) := by
    simp [propertyAt, field]
  have parentAddr : literal.proto = some objectProto := rfl
  have direct : proxyLookup t a "constructor" = none := by
    simp [proxyLookup, proxyLookupStep, findOnPrototype, count, obj, parent, plain,
      miss, hit, parentAddr, show literal.proxy = none from rfl]
  have lookup : lookupProp a "constructor" t = .ok (some (.data value true false true)) t := by
    have different : objectProto ≠ functionProto := by decide
    simp [lookupProp, direct, findProp, hostConstructorLookup, hostConstructorLookupStep, count,
      findOnPrototype, obj, parent, miss, hit, parentAddr, different]
  change getFrom call a (.obj a) "constructor" t = _
  rw [getFrom_of_noProxy call _ direct]
  simp only [getOrdinaryFromWith, M.bind_apply, lookup]
  rfl

private theorem literalRead {s t : State w} {a : Addr} {value : Val} (env : Env) (n : Nat)
    (allocated : alloc literal s = .ok a t)
    (read : getProp (callFn (n + 2)) (.obj a) (.str "constructor") t = .ok value t) :
    evalExpr (n + 3) env (.get (.obj []) (.str "constructor")) s = .ok value t := by
  have object : evalExpr (n + 2) env (.obj []) s = .ok (.obj a) t := by
    rw [evalExpr, M.bind_apply, show alloc { proto := some objectProto, props := [] } s = _ from allocated]
    rfl
  rw [evalExpr, readProperty, M.bind_apply, object]
  exact read

/-- Read both ends of the actual link. The only heap premise is that
region zero still contains the initial builtins. -/
theorem initial (l : CheckedLink p w d) (heap : l.ready.heap[0]? = some builtins)
    (env : Env) (n : Nat) (call : Call w) :
    let s := ready l
    s.objAt objectProto = some (install objectPrototype) ∧
    evalExpr (n + 3) env (.get (.prim .globalObject []) (.str "Object")) s = .ok (.obj ctor) s ∧
    getProp call (.obj objectProto) (.str "constructor") s = .ok (.obj ctor) s ∧
    ∀ a t, alloc literal s = .ok a t →
      evalExpr (n + 4) env (.binary .strictEq (.get (.obj []) (.str "constructor"))
        (.get (.prim .globalObject []) (.str "Object"))) s = .ok (.bool true) t := by
  have reserved (a : Addr) (root : a.region = 0) (lt : a.index < handWritten.size) :
      l.ready.objAt a = handWritten[a.index]? := by
    rw [State.objAt, root, heap, Option.bind_some, builtins_getElem?_handWritten lt]
  have proto : l.ready.objAt objectProto = some objectPrototype := by
    rw [reserved objectProto rfl (by rw [handWritten_size]; decide)]
    rfl
  have record : (ready l).objAt globalObject = some SpecRealm.globalObjectObj := by
    rw [other l globalObject (by decide), reserved globalObject rfl (by rw [handWritten_size]; decide)]
    rfl
  have root : (ready l).objAt objectProto = some (install objectPrototype) :=
    modifyObj_self proto (show modifyObj objectProto install l.ready = .ok () (ready l) from rfl)
  have fn : (ready l).objAt functionProto = some functionPrototype := by
    rw [other l functionProto (by decide), reserved functionProto rfl (by rw [handWritten_size]; decide)]
    rfl
  refine ⟨root, WritableGlobal.read "Object" env n record rfl rfl,
    getProp_ownData _ root rfl (w := true) (e := false) (c := true) rfl, ?_⟩
  intro a t allocated
  have read := literalRead env n allocated (inherited (value := .obj ctor) allocated root rfl rfl fn _)
  have global := WritableGlobal.read (value := .obj ctor) "Object" env n ((alloc_ok allocated).2.objs _ _ record) rfl rfl
  rw [evalExpr, M.bind_apply, read]
  simp only [M.bind_apply, global]
  change Res.ok (Val.bool (ctor == ctor)) t = _
  rw [beq_self_eq_true]

/-- The global store can follow an effectful RHS. A fresh lookup sees the
replacement, but a new literal still compares equal to the saved intrinsic
as long as the RHS left that prototype link and binding intact. -/
theorem afterReplacement {s mid : State w} {record root fn : Obj} {old v : Val} {cell : Addr}
    (env : Env) (saved : Name) (rhs : Expr) (n : Nat)
    (evaluated : evalExpr (n + 3) env rhs s = .ok v mid)
    (global : mid.objAt globalObject = some record) (ordinary : record.kind = .ordinary)
    (field : record.props.lookup (.str "Object") = some (.data old true false true))
    (unsealed : w.sealedBy globalObject = none)
    (binding : env.vars.lookup saved = some cell)
    (captured : mid.cellAt cell = some ⟨some (.obj ctor), false⟩)
    (proto : mid.objAt objectProto = some root) (plain : root.proxy = none)
    (link : root.props.lookup (.str "constructor") = some (.data (.obj ctor) true false true))
    (slot : mid.objAt functionProto = some fn) :
    ∃ t, evalExpr (n + 4) env (.assign (.member (.prim .globalObject []) (.str "Object")) rhs) s =
        .ok v t ∧
      evalExpr (n + 3) env (.get (.prim .globalObject []) (.str "Object")) t = .ok v t ∧
      ∀ a u, alloc literal t = .ok a u →
        evalExpr (n + 4) env (.binary .strictEq (.get (.obj []) (.str "constructor")) (.var saved)) t =
          .ok (.bool true) u := by
  obtain ⟨t, store, fresh, cells, keep⟩ :=
    WritableGlobal.overwrite "Object" env n rhs evaluated global
      (by simp [Obj.proxy, ordinary]) (by simp [Obj.array, ordinary])
      (by simp [Obj.integerView, ordinary]) field unsealed
  refine ⟨t, store, fresh, ?_⟩
  intro a u allocated
  have rootAt := (keep objectProto (by decide)).trans proto
  have fnAt := (keep functionProto (by decide)).trans slot
  have read := inherited allocated rootAt plain link fnAt (callFn (n + 2))
  have inheritedRead := literalRead env n allocated read
  have held : t.cellAt cell = mid.cellAt cell := by simp only [State.cellAt, cells]
  have savedRead : evalExpr (n + 3) env (.var saved) u = .ok (.obj ctor) u := by
    change readVar env saved u = _
    simp only [readVar, binding, M.bind_apply, getState, (alloc_ok allocated).2.cells _ _ (held.trans captured)]
    rfl
  rw [evalExpr, M.bind_apply, inheritedRead]
  simp only [M.bind_apply, savedRead]
  change Res.ok (Val.bool (ctor == ctor)) u = _
  rw [beq_self_eq_true]

end CoreJS.FreshObject

end
