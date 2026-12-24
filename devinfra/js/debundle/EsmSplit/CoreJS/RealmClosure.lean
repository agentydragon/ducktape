module

public import EsmSplit.CoreJS.Footprint.HeapGraph
public import EsmSplit.CoreJS.Realm

public section

/-! The initial realm refers only to itself. The proof follows how the table
is built. Evaluating the table in the kernel would unfold its hash map. -/

namespace CoreJS

namespace SpecRealm

private theorem aliases_region : ∀ entry ∈ aliases, entry.2.region = 0 := by
  intro entry mem
  simp only [aliases, List.mem_append, List.mem_map, List.mem_mapIdx, List.mem_cons, List.not_mem_nil, or_false] at mem
  rcases mem with (((⟨_, _, rfl⟩ | ⟨_, _, rfl⟩) | mem) | ⟨_, _, rfl⟩) | mem
  · rfl
  · rfl
  · rcases mem with rfl | rfl | rfl | rfl | rfl | rfl | rfl | rfl | rfl | rfl | rfl | rfl | rfl | rfl | rfl | rfl | rfl <;> rfl
  · rfl
  · rcases mem with rfl | rfl | rfl | rfl <;> rfl

private theorem insertMany_region (l : List (Id × Addr)) (m : Std.HashMap Id Addr)
    (old : ∀ (id : Id) (a : Addr), m[id]? = some a → a.region = 0) (new : ∀ entry ∈ l, entry.2.region = 0) :
    ∀ (id : Id) (a : Addr), (m.insertMany l)[id]? = some a → a.region = 0 := by
  induction l generalizing m with
  | nil => simpa using old
  | cons entry l ih =>
    rw [Std.HashMap.insertMany_cons]
    refine ih _ (fun id a found => ?_) fun e mem => new e (List.mem_cons_of_mem _ mem)
    rw [Std.HashMap.getElem?_insert] at found
    split at found
    · exact Option.some.inj found ▸ new entry List.mem_cons_self
    · exact old id a found

private theorem addresses_region {id : Id} {a : Addr} (found : addresses.get? id = some a) : a.region = 0 := by
  rw [Std.HashMap.get?_eq_getElem?, addresses, Std.HashMap.ofList_eq_insertMany_empty] at found
  refine insertMany_region _ _ (by simp) (fun entry mem => ?_) id a found
  rcases List.mem_append.mp mem with mem | mem
  · exact aliases_region entry mem
  · obtain ⟨_, _, rfl⟩ := List.mem_mapIdx.mp mem
    rfl

/-- Every intrinsic lives in the realm. -/
theorem addr_region (id : Id) : (addr id).region = 0 := by
  unfold addr
  split
  · next a found =>
    obtain ⟨l, r, eq, _⟩ := List.lookup_eq_some_iff.mp found
    exact aliases_region (id, a) (eq ▸ by simp)
  · split
    · next found => exact addresses_region found
    · rfl

private theorem toVal_nodes (v : Value) : ∀ node ∈ v.toVal.nodes, node.addr.region = 0 := by
  cases v <;> simp [Value.toVal, Val.nodes, HeapNode.addr, addr_region]
  rfl

private theorem toEntry_nodes (p : SpecRealm.Property) : ∀ node ∈ p.toEntry.2.nodes, node.addr.region = 0 := by
  cases p with
  | data => exact toVal_nodes _
  | accessor key get set =>
    cases get <;> cases set <;>
      simp [Property.toEntry, CoreJS.Property.nodes, Val.nodes, HeapNode.addr, addr_region]

/-- Rows of a list of properties with only realm edges. -/
private theorem props_nodes {props : List (PropertyKey × CoreJS.Property)}
    (each : ∀ p ∈ props, ∀ node ∈ p.2.nodes, node.addr.region = 0) :
    ∀ node ∈ props.flatMap (fun p => p.2.nodes), node.addr.region = 0 := by
  intro node mem
  obtain ⟨p, mem, edge⟩ := List.mem_flatMap.mp mem
  exact each p mem node edge

private theorem entries_nodes (l : List SpecRealm.Property) :
    ∀ node ∈ (l.map Property.toEntry).flatMap (fun p => p.2.nodes), node.addr.region = 0 :=
  props_nodes fun p mem => by
    obtain ⟨row, _, rfl⟩ := List.mem_map.mp mem
    exact toEntry_nodes row

theorem toObj_nodes (o : Object) : ∀ node ∈ o.toObj.nodes, node.addr.region = 0 := by
  have proto : ∀ node ∈ (o.proto.map addr).toList.map HeapNode.obj, node.addr.region = 0 := by
    cases o.proto <;> simp [HeapNode.addr, addr_region]
  have props := entries_nodes o.properties
  intro node mem
  unfold Object.toObj at mem
  cases kind : o.kind <;> simp only [kind] at mem
  case array | immutablePrototype =>
    exact absurd mem (by change node ∉ (default : Obj).nodes; simp [default, Obj.nodes, Obj.internalNodes, Obj.setData,
      Obj.mapData, Obj.promise, Obj.mapValueCursor, Obj.proxy, Obj.generator])
  all_goals
    simp only [Obj.nodes, Obj.internalNodes, Obj.setData, Obj.mapData, Obj.promise, Obj.mapValueCursor, Obj.proxy,
      Obj.generator, ObjKind.setData?, ObjKind.mapData?, ObjKind.promise?, ObjKind.mapValueCursor?, ObjKind.proxy?,
      ObjKind.generator?, Code.nodes, CoreJS.Property.nodes, Val.nodes, Option.toList_none, Option.toList_some,
      List.flatMap_nil, List.flatMap_cons, List.cons_append, List.nil_append, List.append_nil, List.mem_append] at mem
    rcases mem with mem | mem
    · exact proto node mem
    · exact props node mem

theorem materialize_nodes (id : Id) : ∀ node ∈ (materialize id).nodes, node.addr.region = 0 := by
  unfold materialize
  split
  · exact toObj_nodes _
  · intro node mem
    exact absurd mem (by change node ∉ (default : Obj).nodes; simp [default, Obj.nodes, Obj.internalNodes, Obj.setData,
      Obj.mapData, Obj.promise, Obj.mapValueCursor, Obj.proxy, Obj.generator])

theorem globalObject_nodes : ∀ node ∈ globalObjectObj.nodes, node.addr.region = 0 := by
  intro node mem
  simp only [globalObjectObj, Obj.nodes, Obj.internalNodes, Obj.setData, Obj.mapData, Obj.promise, Obj.mapValueCursor,
    Obj.proxy, Obj.generator, ObjKind.setData?, ObjKind.mapData?, ObjKind.promise?, ObjKind.mapValueCursor?,
    ObjKind.proxy?, ObjKind.generator?, Option.toList_none, Option.toList_some, List.flatMap_nil, List.append_nil,
    List.mem_append, List.map_cons, List.map_nil, List.mem_singleton] at mem
  rcases mem with rfl | mem
  · rfl
  · refine props_nodes (fun p mem => ?_) node mem
    obtain ⟨row, _, rfl⟩ := List.mem_map.mp mem
    split
    · simp [CoreJS.Property.nodes, Val.nodes]
    · exact toEntry_nodes _

end SpecRealm

private theorem slot_nodes (slot : RealmSlot) : ∀ node ∈ (realmSlotObject slot).nodes, node.addr.region = 0 := by
  cases slot with
  | globalObject => exact SpecRealm.globalObject_nodes
  | integerViewPrototype | integerViewConstructor => exact SpecRealm.materialize_nodes _
  | collectionPrototype k => cases k <;> decide
  | chromium slot => cases slot <;> first | decide | (rename_i k; cases k <;> decide)
  | errorFamilyProto node kind | errorFamilyCtor node kind =>
    cases node <;> cases kind <;> first | decide | (rename_i k; cases k <;> decide)
  | _ => decide

/-- Every built-in points only to other built-ins. -/
theorem builtins_closed : ∀ o ∈ builtins, ∀ node ∈ o.nodes, node.addr.region = 0 := by
  intro o mem
  simp only [builtins, handWritten, SpecRealm.freshObjects, Array.mem_append, List.mem_toArray, List.mem_map] at mem
  rcases mem with (((mem | ⟨⟨_, _⟩, _, rfl⟩) | mem) | ⟨slot, _, rfl⟩) | ⟨row, _, rfl⟩
  · revert o
    decide
  · simp [regexpGetterObject, Obj.nodes, Property.nodes, Code.nodes, Env.nodes, Val.nodes, HeapNode.addr, functionProto]
  · obtain rfl : o = arrayIteratorPrototype := by simpa using mem
    exact SpecRealm.materialize_nodes _
  · exact slot_nodes slot
  · exact SpecRealm.toObj_nodes row

end CoreJS

end
