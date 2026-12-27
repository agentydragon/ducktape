module

public import CoreJS.Preserve.Values

@[expose] public section

/-! # `Visible` for objects, controls and machine results -/

namespace CoreJS

instance : HasVisible SetKey := ⟨fun V key => Visible V key.val, fun _ => .all _⟩
instance : HasVisible MapValueCursor := ⟨fun V cursor => Visible V cursor.source, fun _ => .all _⟩
instance : HasVisible ObjKind := .ofNodes fun kind => ({ proto := none, props := [], kind } : Obj).nodes

visible_constructors MapValueCursor by rfl

@[simp, grind =] theorem visible_setKey_prim {V} (p : Primitive) : Visible V (SetKey.prim p) ↔ True := by
  cases p <;> simp [Visible, HasVisible.visible, SetKey.val, Primitive.val, Val.nodes]
@[simp, grind =] theorem visible_setKey_obj {V} (a : Addr) : Visible V (SetKey.obj a) ↔ V a.region := by
  simp [Visible, HasVisible.visible, SetKey.val, Val.nodes, HeapNode.addr]

local macro "kind" : tactic =>
  `(tactic| (
      simp only [Visible, HasVisible.visible, Obj.nodes, Obj.internalNodes, Obj.setData, Obj.mapData, Obj.promise,
        Obj.mapValueCursor, Obj.proxy, Obj.generator, ObjKind.setData?, ObjKind.mapData?, ObjKind.promise?,
        ObjKind.mapValueCursor?, ObjKind.proxy?, ObjKind.generator?]
      simp [or_imp, forall_and, HeapNode.addr] <;> grind))

section kinds

variable {V : Nat → Prop}

@[simp, grind =] theorem visible_ordinary : Visible V ObjKind.ordinary ↔ True := by kind
@[simp, grind =] theorem visible_strictArguments : Visible V ObjKind.strictArguments ↔ True := by kind
@[simp, grind =] theorem visible_arrayKind : Visible V ObjKind.array ↔ True := by kind
@[simp, grind =] theorem visible_integerView (view) : Visible V (ObjKind.integerView view) ↔ True := by kind
@[simp, grind =] theorem visible_regexp (data) : Visible V (ObjKind.regexp data) ↔ True := by kind
@[simp, grind =] theorem visible_primitiveWrapper (data) : Visible V (ObjKind.primitiveWrapper data) ↔ True := by kind
/-- Weak members are identities: nothing can take one out. -/
@[simp, grind =] theorem visible_weakSet (members) : Visible V (ObjKind.weakSet members) ↔ True := by kind
@[simp, grind =] theorem visible_set (entries) : Visible V (ObjKind.set entries) ↔ Visible V entries := by kind
@[simp, grind =] theorem visible_map (entries) : Visible V (ObjKind.map entries) ↔ Visible V entries := by kind
@[simp, grind =] theorem visible_mapValueCursor (cursor) :
    Visible V (ObjKind.mapValueCursor cursor) ↔ Visible V cursor := by kind
@[simp, grind =] theorem visible_proxy (slots) : Visible V (ObjKind.proxy slots) ↔ Visible V slots := by kind
@[simp, grind =] theorem visible_generator (start) : Visible V (ObjKind.generator start) ↔ Visible V start := by kind
@[simp, grind =] theorem visible_promise (slot) : Visible V (ObjKind.promise slot) ↔ Visible V slot := by kind

end kinds

visible_constructors Obj by
  rename_i kind _ _ _
  cases kind <;> kind

instance : HasVisible Machine.Ret where
  visible V
    | .val v => Visible V v
    | .vals vs => Visible V vs
    | .ref r => Visible V r
    | .flow f => Visible V f
    | .paused value frames => Visible V value ∧ Visible V frames
    | .unit | .keys _ => True
  all r := by cases r <;> simp [Visible.all]

instance : HasVisible Machine.Control where
  visible V
    | .expr env _ | .args env _ | .target env _ | .stmt env _ | .stmts env _ | .loop env .. => Visible V env
    | .props env a _ | .fields env a _ => Visible V env ∧ Visible V a
    | .members env proto c _ => Visible V env ∧ Visible V proto ∧ Visible V c
    | .chain env _ value receiver _ => Visible V env ∧ Visible V value ∧ Visible V receiver
    | .bind env _ _ value | .bindProps env _ _ value | .forOfTurn env _ _ _ value => Visible V env ∧ Visible V value
    | .assignElems env _ source cursor => Visible V env ∧ Visible V source ∧ Visible V cursor
    | .bindElems env _ _ cursor _ | .bindRest env _ cursor _ => Visible V env ∧ Visible V cursor
    | .forOfNext env _ _ _ cursor => Visible V env ∧ Visible V cursor
    | .ret r => Visible V r
    | .raise v => Visible V v
  all c := by cases c <;> simp [Visible.all]

visible_constructors Machine.Ret by simp [Visible, HasVisible.visible]
visible_constructors Machine.Control by simp [Visible, HasVisible.visible]

end CoreJS

end
