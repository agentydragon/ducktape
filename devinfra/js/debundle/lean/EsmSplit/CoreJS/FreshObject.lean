module

public import EsmSplit.CoreJS.Modules.LinkWorld
public import EsmSplit.CoreJS.OwnDataRead
public import EsmSplit.CoreJS.WritableGlobal

@[expose] public section

/-! In a fresh spec realm the global Object and Object.prototype.constructor
initially name the same heap function. Ambient worlds instead use a host
identity for the latter. Select the heap link once, after linking and before
the first unit. This is evidence for standalone startup only. The CLI still
requires an ambient observation for Object. Direct heap construction
handles nullish and supported object arguments, leaving primitive
boxing outside this model. -/

namespace CoreJS.FreshObject

open LinkedBehavior Machine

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

private theorem literalRead {s t : State w} {a : Addr} {value : Val} (env : Env)
    (allocated : alloc literal s = .ok a t)
    (read : ∀ call, getProp call (.obj a) (.str "constructor") t = .ok value t) :
    Evaluates s env (.get (.obj []) (.str "constructor")) 7 value t := by
  have object : Evaluates s env (.obj []) 3 (.obj a) t := by
    intro k n
    change ((Next.over k <$> guarded (do
      let addr ← alloc literal
      pure (.props env addr [], [.objectDone addr]))) >>= run (n+2)) s = _
    simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, allocated]
    rfl
  exact object.member fun n => read (Machine.call n)

private theorem sameConstructor {s mid t : State w} {env : Env} {a b : Expr} {i j : Nat}
    (left : Evaluates s env a i (.obj ctor) mid) (right : Evaluates mid env b j (.obj ctor) t) :
    Evaluates s env (.binary .strictEq a b) (i + j + 3) (.bool true) t := by
  refine left.binary right fun _ => ?_
  change Res.ok (Val.bool (ctor == ctor)) t = _
  rw [beq_self_eq_true]

/-- Read both ends of the actual link. The only heap premise is that
region zero still contains the initial builtins. -/
theorem initial (l : CheckedLink p w d) (heap : l.ready.heap[0]? = some builtins)
    (env : Env) (call : Call w) :
    let s := ready l
    s.objAt objectProto = some (install objectPrototype) ∧
    Evaluates s env (.get (.prim .globalObject []) (.str "Object")) 7 (.obj ctor) s ∧
    getProp call (.obj objectProto) (.str "constructor") s = .ok (.obj ctor) s ∧
    ∀ a t, alloc literal s = .ok a t →
      Evaluates s env (.binary .strictEq (.get (.obj []) (.str "constructor"))
        (.get (.prim .globalObject []) (.str "Object"))) 17 (.bool true) t := by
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
  refine ⟨root, WritableGlobal.read "Object" env record rfl rfl,
    getProp_ownData _ root rfl (w := true) (e := false) (c := true) rfl, ?_⟩
  intro a t allocated
  have left := literalRead env allocated (inherited (value := .obj ctor) allocated root rfl rfl fn)
  have right := WritableGlobal.read (value := .obj ctor) "Object" env
    ((alloc_ok allocated).2.objs _ _ record) rfl rfl
  have compared := sameConstructor left right
  exact compared

/-- The global store can follow an effectful RHS. A fresh lookup sees the
replacement, but a new literal still compares equal to the saved intrinsic
as long as the RHS left that prototype link and binding intact. -/
theorem afterReplacement {s mid : State w} {record root fn : Obj} {old v : Val} {cell : Addr}
    (env : Env) (saved : Name) (rhs : Expr) (cost : Nat)
    (evaluated : Evaluates s env rhs cost v mid)
    (global : mid.objAt globalObject = some record) (ordinary : record.kind = .ordinary)
    (field : record.props.lookup (.str "Object") = some (.data old true false true))
    (unsealed : w.sealedBy globalObject = none)
    (binding : env.vars.lookup saved = some cell)
    (captured : mid.cellAt cell = some ⟨some (.obj ctor), false⟩)
    (proto : mid.objAt objectProto = some root) (plain : root.proxy = none)
    (link : root.props.lookup (.str "constructor") = some (.data (.obj ctor) true false true))
    (slot : mid.objAt functionProto = some fn) :
    ∃ t, Evaluates s env (.assign (.member (.prim .globalObject []) (.str "Object")) rhs)
        (cost + 10) v t ∧
      Evaluates t env (.get (.prim .globalObject []) (.str "Object")) 7 v t ∧
      ∀ a u, alloc literal t = .ok a u →
        Evaluates t env (.binary .strictEq (.get (.obj []) (.str "constructor")) (.var saved))
          11 (.bool true) u := by
  obtain ⟨t, store, fresh, cells, keep⟩ :=
    WritableGlobal.overwrite "Object" env cost rhs evaluated global
      (by simp [Obj.proxy, ordinary]) (by simp [Obj.array, ordinary])
      (by simp [Obj.integerView, ordinary]) field unsealed
  refine ⟨t, store, fresh, ?_⟩
  intro a u allocated
  have rootAt := (keep objectProto (by decide)).trans proto
  have fnAt := (keep functionProto (by decide)).trans slot
  have held : t.cellAt cell = mid.cellAt cell := by simp only [State.cellAt, cells]
  have left := literalRead env allocated (inherited allocated rootAt plain link fnAt)
  have right := WritableGlobal.savedValue binding ((alloc_ok allocated).2.cells _ _ (held.trans captured))
  have compared := sameConstructor left right
  exact compared

end CoreJS.FreshObject

end
