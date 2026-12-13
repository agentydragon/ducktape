module

public import EsmSplit.CoreJS.BindingFrame
public import EsmSplit.CoreJS.Request.Allocation

@[expose] public section

/-!
# Reachability frames for host calls and global observations

These operations use the world's actual next private state. Ordinary ambient
observations return host values. Represented host properties may return values
through the existing table of handed objects.
-/

namespace CoreJS

variable {W : World}

theorem reachFrame_fromWorld (r R cells A) (result : HostResult) :
    ReachFrame G r R cells A (SafeVal A) (fun s : State W => fromWorld s result) := by
  constructor
  · intro s H C _ _
    cases result <;> rfl
  · intro s _ _
    cases result <;> exact Preserves.refl r R s
  · intro s hs _
    cases result with
    | ret v
    | throw v => exact ⟨by cases v <;> simp [SafeVal, Primitive.val, Val.nodes], hs⟩
    | error => exact ⟨by simp [SafeVal, Val.nodes], hs⟩
    | unknown => exact hs

/-- A world observation reads only the private state and leaves the handle table alone. Its
decoder runs on the actual state returned by that observation. -/
private theorem reachFrame_hostObservation (r R cells A) {γ : Type}
    (observe : W.σ → Option (γ × W.σ)) (decode : γ → M W Val)
    (hdecode : ∀ value, ReachFrame G r R cells A (SafeVal A) (decode value)) (missing : UnknownReason)
    (m : M W Val)
    (evaluates :
      ∀ s,
        m s =
          match observe s.world.state with
          | some (value, state) => decode value { s with world := { s.world with state } }
          | none => .unknown missing s) :
    ReachFrame G r R cells A (SafeVal A) m := by
  constructor
  · intro s H C hs hr
    rw [evaluates, evaluates]
    change
      (match observe s.world.state with
        | some (value, state) => decode value { (s.put r H C) with world := { s.world with state } }
        | none => .unknown missing (s.put r H C)) =
        _
    cases h : observe s.world.state with
    | none => rfl
    | some result =>
      rcases result with ⟨value, state⟩
      exact
        (hdecode value).replace { s with world := { s.world with state } } H C
          (hs.world _ hs.handed) hr
  · intro s hs hr
    rw [evaluates]
    split
    · rename_i value state _
      let t := { s with world := { s.world with state } }
      have hupdate : Preserves r R s t := ⟨rfl, rfl, fun _ _ => rfl, rfl, fun _ h => h, fun _ _ _ => rfl, fun _ _ _ _ h => h,
      fun _ h => h, ⟨rfl, rfl⟩⟩
      exact Res.Preserves.trans hupdate ((hdecode value).preserves t (hs.world _ hs.handed) hr)
    · exact Preserves.refl r R s
  · intro s hs hr
    rw [evaluates]
    split
    · rename_i value state _
      exact
        (hdecode value).accessible { s with world := { s.world with state } } (hs.world _ hs.handed)
          hr
    · exact hs

private theorem reachFrame_hostResultObservation (r R cells A)
    (observe : W.σ → Option (HostResult × W.σ)) (missing : UnknownReason) :
    ReachFrame G r R cells A (SafeVal A) (fun s : State W =>
      match observe s.world.state with
      | some (result, state) => fromWorld { s with world := { s.world with state } } result
      | none => .unknown missing s) := by
  exact reachFrame_hostObservation r R cells A observe (fun result s => fromWorld s result)
    (reachFrame_fromWorld r R cells A) missing _ (by
      intro s
      cases h : observe s.world.state with
      | none => rfl
      | some result =>
        rcases result with ⟨value, state⟩
        cases value <;> rfl)

private theorem reachFrame_worldAnswer (r R cells A) {α : Type}
    (observe : W.σ → Option (α × W.σ)) (decode : α → M W Val)
    (hdecode : ∀ value, ReachFrame G r R cells A (SafeVal A) (decode value)) (missing : UnknownReason) :
    ReachFrame G r R cells A (SafeVal A) (worldAnswer observe decode missing) := by
  exact reachFrame_hostObservation (G := G) (W := W) r R cells A observe decode hdecode missing
    (worldAnswer (W := W) observe decode missing) (by intro s; rfl)

/-- The registry symbol is a function of its key: no heap node, no state. -/
theorem reachFrame_symbolFor (r R cells A) (key : Val) :
    ReachFrame G r R cells A (SafeVal A) (symbolFor key : M W Val) :=
  (reachFrame_lift (P := fun _ => True) _ (fun _ _ => trivial)).bind fun _ _ =>
    reachFrame_pure r R cells A _ (by simp [SafeVal, Val.nodes])

theorem reachFrame_symbolKeyFor (r R cells A) (v : Val) :
    ReachFrame G r R cells A (SafeVal A) (symbolKeyFor v : M W Val) := by
  cases v
  case symbol id =>
    cases id <;> exact reachFrame_pure r R cells A _ (by simp [SafeVal, Val.nodes])
  case host => exact reachFrame_unknown r R cells A _ _
  all_goals
    exact
      ⟨fun _ _ _ _ _ => rfl, fun s _ _ => Preserves.refl r R s, fun _ hs _ =>
        ⟨by simp [SafeVal, Val.nodes], hs⟩⟩

theorem constructedArray_nodes {A : HeapNode → Prop} (root : A (.obj arrayProto))
    (length : Nat) (values : List Val) (safe : ∀ v ∈ values, SafeVal A v) :
    ∀ node ∈ (constructedArrayObject length values).nodes, A node := by
  intro node hn
  simp only [constructedArrayObject, Obj.nodes, Obj.internalNodes, ObjKind.setData?, ObjKind.mapData?, ObjKind.mapValueCursor?, ObjKind.proxy?, ObjKind.generator?, ObjKind.promise?, List.nil_append, List.mem_append, List.mem_flatMap,
    List.mem_map, Option.toList_some, List.mem_singleton, Option.toList_none,
    List.flatMap_nil, List.mem_nil_iff, or_false] at hn
  rcases hn with hroot | ⟨p, hmem, hnode⟩
  · obtain ⟨_, rfl, rfl⟩ := hroot
    exact root
  · rcases hmem with ⟨item, hitem, rfl⟩ | hlength
    · exact safe item.1 (List.fst_mem_of_mem_zipIdx hitem) node hnode
    · subst p
      cases hnode

theorem reachFrame_constructArray {r R cells A} (root : A (.obj arrayProto))
    (allocate : ∀ o : Obj, (∀ node ∈ o.nodes, A node) →
      ReachFrame G r R cells A (fun a => A (.obj a)) (alloc o : M W Addr))
    (args : List Val) (safe : ∀ v ∈ args, SafeVal A v) :
    ReachFrame G r R cells A (SafeVal A) (constructArray args : M W Val) := by
  unfold constructArray
  split
  · dsimp only
    split
    · exact
        (allocate _ (constructedArray_nodes root _ [] (by simp))).bind fun a ha =>
          reachFrame_pure r R cells A (Val.obj a) (safeVal_obj.2 ha)
    · exact
        ⟨fun _ _ _ _ _ => rfl, fun s _ _ => Preserves.refl r R s,
          fun _ hs _ => ⟨by simp [SafeVal, Val.nodes], hs⟩⟩
  · split
    · exact
        (allocate _ (constructedArray_nodes root _ args safe)).bind fun a ha =>
          reachFrame_pure r R cells A (Val.obj a) (safeVal_obj.2 ha)
    · exact
        ⟨fun _ _ _ _ _ => rfl, fun s _ _ => Preserves.refl r R s,
          fun _ hs _ => ⟨by simp [SafeVal, Val.nodes], hs⟩⟩

private theorem reachFrame_constructRegExp {r R cells A} (regexpRoot : A (.obj regexpProto))
    (allocate : ∀ o : Obj, (∀ node ∈ o.nodes, A node) →
      ReachFrame G r R cells A (fun a => A (.obj a)) (alloc o : M W Addr)) (args : List Val) :
    ReachFrame G r R cells A (SafeVal A) (constructRegExp args : M W Val) := by
  unfold constructRegExp
  split <;> try exact reachFrame_unknown r R cells A _ _
  apply (allocate _ ?_).bind
  · exact fun a ha => reachFrame_pure r R cells A (Val.obj a) (safeVal_obj.2 ha)
  · simpa [regexpObject, Obj.nodes, Property.nodes, Val.nodes] using regexpRoot

/-- Reading a Set through an accessible receiver exposes only accessible
keys, including objects that can be handed to a forEach callback. -/
theorem reachFrame_readSet {r R cells A} (away : Away r R A)
    (receiver : Val) (safe : SafeVal A receiver) :
    ReachFrame G r R cells A (fun entries => ∀ key ∈ entries, SafeVal A key.val)
      (readSet receiver : M W (List SetKey)) := by
  cases receiver <;> simp only [readSet]
  case host => exact reachFrame_unknown r R cells A _ _
  case obj address =>
    apply (reachFrame_getNonProxyObj away (safeVal_obj.1 safe)).bind
    intro obj nodes
    split
    · rename_i entries found
      apply reachFrame_pure
      intro key mem node edge
      apply nodes
      simp only [Obj.nodes, Obj.internalNodes, List.mem_append, found, Option.toList_some, List.flatMap_cons,
        List.flatMap_nil, List.append_nil]
      exact Or.inr (Or.inl (Or.inl (Or.inl (Or.inl (Or.inl (List.mem_flatMap.2 ⟨key, mem, edge⟩))))))
    · exact reachFrame_typeError _
  all_goals exact reachFrame_typeError _

theorem setKey_safe {A : HeapNode → Prop} {v : Val} {key : SetKey}
    (safe : SafeVal A v) (found : SetKey.ofVal? v = some key) : SafeVal A key.val := by
  cases v <;> simp [SetKey.ofVal?, Val.primitive?] at found <;> subst key
  all_goals first | exact safe | simp [SetKey.val, canonicalCollectionKey, Primitive.val, SafeVal, Val.nodes]

def SafeMapEntry (A : HeapNode → Prop) (entry : SetKey × Val) : Prop :=
  SafeVal A entry.1.val ∧ SafeVal A entry.2

theorem reachFrame_readMap {r R cells A} (away : Away r R A)
    (receiver : Val) (safe : SafeVal A receiver) :
    ReachFrame G r R cells A (fun entries => ∀ entry ∈ entries, SafeMapEntry A entry)
      (readMap receiver : M W (List (SetKey × Val))) := by
  cases receiver <;> simp only [readMap]
  case host => exact reachFrame_unknown r R cells A _ _
  case obj address =>
    apply (reachFrame_getNonProxyObj away (safeVal_obj.1 safe)).bind
    intro obj nodes
    split
    · rename_i entries found
      apply reachFrame_pure
      intro entry mem
      exact ⟨fun node edge => nodes node (Obj.mapEntry_nodes found mem (.inl edge)),
        fun node edge => nodes node (Obj.mapEntry_nodes found mem (.inr edge))⟩
    · exact reachFrame_typeError _
  all_goals exact reachFrame_typeError _

theorem insertMapEntry_safe {A : HeapNode → Prop} (key : SetKey) (value : Val)
    (keySafe : SafeVal A key.val) (valueSafe : SafeVal A value) (entries : List (SetKey × Val))
    (entriesSafe : ∀ entry ∈ entries, SafeMapEntry A entry) :
    ∀ entry ∈ insertMapEntry key value entries, SafeMapEntry A entry := by
  induction entries with
  | nil =>
    intro entry mem
    simp [insertMapEntry] at mem
    subst entry
    exact ⟨keySafe, valueSafe⟩
  | cons head tail ih =>
    obtain ⟨oldKey, oldValue⟩ := head
    have tailSafe : ∀ e ∈ tail, SafeMapEntry A e := fun e mem => entriesSafe e (List.mem_cons_of_mem _ mem)
    intro entry mem
    simp only [insertMapEntry] at mem
    split at mem
    · rcases List.mem_cons.1 mem with rfl | mem
      · exact ⟨(entriesSafe (oldKey, oldValue) (by simp)).1, valueSafe⟩
      · exact tailSafe _ mem
    · rcases List.mem_cons.1 mem with rfl | mem
      · exact entriesSafe _ (by simp)
      · exact ih tailSafe _ mem

theorem reachFrame_mapSet {r R cells A} (away : Away r R A)
    (receiver key value : Val) (safe : SafeVal A receiver) (keySafe : SafeVal A key) (valueSafe : SafeVal A value) :
    ReachFrame G r R cells A (SafeVal A) (mapSet receiver key value : M W Val) := by
  cases receiver <;> simp only [mapSet]
  case obj address =>
    apply (reachFrame_readMap away (.obj address) safe).bind
    intro entries entriesSafe
    cases hk : SetKey.ofVal? key with
    | none => exact reachFrame_unknown r R cells A _ _
    | some k =>
      apply (reachFrame_writeObj away address (safeVal_obj.1 safe)
        (fun o => {o with kind := .map (insertMapEntry k value entries)}) ?_).bind
      · intro _ _
        exact reachFrame_pure r R cells A _ safe
      · intro obj node mem
        by_cases map : node ∈ (insertMapEntry k value entries).flatMap fun entry => entry.1.val.nodes ++ entry.2.nodes
        · obtain ⟨e, he, hnode⟩ := List.mem_flatMap.1 map
          have safeEntry := insertMapEntry_safe k value (setKey_safe keySafe hk) valueSafe entries entriesSafe e he
          rcases List.mem_append.1 hnode with keyEdge | valueEdge
          · exact Or.inr (safeEntry.1 node keyEdge)
          · exact Or.inr (safeEntry.2 node valueEdge)
        · left
          simp only [Obj.nodes, Obj.internalNodes, Obj.setData, Obj.mapData, Obj.mapValueCursor, Obj.proxy, Obj.generator, Obj.promise,
            ObjKind.setData?, ObjKind.mapData?, ObjKind.mapValueCursor?, ObjKind.proxy?, ObjKind.generator?, ObjKind.promise?, List.mem_append,
            Option.toList_some, Option.toList_none, List.flatMap_cons, List.flatMap_nil, List.append_nil,
            List.not_mem_nil, false_or] at mem
          simp only [Obj.nodes, Obj.internalNodes, List.mem_append]
          rcases mem with old | new
          · exact Or.inl old
          · exact (map new).elim
  case host => exact reachFrame_unknown r R cells A _ _
  all_goals exact reachFrame_typeError _

private theorem reachFrame_regexpWordReplace {r R cells A} (away : Away r R A)
    (root : A (.obj regexpProto)) (receiver search replacement : Val) (safe : SafeVal A search) :
    ReachFrame G r R cells A (SafeVal A) (regexpWordReplace receiver search replacement : M W Val) := by
  cases search <;> simp only [regexpWordReplace] <;> try exact reachFrame_unknown r R cells A _ _
  cases receiver <;> try exact reachFrame_unknown r R cells A _ _
  cases replacement <;> try exact reachFrame_unknown r R cells A _ _
  apply (reachFrame_getNonProxyObj away (safeVal_obj.1 safe)).bind
  intro obj _
  apply (reachFrame_getNonProxyObj away root).bind
  intro proto _
  split
  · exact (reachFrame_writeObj away _ (safeVal_obj.1 safe) id (fun _ _ h => Or.inl h)).bind
      fun _ _ => reachFrame_pure r R cells A _ (by simp [SafeVal, Val.nodes])
  · exact reachFrame_pure r R cells A _ (by simp [SafeVal, Val.nodes])
  · exact reachFrame_unknown r R cells A _ _

private theorem reachFrame_arrayBrand {r R cells A} (away : Away r R A)
    (depth : Nat) {a : Addr} (ha : A (.obj a)) :
    ReachFrame G r R cells A (SafeVal A) (arrayBrand depth a : M W Val) := by
  induction depth generalizing a with
  | zero =>
    unfold arrayBrand
    exact (reachFrame_getNonProxyObj away ha).bind fun _ _ =>
      reachFrame_pure r R cells A _ (by simp [SafeVal, Val.nodes])
  | succ depth ih =>
    unfold arrayBrand
    apply (reachFrame_proxyOf away (.obj a) (safeVal_obj.2 ha)).bind
    intro slot hs
    cases slot with
    | some p => exact ih (hs p rfl).1
    | none =>
      exact (reachFrame_getNonProxyObj away ha).bind fun _ _ =>
        reachFrame_pure r R cells A _ (by simp [SafeVal, Val.nodes])

theorem reachFrame_arrayIsArray {r R cells A} (away : Away r R A) (argument : Val)
    (safe : SafeVal A argument) :
    ReachFrame G r R cells A (SafeVal A) (arrayIsArray argument : M W Val) := by
  cases argument <;> simp only [arrayIsArray]
  case obj a => exact reachFrame_arrayBrand away 2 (safeVal_obj.1 safe)
  case host => exact reachFrame_unknown r R cells A _ _
  all_goals exact reachFrame_pure r R cells A _ (by simp [SafeVal, Val.nodes])

private theorem reachFrame_setAdd {r R cells A} (away : Away r R A) (receiver value : Val)
    (safe : SafeVal A receiver) (valueSafe : SafeVal A value) :
    ReachFrame G r R cells A (SafeVal A) (setAdd receiver value : M W Val) := by
  cases receiver <;> simp only [setAdd]
  case obj address =>
    apply (reachFrame_readSet away (.obj address) safe).bind
    intro entries entriesSafe
    split
    · rename_i key found
      split
      · exact reachFrame_pure r R cells A _ safe
      · apply (reachFrame_writeObj away address (safeVal_obj.1 safe)
          (fun o => {o with kind := .set (entries ++ [key])}) ?_).bind
        · exact fun _ _ => reachFrame_pure r R cells A _ safe
        · intro obj node mem
          by_cases set : node ∈ (entries ++ [key]).flatMap fun entry => entry.val.nodes
          · obtain ⟨entry, he, edge⟩ := List.mem_flatMap.1 set
            rcases List.mem_append.1 he with previous | last
            · exact Or.inr (entriesSafe entry previous node edge)
            · obtain rfl := List.mem_singleton.1 last
              exact Or.inr (setKey_safe valueSafe found node edge)
          · left
            simp only [Obj.nodes, Obj.internalNodes, Obj.setData, Obj.mapData, Obj.mapValueCursor, Obj.proxy, Obj.generator, Obj.promise,
              ObjKind.setData?, ObjKind.mapData?, ObjKind.mapValueCursor?, ObjKind.proxy?, ObjKind.generator?, ObjKind.promise?, List.mem_append,
              Option.toList_some, Option.toList_none, List.flatMap_cons, List.flatMap_nil, List.append_nil] at mem
            simp only [Obj.nodes, Obj.internalNodes, List.mem_append]
            rcases mem with old | new
            · exact Or.inl old
            · exact (set new).elim
    · exact reachFrame_unknown r R cells A _ _
  case host => exact reachFrame_unknown r R cells A _ _
  all_goals exact reachFrame_typeError _

private theorem freeze_nodes (o : Obj) : o.freeze.nodes = o.nodes := by
  have same (p : Property) : p.freeze.nodes = p.nodes := by cases p <;> rfl
  simp [Obj.freeze, Obj.nodes, List.flatMap_map, same]

private theorem reachFrame_objectFreeze {r R cells A} (away : Away r R A)
    (v : Val) (safe : SafeVal A v) :
    ReachFrame G r R cells A (SafeVal A) (objectFreeze v : M W Val) := by
  cases v <;> try exact reachFrame_pure r R cells A _ safe
  all_goals try exact reachFrame_unknown r R cells A _ _
  rename_i a
  apply (reachFrame_getNonProxyObj away (safeVal_obj.1 safe)).bind
  intro o _
  split
  · exact reachFrame_unknown r R cells A _ _
  exact (reachFrame_writeObj away a (safeVal_obj.1 safe) Obj.freeze
    (fun o n edge => Or.inl (freeze_nodes o ▸ edge))).bind fun _ _ => reachFrame_pure r R cells A _ safe

private theorem seal_nodes (o : Obj) : o.seal.nodes = o.nodes := by
  have same (p : Property) : p.seal.nodes = p.nodes := by cases p <;> rfl
  simp [Obj.seal, Obj.nodes, List.flatMap_map, same]

private theorem reachFrame_integrityCall {r R cells A} (away : Away r R A)
    (call : IntegrityCall) (v : Val) (safe : SafeVal A v) :
    ReachFrame G r R cells A (SafeVal A) (integrityCall call v : M W Val) := by
  have bool (b : Bool) : SafeVal A (.bool b) := by simp [SafeVal, Val.nodes]
  cases v
  case obj a =>
    apply (reachFrame_getNonProxyObj away (safeVal_obj.1 safe)).bind
    intro o _
    cases call with
    | preventExtensions reflect =>
      exact (reachFrame_writeObj away a (safeVal_obj.1 safe) Obj.preventExtensions
        (fun o n edge => Or.inl edge)).bind fun _ _ => reachFrame_pure r R cells A _ (by split <;> first | exact bool _ | exact safe)
    | isExtensible => exact reachFrame_pure r R cells A _ (bool _)
    | «seal» =>
      simp only
      split
      · exact reachFrame_unknown r R cells A _ _
      exact (reachFrame_writeObj away a (safeVal_obj.1 safe) Obj.seal
        (fun o n edge => Or.inl (seal_nodes o ▸ edge))).bind fun _ _ => reachFrame_pure r R cells A _ safe
    | test =>
      simp only
      split
      · exact reachFrame_unknown r R cells A _ _
      exact reachFrame_pure r R cells A _ (bool _)
  case host | error => exact reachFrame_unknown r R cells A _ _
  all_goals
    rcases call with ((_ | _) | (_ | _) | _ | _)
    any_goals exact reachFrame_typeError _
    any_goals exact reachFrame_pure r R cells A _ safe
    all_goals exact reachFrame_pure r R cells A _ (bool _)

private theorem reachFrame_integerViewGetter {r R cells A} (away : Away r R A)
    (key : String) (v : Val) (safe : SafeVal A v) :
    ReachFrame G r R cells A (SafeVal A) (integerViewGetter key v : M W Val) := by
  unfold integerViewGetter
  have brand : ReachFrame G r R cells A (fun _ : Option IntegerView => True)
      (integerViewBrand v : M W (Option IntegerView)) := by
    cases v
    case obj a =>
      exact (reachFrame_getNonProxyObj away (safeVal_obj.1 safe)).bind fun o _ =>
        reachFrame_pure r R cells A o.integerView trivial
    case host => exact reachFrame_unknown r R cells A _ _
    all_goals exact reachFrame_pure r R cells A none trivial
  apply brand.bind
  intro slot _
  split
  · apply reachFrame_pure
    cases slot <;> simp [SafeVal, Val.nodes]
  cases slot with
  | none => exact reachFrame_typeError _
  | some view =>
    exact reachFrame_worldAnswer (G := G) (W := W) r R cells A
      (W.hostRef (.property view.backing key)) (fun value => pure value.val)
      (fun value => reachFrame_pure r R cells A _ (by cases value <;> simp [SafeVal, HostValue.val, Val.nodes]))
      (.model s!"unsupported typed array metadata {key}")

private theorem reachFrame_reflectedOwnKeys {r R cells A} (away : Away r R A)
    (forward : ∀ {a}, A (.obj a) → ReachFrame G r R cells A (fun b => A (.obj b))
      (defaultProxyTarget a "ownKeys" : M W Addr))
    (outside : ∀ a : Addr, Runs G r a.region → A (.obj a)) (arrayRoot : A (.obj arrayProto))
    (kind : OwnKeyKind) (receiver : Val) (safe : SafeVal A receiver) :
    ReachFrame G r R cells A (SafeVal A) (reflectedOwnKeys kind receiver : M W Val) := by
  have array (values : List Val) (safeValues : ∀ v ∈ values, SafeVal A v) :
      ReachFrame G r R cells A (SafeVal A) (constructArray values : M W Val) :=
    reachFrame_constructArray arrayRoot (fun o hs => reachFrame_alloc o hs outside) values safeValues
  cases receiver <;> simp only [reflectedOwnKeys]
  case obj a =>
    apply (forward (safeVal_obj.1 safe)).bind
    intro _ target
    apply (reachFrame_getForKeyOrder away target).bind
    intro o _
    apply array
    intro value mem
    obtain ⟨key, _, eq⟩ := List.mem_filterMap.mp mem
    cases kind <;> cases key <;> simp [OwnKeyKind.value, PropertyKey.symbolValue?] at eq
    all_goals subst value; simp [SafeVal, Val.nodes]
  case undef | null => exact reachFrame_typeError _
  case host | error => exact reachFrame_unknown r R cells A _ _
  case str string =>
    cases kind
    case all => exact reachFrame_typeError _
    case symbols => exact array [] (by simp)
    case names =>
      apply array
      intro value member
      simp only [List.mem_append, List.mem_map, List.mem_singleton] at member
      rcases member with ⟨_, _, rfl⟩ | rfl <;> simp [SafeVal, Val.nodes]
  all_goals
    cases kind
    case all => exact reachFrame_typeError _
    all_goals exact array [] (by simp)

private theorem reachFrame_weakSetHas {r R cells A} (away : Away r R A) (receiver value : Val)
    (safe : SafeVal A receiver) :
    ReachFrame G r R cells A (SafeVal A) (weakSetHas receiver value : M W Val) := by
  cases receiver <;> simp only [weakSetHas]
  case host => exact reachFrame_unknown r R cells A _ _
  case obj address =>
    apply (reachFrame_getNonProxyObj away (safeVal_obj.1 safe)).bind
    intro obj _
    split
    · cases value <;> first
        | exact reachFrame_pure r R cells A _ (by simp [SafeVal, Val.nodes])
        | exact reachFrame_unknown r R cells A _ _
    · exact reachFrame_typeError _
  all_goals exact reachFrame_typeError _

private theorem reachFrame_weakSetAdd {r R cells A} (away : Away r R A) (receiver value : Val)
    (safe : SafeVal A receiver) :
    ReachFrame G r R cells A (SafeVal A) (weakSetAdd receiver value : M W Val) := by
  cases receiver <;> simp only [weakSetAdd]
  case host => exact reachFrame_unknown r R cells A _ _
  case obj address =>
    apply (reachFrame_getNonProxyObj away (safeVal_obj.1 safe)).bind
    intro obj _
    split
    · rename_i keys _
      split
      · rename_i key
        split
        · exact reachFrame_pure r R cells A _ safe
        · apply (reachFrame_writeObj away address (safeVal_obj.1 safe)
            (fun o => {o with kind := .weakSet (keys ++ [key])}) ?_).bind
          · exact fun _ _ => reachFrame_pure r R cells A _ safe
          · intro old node mem
            left
            -- Weak members are not edges: the new object's nodes are among the old ones.
            simp only [Obj.nodes, Obj.internalNodes, Obj.setData, Obj.mapData, Obj.mapValueCursor, Obj.proxy,
              Obj.generator, ObjKind.setData?, ObjKind.mapData?, ObjKind.mapValueCursor?, ObjKind.proxy?,
              ObjKind.generator?, List.mem_append, Option.toList_none, List.flatMap_nil, List.nil_append,
              List.append_nil, List.not_mem_nil, or_false, false_or] at mem
            simp only [Obj.nodes, Obj.internalNodes, List.mem_append]
            rcases mem with old | promise
            · exact Or.inl old
            · exact Or.inr (Or.inl (Or.inl (Or.inl (Or.inr promise))))
      all_goals first
        | exact reachFrame_unknown r R cells A _ _
        | exact reachFrame_typeError _
    · exact reachFrame_typeError _
  all_goals exact reachFrame_typeError _

theorem reachFrame_collectionCall (r R cells A) (op : CollectionCall) (this : Val) (args : List Val)
    (away : Away r R A) (safeThis : SafeVal A this) (safe : ∀ v ∈ args, SafeVal A v) :
    ReachFrame G r R cells A (SafeVal A) (op.run this args : M W Val) := by
  cases op <;> unfold CollectionCall.run
  · apply reachFrame_setAdd away this _ safeThis
    cases args with
    | nil => simp [SafeVal, Val.nodes]
    | cons v tail => exact safe v (by simp)
  · apply (reachFrame_readSet away this safeThis).bind
    intro entries _
    split
    · exact reachFrame_pure r R cells A _ (by simp [SafeVal, Val.nodes])
    · exact reachFrame_unknown r R cells A _ _
  · exact (reachFrame_readSet away this safeThis).bind fun _ _ =>
      reachFrame_pure r R cells A _ (by simp [SafeVal, Val.nodes])
  · unfold mapHas
    apply (reachFrame_readMap away this safeThis).bind
    intro entries _
    split
    · exact reachFrame_pure r R cells A _ (by simp [SafeVal, Val.nodes])
    · exact reachFrame_unknown r R cells A _ _
  · unfold mapGet
    apply (reachFrame_readMap away this safeThis).bind
    intro entries entriesSafe
    split
    · apply reachFrame_pure
      split
      · rename_i entry found
        exact (entriesSafe _ (List.mem_of_find?_eq_some found)).2
      · simp [SafeVal, Val.nodes]
    · exact reachFrame_unknown r R cells A _ _
  · apply reachFrame_mapSet away this (args.headD .undef) (args[1]?.getD .undef) safeThis
    · cases args with
      | nil => simp [SafeVal, Val.nodes]
      | cons v tail => exact safe v (by simp)
    cases args with
    | nil => simp [SafeVal, Val.nodes]
    | cons first rest =>
      cases rest with
      | nil => simp [SafeVal, Val.nodes]
      | cons v tail => exact safe v (by simp)
  · exact reachFrame_weakSetHas away this _ safeThis
  · exact reachFrame_weakSetAdd away this _ safeThis

theorem functionTag?_put {r : Nat} (outside : 0 ≠ r) (s : State W)
    (H : Array Obj) (C : Array Binding) (name : String) :
    functionTag? (s.put r H C) name = functionTag? s name := by
  simp [functionTag?, State.objAt_put, functionProto, objectProto, outside]

theorem weakMapTag?_put {r : Nat} (outside : 0 ≠ r) (s : State W)
    (H : Array Obj) (C : Array Binding) (name : String) :
    weakMapTag? (s.put r H C) name = weakMapTag? s name := by
  simp only [weakMapTag?, functionTag?_put outside]

theorem reachFrame_hasHostSymbol {r R cells A} (away : Away r R A) (root : A (.obj objectProto))
    (name : String) (key : PropertyKey) :
    ReachFrame G r R cells A (SafeVal A) (hasHostSymbol name key : M W Val) := by
  have outside : 0 ≠ r := away.region (.obj objectProto) root
  unfold hasHostSymbol
  constructor
  · intro s H C _ _
    rw [functionTag?_put outside]
    split <;> rfl
  · intro s _ _
    split <;> exact Preserves.refl r R s
  · intro s hs _
    split
    · exact ⟨by simp [SafeVal, Val.nodes], hs⟩
    · exact hs

/-- Reachable arguments keep their callable evidence when replacing
an unrelated region, including the choice to leave a call to the world. -/
theorem objectIdentityEligible_put {r R A} (away : Away r R A) (s : State W)
    (H : Array Obj) (C : Array Binding) (arg : Val) (safe : SafeVal A arg) :
    objectIdentityEligible (s.put r H C) arg = objectIdentityEligible s arg := by
  cases arg with
  | obj a =>
    have ne : a.region ≠ r := by
      simpa [HeapNode.addr] using away.region (.obj a) (safeVal_obj.mp safe)
    simp [objectIdentityEligible, State.objAt_put, ne]
  | _ => rfl

theorem reachFrame_objectIdentity {r R cells A} (away : Away r R A) (arg : Val)
    (safe : SafeVal A arg) :
    ReachFrame G r R cells A (SafeVal A) (objectIdentity arg : M W Val) := by
  unfold objectIdentity
  constructor
  · intro s H C _ _
    rw [objectIdentityEligible_put away s H C arg safe]
    split <;> rfl
  · intro s _ _
    split <;> exact Preserves.refl r R s
  · intro s hs _
    split
    · exact ⟨safe, hs⟩
    · exact hs

theorem weakMapToStringEligible_put {r : Nat} (outside : 0 ≠ r) (s : State W)
    (H : Array Obj) (C : Array Binding) (this : Val) (args : List Val) :
    weakMapToStringEligible (s.put r H C) this args = weakMapToStringEligible s this args := by
  unfold weakMapToStringEligible
  split
  · rw [weakMapTag?_put outside]
  · rfl

theorem reachFrame_weakMapToString {r R cells A} (outside : 0 ≠ r) (this : Val) (args : List Val) :
    ReachFrame G r R cells A (SafeVal A) (weakMapToString this args : M W Val) := by
  unfold weakMapToString
  constructor
  · intro s H C _ _
    rw [weakMapToStringEligible_put outside]
    split <;> rfl
  · intro s _ _
    split <;> exact Preserves.refl r R s
  · intro s hs _
    split
    · exact ⟨by simp [SafeVal, Val.nodes], hs⟩
    · exact hs

theorem reachFrame_hostCall (r R cells A) (name : String) (this : Val) (args : List Val)
    (forward : ∀ {a}, A (.obj a) → ReachFrame G r R cells A (fun b => A (.obj b))
      (defaultProxyTarget a "ownKeys" : M W Addr))
    (outside : ∀ a : Addr, Runs G r a.region → A (.obj a))
    (arrayRoot : A (.obj arrayProto)) (regexpRoot : A (.obj regexpProto))
    (away : Away r R A) (safeThis : SafeVal A this)
    (safe : ∀ v ∈ args, SafeVal A v) :
    ReachFrame G r R cells A (SafeVal A) (hostCall name this args : M W Val) := by
  unfold hostCall
  by_cases isThrowTypeError : name == IntrinsicName.throwTypeError
  · rw [ite_eq_left isThrowTypeError]
    exact
      ⟨fun _ _ _ _ _ => rfl, fun s _ _ => Preserves.refl r R s, fun _ hs _ =>
        ⟨by simp [SafeVal, Val.nodes], hs⟩⟩
  · rw [ite_eq_right isThrowTypeError]
    by_cases isSymbol : name == IntrinsicName.symbol
    · rw [ite_eq_left isSymbol]
      unfold symbolCreate
      split
      · exact reachFrame_allocSymbol outside
      · exact (reachFrame_lift (P := fun _ => True) _ (fun _ _ => trivial)).bind fun _ _ =>
          reachFrame_allocSymbol outside
    rw [ite_eq_right isSymbol]
    split
    · exact reachFrame_symbolFor r R cells A _
    split
    · exact reachFrame_symbolKeyFor r R cells A _
    split
    · exact (reachFrame_lift (P := fun _ => True) _ (fun _ _ => trivial)).bind fun _ _ =>
        reachFrame_pure r R cells A _ (by simp [SafeVal, Val.nodes])
    split
    · exact reachFrame_constructArray arrayRoot (fun o hs => reachFrame_alloc o hs outside) args safe
    split
    · apply reachFrame_arrayIsArray away
      cases args with
      | nil => simp [SafeVal, Val.nodes]
      | cons a rest => exact safe a (by simp)
    split
    · exact reachFrame_constructRegExp regexpRoot (fun o hs => reachFrame_alloc o hs outside) args
    split
    · apply reachFrame_objectIdentity away
      cases args with
      | nil => simp [SafeVal, Val.nodes]
      | cons a rest => exact safe a (by simp)
    split
    · exact reachFrame_weakMapToString (away.region (.obj arrayProto) arrayRoot) this args
    split
    · apply reachFrame_objectCreate args _ outside
      cases args with
      | nil => simp [SafeVal, Val.nodes]
      | cons a rest => exact safe a (by simp)
    split
    · apply reachFrame_objectFreeze away
      cases args with
      | nil => simp [SafeVal, Val.nodes]
      | cons a rest => exact safe a (by simp)
    split
    · apply reachFrame_integrityCall away
      cases args with
      | nil => simp [SafeVal, Val.nodes]
      | cons a rest => exact safe a (by simp)
    split
    · apply reachFrame_reflectedOwnKeys away forward outside arrayRoot
      cases args with
      | nil => simp [SafeVal, Val.nodes]
      | cons a rest => exact safe a (by simp)
    unfold hostCallRemaining
    split
    · exact reachFrame_integerViewGetter away _ this safeThis
    split
    · unfold regexpWordReplaceCall at *
      cases args with
      | cons search rest =>
        cases rest with
        | cons replacement _ =>
          exact reachFrame_regexpWordReplace away regexpRoot this search replacement (safe search (by simp))
        | nil => exact reachFrame_unknown r R cells A _ _
      | nil => exact reachFrame_unknown r R cells A _ _
    split
    · exact reachFrame_unknown r R cells A _ _
    · rename_i this args _
      exact
        reachFrame_hostObservation r R cells A (fun state => some (W.step name this args state))
          (fun result s => fromWorld s result) (reachFrame_fromWorld r R cells A) (.model "") _ (fun _ => rfl)

theorem reachFrame_requestImport (r R cells A) (target : String) :
    ReachFrame G r R cells A (SafeVal A) (requestImport target : M W Val) :=
  reachFrame_hostObservation r R cells A
    (fun state => some (W.step "import()" .undef [.str target] state)) importAccepted
    (fun result => by
      cases result
      · exact reachFrame_pure r R cells A Val.undef (by simp [SafeVal, Val.nodes])
      all_goals exact reachFrame_unknown r R cells A _ _)
    (.model "") _ (fun _ => rfl)

theorem reachFrame_writeHostProperty (r R cells A) (owner key : String) (value : Primitive) :
    ReachFrame G r R cells A (SafeVal A) (writeHostProperty owner key value : M W Val) := by
  unfold writeHostProperty
  exact reachFrame_hostResultObservation (G := G) (W := W) r R cells A (W.hostSet owner key value)
    (.model s!"a property of host value {owner} is written")

theorem reachFrame_writeHostHandle (r R cells A) (owner key : String) (handle : Nat) (callable : Bool) :
    ReachFrame G r R cells A (SafeVal A) (writeHostHandle owner key handle callable : M W Val) := by
  unfold writeHostHandle
  exact reachFrame_hostResultObservation (G := G) (W := W) r R cells A
    (W.hostSetHandle owner key handle callable)
    (.model s!"an object is written to a property of host value {owner}")

theorem reachFrame_observeGlobalTypeof (r R cells A) (name : String) :
    ReachFrame G r R cells A (SafeVal A) (observeGlobalTypeof name : M W Val) := by
  unfold observeGlobalTypeof
  exact reachFrame_hostResultObservation (G := G) (W := W) r R cells A (W.observeBindingType name)
    (.model s!"unsupported host typeof {name}")

theorem reachFrame_readHostRef (r R cells A) (ref : HostRef) :
    ReachFrame G r R cells A (SafeVal A) (readHostRef ref : M W Val) := by
  let decode : HostValue ⊕ WVal → M W Val
    | .inl value => pure value.val
    | .inr value => fromW value
  have frame : ∀ value, ReachFrame G r R cells A (SafeVal A) (decode value) := by
    intro value
    cases value with
    | inl v => exact reachFrame_pure r R cells A v.val (by cases v <;> simp [SafeVal, HostValue.val, Val.nodes])
    | inr v => exact reachFrame_fromW r R cells A v
  unfold readHostRef
  exact reachFrame_worldAnswer (G := G) (W := W) r R cells A (W.observeRef ref) decode frame
    (.unansweredHostRef ref)

theorem reachFrame_readObservedRef {r R cells A} (intrinsic : ∀ i, A (.obj ⟨0, i⟩))
    (ref : HostRef) : ReachFrame G r R cells A (SafeVal A) (readObservedRef ref : M W Val) := by
  unfold readObservedRef
  apply (reachFrame_readHostRef r R cells A ref).bind
  intro value safe
  split
  · exact reachFrame_pure r R cells A _ (safeVal_obj.2 (intrinsic _))
  · have ordinary : ReachFrame G r R cells A (SafeVal A)
        (pure (if W.errorRealm.isSome then (errorRealmAddr? value).elim value (fun a => .obj (snapshotConstructor W.errorRealm a)) else value) : M W Val) := by
      split
      · cases found : errorRealmAddr? value with
        | none => exact reachFrame_pure r R cells A value safe
        | some addr =>
          have regionZero := snapshotConstructor_region W.errorRealm addr (errorRealmAddr?_region found)
          have root : A (.obj (snapshotConstructor W.errorRealm addr)) := by
            generalize snapshotConstructor W.errorRealm addr = target at regionZero ⊢
            obtain ⟨region, index⟩ := target
            change region = 0 at regionZero
            subst region
            exact intrinsic _
          exact reachFrame_pure r R cells A _ (safeVal_obj.2 root)
      · exact reachFrame_pure r R cells A value safe
    cases v : integerViewRealmAddr? value with
    | none => exact ordinary
    | some addr =>
      cases value <;> try cases v
      case host =>
        rename_i name _
        simp only [integerViewRealmAddr?] at v
        cases kind : IntegerViewKind.ofHostHandle? name with
        | none => simp [kind] at v
        | some k =>
          simp [kind] at v
          subst addr
          exact reachFrame_pure r R cells A _ (safeVal_obj.2 (intrinsic _))

/-- A classified host object's `in` observation has no CoreJS heap handle or edge. -/
theorem reachFrame_observeHostIn (r R cells A) (name key : String) :
    ReachFrame G r R cells A (SafeVal A) (observeHostIn name key : M W Val) := by
  by_cases classified : W.hostInObject name
  · unfold observeHostIn
    simp only [classified, ↓reduceIte]
    exact reachFrame_worldAnswer (G := G) (W := W) r R cells A (W.hostIn name key)
      (fun present => pure (Val.bool present))
      (fun present => reachFrame_pure (P := SafeVal A) r R cells A (Val.bool present) (by simp [SafeVal, Val.nodes]))
      (.model s!"unsupported host in {key} in {name}")
  · have unclassified : (observeHostIn name key : M W Val) =
        unknown s!"unclassified host in {key} in {name}" := by
      funext s
      unfold observeHostIn unknown
      rw [ite_eq_right classified]
    rw [unclassified]
    exact reachFrame_unknown r R cells A _ _

end CoreJS

end
