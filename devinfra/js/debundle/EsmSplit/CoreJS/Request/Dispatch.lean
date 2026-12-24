module

public import EsmSplit.CoreJS.AsyncPrefixFrame
import EsmSplit.CoreJS.IteratorFrame
import EsmSplit.CoreJS.OperatorFrame
import EsmSplit.CoreJS.Request.Allocation
import EsmSplit.CoreJS.Request.Property
public import EsmSplit.CoreJS.Request.Call
public import EsmSplit.CoreJS.Runtime.AsyncOps
public import EsmSplit.CoreJS.BindingFrame

@[expose] public section

/-! Frame the CoreJS primitive operations and every request the opaque world can issue. -/

namespace CoreJS

variable {W : World}

private theorem reachFrame_logLine {r R cells A} (line : List String) :
    ReachFrame G r R cells A (SafeVal A)
      (do
        modifyState fun s => { s with out := s.out.push (" ".intercalate line) }
        pure Val.undef : M W Val) := by
  constructor
  · intros
    rfl
  · intro s _ _
    exact Preserves.effects _ _ _ _ _
  · intro s hs _
    exact
      ⟨(fun _ h => by cases h), hs.handed, hs.supplied, fun n b hn edge => by
        cases edge with
        | obj ho hm => exact hs.closed _ _ hn (.obj ho hm)
        | cell hc hm => exact hs.closed _ _ hn (.cell hc hm)⟩
  · exact fun _ _ _ roots => ⟨roots.queued, roots.errors⟩

theorem reachFrame_prim_log {r R cells A} (call : Call W) (args : List Val) :
    ReachFrame G r R cells A (SafeVal A) (prim call .log args) := by
  simp only [prim]
  have rest :
    ReachFrame G r R cells A (SafeVal A)
      (do
        let line ← lift (args.mapM logArg)
        modifyState fun s => { s with out := s.out.push (" ".intercalate line) }
        pure Val.undef : M W Val) :=
    (reachFrame_lift (r := r) (R := R) (cells := cells) (A := A) (args.mapM logArg) (P := fun _ =>
          True) fun _ _ => trivial).bind
      fun line _ => reachFrame_logLine line
  split
  · rename_i format head tail
    split
    · exact reachFrame_unknown r R cells A _ _
    · exact rest
  · exact rest

private theorem reachFrame_concatSpreadable {r R cells A} (away : Away r R A) (call : Call W)
    (hf : CallFramed G r R cells A call) (root : A (.obj objectProto)) (arrayRoot : A (.obj arrayProto))
    (intrinsic : ∀ i, A (.obj ⟨0, i⟩))
    (v : Val) (safe : SafeVal A v) :
    ReachFrame G r R cells A (SafeVal A) (concatSpreadable call v) := by
  have boolean (b : Bool) : ReachFrame G r R cells A (SafeVal A) (pure (.bool b) : M W Val) :=
    reachFrame_pure r R cells A _ (fun _ hn => by cases hn)
  cases v <;> simp only [concatSpreadable] <;>
    first
    | exact boolean false
    | exact reachFrame_unknown r R cells A _ _
    | skip
  case obj a =>
    apply (reachFrame_getProp away call hf root arrayRoot intrinsic _ _ safe).bind
    intro hook _
    split
    · exact reachFrame_arrayIsArray away (.obj a) safe
    · exact
        (reachFrame_lift (P := fun _ => True) (toBoolean hook W.hostObject) (fun _ _ => trivial)).bind
          fun flag _ => boolean flag

private theorem reachFrame_readRegExp {r R cells A} (away : Away r R A) (call : Call W)
    (hf : CallFramed G r R cells A call) (root : A (.obj objectProto)) (arrayRoot : A (.obj arrayProto))
    (intrinsic : ∀ i, A (.obj ⟨0, i⟩))
    (getter : RegExpGetter)
    (v : Val) (safe : SafeVal A v) :
    ReachFrame G r R cells A (SafeVal A) (readRegExp call getter v) := by
  unfold readRegExp
  apply (reachFrame_requireObj _ v safe).bind
  intro a ha
  have slot (letter : Option Char) :
    ReachFrame G r R cells A (SafeVal A)
      (do
        regexpSlot a (← getNonProxyObj a).regexp letter : M W Val) := by
    apply (reachFrame_getNonProxyObj away ha).bind
    intro o _
    unfold regexpSlot
    cases o.regexp <;> cases letter <;> simp only <;> repeat' split
    all_goals
      first
      | exact reachFrame_pure r R cells A _ (fun _ hn => by cases hn)
      | exact reachFrame_unknown r R cells A _ _
      | exact reachFrame_typeError _
  cases getter with
  | source => exact slot none
  | flag c => exact slot (some c)
  | flags =>
    have flags (keys : List (String × String)) :
      ReachFrame G r R cells A (fun _ => True) (regexpFlags call v keys) := by
      induction keys with
      | nil => exact reachFrame_pure r R cells A _ trivial
      | cons pair rest ih =>
        rcases pair with ⟨key, letter⟩
        apply (reachFrame_getProp away call hf root arrayRoot intrinsic v (.str key) safe).bind
        intro value _
        apply (reachFrame_lift (P := fun _ => True) (toBoolean value W.hostObject) (fun _ _ => trivial)).bind
        intro enabled _
        exact ih.bind fun tail _ => reachFrame_pure r R cells A _ trivial
    exact
      (flags regexpFlagOrder).bind fun text _ =>
        reachFrame_pure r R cells A (P := SafeVal A) (Val.str text) (fun _ hn => by cases hn)

private theorem reachFrame_instanceOf {r R cells A} (away : Away r R A) (call : Call W)
    (hf : CallFramed G r R cells A call) (root : A (.obj objectProto)) (arrayRoot : A (.obj arrayProto))
    (intrinsic : ∀ i, A (.obj ⟨0, i⟩))
    (value ctor : Val)
    (hv : SafeVal A value) (hc : SafeVal A ctor) :
    ReachFrame G r R cells A (SafeVal A) (instanceOf call value ctor) := by
  have boolean (b : Bool) :=
    reachFrame_pure (W := W) (G := G) r R cells A (P := SafeVal A) (Val.bool b) (fun _ h => by cases h)
  have ordinary : ReachFrame G r R cells A (SafeVal A) (ordinaryInstance call value ctor) := by
    cases value <;> simp only [ordinaryInstance] <;> try exact boolean false
    all_goals try exact reachFrame_unknown r R cells A _ _
    case obj
      a =>
      refine
        (reachFrame_getProp away call hf root arrayRoot intrinsic ctor (.str "prototype") hc).bind fun proto h =>
          ?_
      refine (reachFrame_requireObj _ proto h).bind fun target ht => ?_
      refine (reachFrame_getNonProxyObj away (safeVal_obj.1 hv)).bind fun o ho => ?_
      have safeParent (p : Addr) (hp : p ∈ o.proto) : A (.obj p) := by
        have parent : o.proto = some p := hp
        exact ho _ (by simp [Obj.nodes, parent])
      exact (reachFrame_chainContains away ht o.proto safeParent).bind fun b _ => boolean b
  unfold instanceOf
  refine (reachFrame_requireObj _ ctor hc).bind fun _ _ => ?_
  refine
    (reachFrame_getProp away call hf root arrayRoot intrinsic ctor (.symbol (.wellKnown .hasInstance)) hc).bind
      fun method hm => ?_
  split
  · apply (reachFrame_isCallable away ctor hc).bind
    intro b _
    split <;>
      first
      | exact ordinary
      | exact boolean false
  split
  · apply (reachFrame_isCallable away ctor hc).bind
    intro b _
    split <;>
      first
      | exact ordinary
      | exact reachFrame_typeError _
  · refine (hf method ctor [value] hm hc (by simpa using hv)).bind fun result _ => ?_
    exact
      (reachFrame_lift (P := fun _ => True) (toBoolean result W.hostObject) (fun _ _ => trivial)).bind fun b _ =>
        boolean b

private theorem reachFrame_startForInWatch {r R cells A} (away : Away r R A) (watch : Bool)
    (a : Addr) (address : A (.obj a)) (o : Obj) :
    ReachFrame G r R cells A (fun _ => True) (startForInWatch watch a o : M W Unit) := by
  unfold startForInWatch
  split
  · refine reachFrame_modifyObj away a address (fun o => { o with forInRevision := some 0 }) ?_ (fun _ _ => rfl) (fun _ _ => ⟨rfl, rfl, rfl, rfl⟩)
    intro object node member
    exact Or.inl (by simpa [Obj.nodes] using member)
  · exact reachFrame_pure r R cells A _ trivial

private theorem reachFrame_forInLevels {r R cells A} (away : Away r R A) (watch : Bool) (n : Nat) (a : Addr)
    (address : A (.obj a)) : ReachFrame G r R cells A (fun _ => True) (forInLevels watch n a : M W _) := by
  induction n generalizing a with
  | zero => exact reachFrame_unknown r R cells A _ _
  | succ n ih =>
    simp only [forInLevels]
    apply (reachFrame_getForKeyOrder away address true).bind
    intro obj safe
    split
    · exact reachFrame_unknown r R cells A _ _
    · apply (reachFrame_startForInWatch away watch a address obj).bind
      intro _ _
      cases parent : obj.proto with
      | none =>
        simp only [pure_bind]
        exact reachFrame_pure r R cells A _ trivial
      | some b =>
        have aParent : A (.obj b) := safe _ (by simp [Obj.nodes, parent])
        exact (ih b aParent).bind fun _ _ => reachFrame_pure r R cells A _ trivial

private theorem reachFrame_forInBaseLevels {r R cells A} (away : Away r R A) (watch : Bool) (base : Val)
    (safe : SafeVal A base) :
    ReachFrame G r R cells A (fun _ => True) (forInBaseLevels watch base : M W _) := by
  cases base <;>
    first
    | exact reachFrame_pure r R cells A [] trivial
    | exact reachFrame_forInLevels away watch 32 _ (safeVal_obj.1 safe)
    | exact reachFrame_unknown r R cells A _ _

private theorem reachFrame_forInKeys {r R cells A} (away : Away r R A)
    (objects : ∀ a : Addr, Runs G r a.region → A (.obj a)) (base : Val) (safe : SafeVal A base) :
    ReachFrame G r R cells A (SafeVal A) (forInKeys base : M W Val) := by
  unfold forInKeys
  apply (reachFrame_forInBaseLevels away true base safe).bind
  intro levels _
  apply
    (reachFrame_alloc _ ?_ objects).bind fun addr address =>
      reachFrame_pure r R cells A (Val.obj addr) (safeVal_obj.2 address)
  simp [forInKeyTable, Obj.nodes, Property.nodes, Val.nodes]
  intro _ _ property _ _ _ _ equality member
  subst property
  simp at member

private theorem reachFrame_checkForInKeys {r R cells A} (away : Away r R A) (base table : Val)
    (baseSafe : SafeVal A base) (tableSafe : SafeVal A table) :
    ReachFrame G r R cells A (SafeVal A) (checkForInKeys base table : M W Val) := by
  unfold checkForInKeys
  apply (reachFrame_requireObj "for-in key table" table tableSafe).bind
  intro a address
  apply (reachFrame_getNonProxyObj away address).bind
  intro obj _
  apply (reachFrame_forInBaseLevels away false base baseSafe).bind
  intro levels _
  split
  · exact reachFrame_pure r R cells A Val.undef (by simp [SafeVal, Val.nodes])
  · exact reachFrame_unknown r R cells A _ _

private theorem reachFrame_privateSlot {r R cells A} (away : Away r R A) (call : Call W)
    (hf : CallFramed G r R cells A call) (op : PrivateOp) (table receiver value setter : Val)
    (ht : SafeVal A table) (hr : SafeVal A receiver) (hv : SafeVal A value)
    (hs : SafeVal A setter) :
    ReachFrame G r R cells A (SafeVal A)
      (privateSlot call op table receiver value setter : M W Val) := by
  unfold privateSlot
  apply (reachFrame_requireObj "private name table" table ht).bind
  intro table ha
  apply (reachFrame_requireObj "private member receiver" receiver hr).bind
  intro key _
  apply (reachFrame_lookupProp away ha (.symbol (.fresh key))).bind
  intro present hp
  have someSafe {v : Val} (h : SafeVal A v) : ∀ x, x ∈ some v → SafeVal A x := by
    intro x hx
    cases hx
    exact h
  have noneSafe : ∀ v, v ∈ (none : Option Val) → SafeVal A v := by
    intro v h
    cases h
  have save (w : Option Bool) :
    ReachFrame G r R cells A (SafeVal A)
      (do
        defineOwn table (.symbol (.fresh key)) { value := some value, writable := w };
        pure value : M W Val) :=
    (reachFrame_defineOwn away ha (.symbol (.fresh key)) { value := some value, writable := w }
          ⟨someSafe hv, noneSafe, noneSafe⟩).bind
      fun _ _ => reachFrame_pure r R cells A value hv
  have install :
    ReachFrame G r R cells A (SafeVal A)
      (do
        defineOwn table (.symbol (.fresh key)) { get := some value, set := some setter };
        pure Val.undef : M W Val) :=
    (reachFrame_defineOwn away ha (.symbol (.fresh key)) { get := some value, set := some setter }
          ⟨noneSafe, someSafe hv, someSafe hs⟩).bind
      fun _ _ => reachFrame_pure r R cells A (P := SafeVal A) Val.undef (fun _ h => by cases h)
  have dataSafe {v : Val} {w e c : Bool} (h : present = some (.data v w e c)) : SafeVal A v :=
    fun n hn => hp _ h n (by simpa [Property.nodes] using hn)
  have getterSafe {g s : Val} {e c : Bool} (h : present = some (.accessor g s e c)) :
      SafeVal A g :=
    fun n hn => hp _ h n (by simp [Property.nodes, hn])
  have setterSafe {g s : Val} {e c : Bool} (h : present = some (.accessor g s e c)) :
      SafeVal A s :=
    fun n hn => hp _ h n (by simp [Property.nodes, hn])
  split <;>
    first
    | exact reachFrame_throwErr r R cells A _ _ _
    | exact save _
    | exact install
    | exact reachFrame_pure r R cells A (P := SafeVal A) (Val.bool _) (fun _ h => by cases h)
    | exact reachFrame_pure r R cells A _ (dataSafe rfl)
    | exact hf _ _ _ (getterSafe rfl) hr (by simp)
    | exact (hf _ _ _ (setterSafe rfl) hr (by simpa using hv)).bind
        fun _ _ => reachFrame_pure r R cells A value hv

private theorem templateArray_nodes {A : HeapNode → Prop} (root : A (.obj arrayProto))
    (values : List Val) (raw : Option Val) (safe : ∀ v ∈ values, SafeVal A v)
    (rawSafe : ∀ v ∈ raw, SafeVal A v) : ∀ n ∈ (templateArrayObject values raw).nodes, A n := by
  intro node hn
  simp only [templateArrayObject, Obj.array_nodes, List.mem_cons, List.mem_nil_iff, or_false,
    List.mem_flatMap, List.mem_append, List.mem_map] at hn
  rcases hn with rfl | ⟨p, hmem, hnode⟩
  · exact root
  · rcases hmem with (⟨item, hitem, rfl⟩ | rfl) | ⟨v, hv, rfl⟩
    · exact safe item.1 (List.fst_mem_of_mem_zipIdx hitem) node hnode
    · cases hnode
    · exact rawSafe v (Option.mem_toList.mp hv) node hnode

theorem sparseArray_nodes {A : HeapNode → Prop} (root : A (.obj arrayProto)) (holes : List Nat)
    (values : List Val) (safe : ∀ v ∈ values, SafeVal A v) :
    ∀ n ∈ (sparseArrayObject holes values).nodes, A n := by
  intro node hn
  simp only [sparseArrayObject, Obj.array_nodes, List.mem_cons, List.mem_nil_iff, or_false,
    List.mem_flatMap, List.mem_append, List.mem_map, List.mem_filter] at hn
  rcases hn with rfl | ⟨p, hmem, hnode⟩
  · exact root
  · rcases hmem with ⟨item, ⟨hitem, _⟩, rfl⟩ | rfl
    · exact safe item.1 (List.fst_mem_of_mem_zipIdx hitem) node hnode
    · cases hnode

private theorem reachFrame_stringSplit {r R cells A} (away : Away r R A) (call : Call W)
    (framed : CallFramed G r R cells A call) (objectRoot : A (.obj objectProto))
    (arrayRoot : A (.obj arrayProto)) (intrinsic : ∀ i, A (.obj ⟨0, i⟩))
    (objects : ∀ a : Addr, Runs G r a.region → A (.obj a)) (receiver separator limit : Val)
    (receiverSafe : SafeVal A receiver) (separatorSafe : SafeVal A separator)
    (limitSafe : SafeVal A limit) :
    ReachFrame G r R cells A (SafeVal A) (stringSplit call receiver separator limit) := by
  have fieldsFrame (fields : List JSString) :
      ReachFrame G r R cells A (SafeVal A) (splitFields fields limit : M W Val) := by
    unfold splitFields
    have limitFrame :
      ReachFrame G r R cells A (fun _ => True) (stringSplitLimit limit : M W Nat) := by
      cases limit <;> simp only [stringSplitLimit] <;>
        first
        | exact reachFrame_pure r R cells A _ trivial
        | exact reachFrame_unknown r R cells A _ _
    apply limitFrame.bind
    intro max _
    have partsSafe : ∀ v ∈ (fields.take max).map Val.str, SafeVal A v := by
      intro value mem
      obtain ⟨part, _, rfl⟩ := List.mem_map.1 mem
      simp [SafeVal, Val.nodes]
    exact (reachFrame_alloc _ (sparseArray_nodes arrayRoot [] _ partsSafe) objects).bind fun address found =>
      reachFrame_pure r R cells A _ (safeVal_obj.2 found)
  cases receiver <;> cases separator <;> simp only [stringSplit] <;>
    try exact reachFrame_unknown r R cells A _ _
  case str.obj text a =>
    unfold splitRegExp
    apply (reachFrame_getNonProxyObj away (safeVal_obj.1 separatorSafe)).bind
    intro obj _
    apply (reachFrame_getNonProxyObj away (intrinsic _)).bind
    intro proto _
    split
    · exact fieldsFrame _
    · exact reachFrame_unknown r R cells A _ _
  case str.str text delimiter =>
    apply (reachFrame_getProp away call framed objectRoot arrayRoot intrinsic _ _ separatorSafe).bind
    intro method methodSafe
    split
    · exact fieldsFrame _
    · apply framed method _ _ methodSafe separatorSafe
      intro value member
      simp only [List.mem_cons, List.not_mem_nil, or_false] at member
      rcases member with rfl | rfl
      · exact receiverSafe
      · exact limitSafe

private theorem pendingPromiseObject_edges {A : HeapNode → Prop} (root : A (.obj promiseProto)) :
    ∀ node ∈ (Promise.pendingObject promiseProto).nodes, A node := by
  intro node h
  simp [Promise.pendingObject, Obj.nodes, Obj.promise, PromiseSlot.nodes] at h
  subst node
  exact root

private theorem reachFrame_iteratorResult {r R cells A}
    (root : A (.obj objectProto)) (objects : ∀ a : Addr, Runs G r a.region → A (.obj a))
    (value : Val) (done : Bool) (safe : SafeVal A value) :
    ReachFrame G r R cells A (SafeVal A) (iteratorResult value done : M W Val) := by
  unfold iteratorResult
  refine (reachFrame_alloc _ ?_ objects).bind fun a ha =>
    reachFrame_pure r R cells A (Val.obj a) (safeVal_obj.2 ha)
  intro node member
  simp [Obj.nodes, Property.nodes, Val.nodes] at member
  rcases member with rfl | edge
  · exact root
  · exact safe _ edge

private theorem reachFrame_mapValues {r R cells A} (away : Away r R A)
    (errors : NativeErrorsFramed W G r R cells A)
    (root : A (.obj mapIteratorProto)) (objects : ∀ a : Addr, Runs G r a.region → A (.obj a))
    (receiver : Val) (safe : SafeVal A receiver) :
    ReachFrame G r R cells A (SafeVal A) (mapValues receiver : M W Val) := by
  unfold mapValues
  apply (reachFrame_readMap away errors receiver safe).bind
  intro _ _
  cases receiver <;> try exact reachFrame_unknown r R cells A _ _
  case obj source =>
    refine (reachFrame_alloc _ ?_ objects).bind fun a ha =>
      reachFrame_pure r R cells A (Val.obj a) (safeVal_obj.2 ha)
    intro node member
    simp [Obj.nodes, Obj.mapValueCursor] at member
    rcases member with rfl | rfl
    · exact root
    · exact safeVal_obj.1 safe

private theorem reachFrame_arrayValues {r R cells A}
    (root : A (.obj arrayIteratorProto)) (objects : ∀ a : Addr, Runs G r a.region → A (.obj a))
    (receiver : Val) (safe : SafeVal A receiver) :
    ReachFrame G r R cells A (SafeVal A) (arrayValues receiver : M W Val) := by
  unfold arrayValues
  refine (reachFrame_arrayValuesSource receiver safe).bind fun source hs => ?_
  refine (reachFrame_alloc _ ?_ objects).bind fun a ha =>
    reachFrame_pure r R cells A (Val.obj a) (safeVal_obj.2 ha)
  intro node member
  simp [Obj.nodes, Obj.mapValueCursor] at member
  rcases member with rfl | rfl
  · exact root
  · exact hs

private theorem reachFrame_valueAtCursor {r R cells A} (away : Away r R A)
    (errors : NativeErrorsFramed W G r R cells A)
    (brand : ValueIteratorBrand) (source : Addr) (index : Nat) (safe : A (.obj source)) :
    ReachFrame G r R cells A (fun result => ∀ v, result = some v → SafeVal A v)
      (valueAtCursor brand source index : M W (Option Val)) := by
  cases brand <;> simp only [valueAtCursor]
  · apply (reachFrame_readMap away errors (.obj source) (safeVal_obj.2 safe)).bind
    intro entries entriesSafe
    refine reachFrame_pure _ _ _ _ _ ?_
    intro v hv
    obtain ⟨entry, found, rfl⟩ := Option.map_eq_some_iff.mp hv
    exact (entriesSafe _ (List.mem_of_getElem? found)).2
  · apply (reachFrame_getNonProxyObj away safe).bind
    intro obj ownSafe
    split <;> try exact reachFrame_unknown r R cells A _ _
    split <;> try exact reachFrame_unknown r R cells A _ _
    split
    · exact reachFrame_pure _ _ _ _ none (by simp)
    split <;> try exact reachFrame_unknown r R cells A _ _
    rename_i value _ _ _ found
    refine reachFrame_pure _ _ _ _ (some value) ?_
    intro v h node edge
    cases Option.some.inj h
    exact ownSafe node (ownProperty_nodes found (by simpa [Property.nodes] using edge))

private theorem reachFrame_valueIteratorNext {r R cells A} (away : Away r R A)
    (errors : NativeErrorsFramed W G r R cells A)
    (root : A (.obj objectProto)) (objects : ∀ a : Addr, Runs G r a.region → A (.obj a))
    (brand : ValueIteratorBrand) (receiver : Val) (safe : SafeVal A receiver) :
    ReachFrame G r R cells A (SafeVal A) (valueIteratorNext brand receiver : M W Val) := by
  have finished := reachFrame_iteratorResult (W := W) (G := G) (R := R) (cells := cells) root objects Val.undef true
    (by simp [SafeVal, Val.nodes])
  unfold valueIteratorNext
  cases receiver <;> try exact errors .type _
  case obj address =>
    have ha := safeVal_obj.1 safe
    apply (reachFrame_getNonProxyObj away ha).bind
    intro obj nodes
    split
    · rename_i cursor hc
      split <;> try exact errors .type _
      split
      · rename_i source hs
        have sourceSafe : A (.obj source) := nodes _ (by simp [Obj.nodes, hc, hs])
        apply (reachFrame_valueAtCursor away errors brand source cursor.index sourceSafe).bind
        intro item safeItem
        cases item with
        | some value =>
          apply (reachFrame_modifyObj away address ha (Obj.withMapValueCursor {cursor with index := cursor.index + 1}) ?_
            (fun _ o => by simp [Obj.propertySnapshot]) (fun _ o => ⟨by simp, by simp, by simp, by simp⟩)).bind
          · intro _ _
            exact reachFrame_iteratorResult root objects value false
              (safeItem value rfl)
          · intro o n member
            unfold Obj.withMapValueCursor at member
            split at member
            · simp only [Obj.nodes, Obj.internalNodes, Obj.setData, Obj.mapData, Obj.mapValueCursor, Obj.proxy,
                ObjKind.setData?, ObjKind.mapData?, ObjKind.mapValueCursor?, ObjKind.proxy?, ObjKind.generator?, ObjKind.promise?, List.mem_append,
                Option.toList_some, Option.toList_none, List.flatMap_cons, List.flatMap_nil, List.append_nil,
                List.nil_append, List.map_cons, List.map_nil, List.mem_singleton, hs] at member
              simp only [Obj.nodes, Obj.internalNodes, List.mem_append]
              rcases member with old | new
              · exact Or.inl (Or.inl old)
              · subst n
                exact Or.inr sourceSafe
            · exact Or.inl member
        | none =>
          apply (reachFrame_modifyObj away address ha (Obj.withMapValueCursor {cursor with source := none}) ?_
            (fun _ o => by simp [Obj.propertySnapshot]) (fun _ o => ⟨by simp, by simp, by simp, by simp⟩)).bind
          · intro _ _
            exact finished
          · intro o n member
            unfold Obj.withMapValueCursor at member
            split at member
            · simp only [Obj.nodes, Obj.internalNodes, Obj.setData, Obj.mapData, Obj.mapValueCursor, Obj.proxy,
                ObjKind.setData?, ObjKind.mapData?, ObjKind.mapValueCursor?, ObjKind.proxy?, ObjKind.generator?, ObjKind.promise?, List.mem_append,
                Option.toList_some, Option.toList_none, List.flatMap_cons, List.flatMap_nil, List.append_nil,
                List.map_nil] at member
              simp only [Obj.nodes, Obj.internalNodes, List.mem_append]
              exact Or.inl (Or.inl member)
            · exact Or.inl member
      · exact finished
    · exact errors .type _

private theorem react_nodes (reaction : PromiseReaction) (o : Obj) (n : HeapNode)
    (h : n ∈ (o.mapPromise (PromiseSlot.react reaction)).nodes) :
    n ∈ o.nodes ∨ n ∈ reaction.nodes := by
  rcases Obj.mapPromise_nodes h with old | ⟨slot, found, mem⟩
  · exact Or.inl old
  · by_cases added : n ∈ reaction.nodes
    · exact Or.inr added
    · refine Or.inl (Obj.promise_nodes found ?_)
      cases slot <;> simpa [PromiseSlot.react, PromiseSlot.nodes, added] using mem

theorem reachFrame_performPromiseThen {r R cells A} (away : Away r R A) {promise : Addr}
    (hp : A (.obj promise)) (reaction : PromiseReaction) (safe : ∀ n ∈ reaction.nodes, A n) :
    ReachFrame G r R cells A (fun _ => True) (performPromiseThen promise reaction : M W Unit) := by
  unfold performPromiseThen
  apply (reachFrame_getNonProxyObj away hp).bind
  intro obj closed
  split
  · exact reachFrame_modifyObj away promise hp _
      (fun o n h => (react_nodes reaction o n h).imp id (safe n))
        (fun _ o => by simp [Obj.propertySnapshot]) (fun _ o => by simp)
  · rename_i value slot
    have argument : SafeVal A value := fun n edge => closed n (Obj.promise_nodes slot edge)
    exact reachFrame_enqueueJobs _ (by simpa using PromiseReaction.job_safe safe argument .fulfill)
  · rename_i reason slot
    have argument : SafeVal A reason := fun n edge => closed n (Obj.promise_nodes slot edge)
    exact reachFrame_enqueueJobs _ (by simpa using PromiseReaction.job_safe safe argument .reject)
  · exact reachFrame_unknown r R cells A _ _

theorem reachFrame_awaitedPromise {r R cells A} (away : Away r R A)
    (outside : ∀ a : Addr, Runs G r a.region → A (.obj a)) (promiseRoot : A (.obj promiseProto))
    {call : Call W} (calls : CallFramed G r R cells A call) (framed : AsyncPrefix.ObjectFramed G r R cells A call)
    (value : Val) (safe : SafeVal A value) :
    ReachFrame G r R cells A (fun a => A (.obj a)) (awaitedPromise call value : M W Addr) := by
  unfold awaitedPromise
  cases value
  case obj a =>
    apply (reachFrame_getNonProxyObj away (safeVal_obj.1 safe)).bind
    intro o _
    split
    · apply (reachFrame_getFrom away call calls (safeVal_obj.1 safe) _ safe _).bind
      intro ctor _
      split
      · exact reachFrame_pure r R cells A (P := fun a => A (.obj a)) a (safeVal_obj.1 safe)
      · exact reachFrame_unknown r R cells A _ _
    · apply (AsyncPrefix.allocate_reachFrame promiseProto promiseRoot outside).bind
      intro wrapper hw
      exact (framed wrapper a hw (safeVal_obj.1 safe)).bind fun _ _ =>
        reachFrame_pure r R cells A (P := fun a => A (.obj a)) wrapper hw
  case host => exact reachFrame_unknown r R cells A _ _
  case error => exact reachFrame_unknown r R cells A _ _
  all_goals
    refine reachFrame_alloc _ ?_ outside
    intro node member
    simp [Obj.nodes, Obj.internalNodes, Obj.promise, PromiseSlot.nodes, Val.nodes] at member
    subst node
    exact promiseRoot

/-- An async body runs to its first `await` inside the envelope: the handlers it allocates keep only the
function's scope and promise. -/
theorem runAsyncBody_reachFrame {r R cells A} (away : Away r R A)
    (errors : NativeErrorsFramed W G r R cells A)
    (outside : ∀ a : Addr, Runs G r a.region → A (.obj a)) (promiseRoot : A (.obj promiseProto))
    (functionRoot : A (.obj functionProto)) {call : Call W} (calls : CallFramed G r R cells A call)
    (framed : AsyncPrefix.ObjectFramed G r R cells A call)
    {body : Env → List Stmt → M W Flow}
    (stmts : ∀ env ss, Env.Safe A env →
      ReachFrame G r R cells A (fun flow => ∀ v, flow = .ret v → SafeVal A v) (body env ss))
    {promise : Addr} (hp : A (.obj promise)) {env : Env} (henv : Env.Safe A env) (ss : List Stmt) :
    ReachFrame G r R cells A (fun result => ∀ value, result = some value → SafeVal A value)
      (runAsyncBody call body promise env ss : M W (Option Val)) := by
  have result (flow : Flow) (safe : ∀ v, flow = .ret v → SafeVal A v) :
      ReachFrame G r R cells A (fun result => ∀ value, result = some value → SafeVal A value)
        (do pure (some (← Flow.functionResult flow)) : M W (Option Val)) := by
    cases flow
    case ret v => exact reachFrame_pure r R cells A (some v) (fun _ h => by cases h; exact safe v rfl)
    all_goals exact reachFrame_pure r R cells A (some Val.undef) (fun _ h => by cases h; intro _ hn; cases hn)
  unfold runAsyncBody
  split
  · exact (stmts env ss henv).bind result
  · rename_i before target operand rest _
    apply (stmts env before henv).bind
    intro flow safe
    split
    · apply (reachFrame_readVar away errors env operand henv).bind
      intro value hv
      simp only [awaitValue]
      refine ReachFrame.bind (P := fun _ => True) ?_ fun _ _ => reachFrame_pure r R cells A none (fun _ h => by cases h)
      apply (reachFrame_awaitedPromise away outside promiseRoot calls framed value hv).bind
      intro awaited ha
      have handler (rejected : Bool) : ∀ node ∈ (awaitHandler rest env target promise rejected).nodes, A node := by
        intro node member
        simp only [awaitHandler, Obj.nodes, Obj.internalNodes, Obj.setData, Obj.mapData, Obj.mapValueCursor, Obj.proxy,
          Obj.generator, ObjKind.setData?, ObjKind.mapData?, ObjKind.mapValueCursor?, ObjKind.proxy?, ObjKind.generator?, ObjKind.promise?,
          Code.nodes, Option.toList_some, Option.toList_none,
          List.map_cons, List.map_nil, List.flatMap_cons, List.flatMap_nil, List.append_nil,
          List.mem_append, List.mem_cons, List.not_mem_nil, or_false] at member
        rcases member with protoNode | inEnv | promiseNode
        · subst protoNode; exact functionRoot
        · exact henv _ inEnv
        · subst promiseNode; exact hp
      apply (reachFrame_alloc _ (handler false) outside).bind
      intro onFulfilled hf
      apply (reachFrame_alloc _ (handler true) outside).bind
      intro onRejected hr
      refine reachFrame_performPromiseThen away ha _ ?_
      intro node member
      simp only [PromiseReaction.nodes, Option.toList_some, Option.toList_none, List.flatMap_cons,
        List.flatMap_nil, List.append_nil, List.nil_append, List.mem_append, Val.nodes,
        List.mem_cons, List.not_mem_nil, or_false] at member
      rcases member with fulfilled | rejected
      · subst fulfilled; exact hf
      · subst rejected; exact hr
    · exact result flow safe

private theorem reachFrame_promiseHandler {r R cells A} (away : Away r R A) (v : Val) (safe : SafeVal A v) :
    ReachFrame G r R cells A (fun handler => ∀ h ∈ handler, SafeVal A h) (promiseHandler v : M W (Option Val)) := by
  unfold promiseHandler
  apply (reachFrame_unop away .typeof v safe).bind
  intro type _
  split
  · exact reachFrame_pure r R cells A (some v) (fun h member => by cases member; exact safe)
  · exact reachFrame_pure r R cells A none (fun h member => by cases member)

theorem reachFrame_prim {r R cells A} (away : Away r R A) (call : Call W)
    (hf : CallFramed G r R cells A call) (objects : ∀ a : Addr, Runs G r a.region → A (.obj a))
    (root : A (.obj objectProto)) (arrayRoot : A (.obj arrayProto))
    (promiseRoot : A (.obj promiseProto)) (intrinsic : ∀ i, A (.obj ⟨0, i⟩))
    (p : Prim) (args : List Val)
    (safe : ∀ x ∈ args, SafeVal A x) : ReachFrame G r R cells A (SafeVal A) (prim call p args) := by
  cases p with
  | bigint n => exact reachFrame_pure r R cells A (Val.bigint n) (fun _ hn => by cases hn)
  | regExpGet getter => exact reachFrame_readRegExp away call hf root arrayRoot intrinsic getter _ (safe_arg safe 0)
  | valueTypeof => exact reachFrame_unop away .typeof _ (safe_arg safe 0)
  | isConcatSpreadable =>
    exact reachFrame_concatSpreadable away call hf root arrayRoot intrinsic _ (safe_arg safe 0)
  | globalTypeof name => exact reachFrame_observeGlobalTypeof r R cells A name
  | globalObject =>
    exact reachFrame_pure r R cells A (P := SafeVal A) (.obj CoreJS.globalObject)
      (safeVal_obj.2 (intrinsic _))
  | globalRef name => exact reachFrame_readObservedRef intrinsic (.binding name)
  | importMeta key => exact reachFrame_readHostRef r R cells A (.importMeta key)
  | wellKnownSymbol
    sym =>
    apply (reachFrame_readHostRef r R cells A (.property "Symbol" sym.member)).bind
    intro value _
    split
    · exact
        reachFrame_pure r R cells A (P := SafeVal A) (.symbol (.wellKnown sym))
          (by simp [SafeVal, Val.nodes])
    · exact reachFrame_unknown r R cells A _ _
  | iteratorSymbol =>
    exact reachFrame_pure r R cells A (P := SafeVal A) (.symbol (.wellKnown .iterator)) (by simp [SafeVal, Val.nodes])
  | iteratorObject =>
    exact (reachFrame_requireIteratorObject _ _ (safe_arg safe 0)).bind fun _ ha =>
      reachFrame_pure r R cells A _ (safeVal_obj.2 ha)
  | freshSymbol =>
    apply (reachFrame_readHostRef r R cells A (.binding "Symbol")).bind
    intro value _
    repeat'
      first
      | exact reachFrame_allocSymbol objects
      | exact reachFrame_unknown r R cells A _ _
      | split
  | opaqueAmbientRef name
  | opaqueConstructorRef name => exact reachFrame_unknown r R cells A _ _
  | opaqueAmbientMemberRef receiver member => exact reachFrame_unknown r R cells A _ _
  | instanceOf =>
    exact reachFrame_instanceOf away call hf root arrayRoot intrinsic _ _ (safe_arg safe 0) (safe_arg safe 1)
  | privateSlot op =>
    exact reachFrame_privateSlot away call hf op _ _ _ _ (safe_arg safe 0) (safe_arg safe 1)
      (safe_arg safe 2) (safe_arg safe 3)
  | callWithReceiver =>
    exact hf _ _ _ (safe_arg safe 0) (safe_arg safe 1) (fun v h => safe v (List.mem_of_mem_drop h))
  | checkArrayFrom =>
    apply (reachFrame_readHostRef r R cells A (.binding "Array")).bind
    intro receiver _
    split <;> try exact reachFrame_unknown r R cells A _ _
    apply (reachFrame_readHostRef r R cells A (.property IntrinsicName.array "from")).bind
    intro method _
    split <;>
      first
      | exact reachFrame_unknown r R cells A _ _
      | exact reachFrame_pure r R cells A Val.undef (by simp [SafeVal, Val.nodes])
  | templateIterable =>
    have sv := safe_arg safe 0
    simp only [prim]
    generalize eq : args.getD 0 .undef = v at sv ⊢
    cases v <;> try exact reachFrame_unknown r R cells A _ _
    case obj a =>
      apply (reachFrame_getNonProxyObj away (safeVal_obj.1 sv)).bind
      intro o _
      split
      · exact reachFrame_unknown r R cells A _ _
      · apply (reachFrame_lookupProp away (safeVal_obj.1 sv) (.symbol (.wellKnown .iterator))).bind
        intro method _
        split <;>
          first
          | exact reachFrame_unknown r R cells A _ _
          | exact reachFrame_pure r R cells A _ sv
  | templateArray
    cooked =>
    apply (reachFrame_alloc _ (templateArray_nodes arrayRoot _ _ ?_ ?_) objects).bind
    · intro a ha
      exact reachFrame_pure r R cells A (Val.obj a) (safeVal_obj.2 ha)
    · intro v hv
      cases cooked
      · exact safe v hv
      · exact safe v (List.mem_of_mem_drop hv)
    · intro v hv
      cases cooked
      · cases hv
      · exact safe v (List.mem_of_mem_head? hv)
  | sparseArray holes =>
    exact
      (reachFrame_alloc _ (sparseArray_nodes arrayRoot holes args safe) objects).bind fun a ha =>
        reachFrame_pure r R cells A (Val.obj a) (safeVal_obj.2 ha)
  | sortNumericTuples => exact reachFrame_sortNumericTuples away _ _ (safe_arg safe 0) (safe_arg safe 1)
  | sortDistinctStringRecords => exact reachFrame_sortDistinctStringRecords away _ _ (safe_arg safe 0) (safe_arg safe 1)
  | replayArraySort property keys order =>
    exact reachFrame_replayArraySort away property keys order _ _ (safe_arg safe 0) (safe_arg safe 1)
  | stringSplit =>
    exact reachFrame_stringSplit away call hf root arrayRoot intrinsic objects _ _ _
      (safe_arg safe 0) (safe_arg safe 1) (safe_arg safe 2)
  | unresolvedImport _ _ => exact reachFrame_unknown r R cells A _ _
  | mapValues => exact reachFrame_mapValues away (nativeErrorsFramed objects intrinsic) (intrinsic _) objects _ (safe_arg safe 0)
  | mapIteratorNext => exact reachFrame_valueIteratorNext away (nativeErrorsFramed objects intrinsic) root objects .map _ (safe_arg safe 0)
  | arrayValues => exact reachFrame_arrayValues (intrinsic _) objects _ (safe_arg safe 0)
  | arrayIteratorNext => exact reachFrame_valueIteratorNext away (nativeErrorsFramed objects intrinsic) root objects .array _ (safe_arg safe 0)
  | allocatePromise =>
    exact (reachFrame_alloc _ (pendingPromiseObject_edges promiseRoot) objects).bind fun a ha =>
      reachFrame_pure r R cells A (Val.obj a) (safeVal_obj.2 ha)
  | isPromise =>
    have hp := safe_arg safe 0
    simp only [prim]
    split
    · rename_i promise h
      rw [h] at hp
      apply (reachFrame_getNonProxyObj away (safeVal_obj.1 hp)).bind
      intro obj _
      exact reachFrame_pure r R cells A (Val.bool obj.promise.isSome) (by simp [SafeVal, Val.nodes])
    · exact reachFrame_unknown r R cells A _ _
    · exact reachFrame_pure r R cells A (Val.bool false) (by simp [SafeVal, Val.nodes])
  | settlePromise reject =>
    have hp := safe_arg safe 0
    have hv := safe_arg safe 1
    simp only [prim]
    split
    · rename_i promise h
      rw [h] at hp
      have address := safeVal_obj.1 hp
      apply (reachFrame_getNonProxyObj away address).bind
      intro obj closed
      split
      · rename_i reactions slot
        have stored : ∀ n ∈ (PromiseSlot.pending reactions).nodes, A n :=
          fun n edge => closed n (Obj.promise_nodes slot edge)
        cases reject
        · simp only [Bool.false_eq_true, ↓reduceIte]
          generalize resolution : args.getD 1 .undef = value at hv ⊢
          cases value with
          | obj a =>
            simp only
            split
            · apply (reachFrame_promiseHandler away _ (safe_arg safe 2)).bind
              intro handler retained
              cases handler with
              | none =>
                exact (AsyncPrefix.settlePending_reachFrame away address reactions false hv stored).bind
                  fun _ _ => reachFrame_pure r R cells A Val.undef (by simp [SafeVal, Val.nodes])
              | some then_ =>
                have method := retained then_ rfl
                have queued : ∀ n ∈ (Job.resolveThenable promise (.obj a) then_).nodes, A n := by
                  intro n edge
                  simp only [Job.nodes, List.mem_cons, List.mem_append] at edge
                  rcases edge with rfl | receiver | fn
                  · exact address
                  · exact hv n receiver
                  · exact method n fn
                exact (reachFrame_enqueueJobs _ (by simpa using queued)).bind fun _ _ =>
                  reachFrame_pure r R cells A Val.undef (by simp [SafeVal, Val.nodes])
            · exact reachFrame_unknown r R cells A _ _
          | _ =>
            first
            | exact reachFrame_unknown r R cells A _ _
            | exact (AsyncPrefix.settlePending_reachFrame away address reactions false hv stored).bind
                fun _ _ => reachFrame_pure r R cells A Val.undef (by simp [SafeVal, Val.nodes])
        · simp only [↓reduceIte]
          exact (AsyncPrefix.settlePending_reachFrame away address reactions true hv stored).bind
            fun _ _ => reachFrame_pure r R cells A Val.undef (by simp [SafeVal, Val.nodes])
      · exact reachFrame_pure r R cells A Val.undef (by simp [SafeVal, Val.nodes])
      · exact reachFrame_unknown r R cells A _ _
    · exact reachFrame_unknown r R cells A _ _
  | await _ | awaitValue => exact reachFrame_unknown r R cells A _ _
  | performPromiseThen =>
    simp only [prim]
    split
    · rename_i promise h
      have hp := safe_arg safe 0
      rw [h] at hp
      apply (reachFrame_promiseHandler away _ (safe_arg safe 1)).bind
      intro onFulfilled fulfilledSafe
      apply (reachFrame_promiseHandler away _ (safe_arg safe 2)).bind
      intro onRejected rejectedSafe
      refine (reachFrame_performPromiseThen away (safeVal_obj.1 hp) _ ?_).bind fun _ _ =>
        reachFrame_pure r R cells A Val.undef (by simp [SafeVal, Val.nodes])
      intro n member
      simp only [PromiseReaction.nodes, PromiseCapability.nodes, Option.toList_some, List.flatMap_cons,
        List.flatMap_nil, List.append_nil, List.mem_append, List.mem_flatMap, Option.mem_toList] at member
      rcases member with (((capPromise | capResolve) | capReject) | ⟨handler, held, inside⟩) | ⟨handler, held, inside⟩
      · exact safe_arg safe 3 n capPromise
      · exact safe_arg safe 4 n capResolve
      · exact safe_arg safe 5 n capReject
      · exact fulfilledSafe handler held n inside
      · exact rejectedSafe handler held n inside
    · exact reachFrame_unknown r R cells A _ _
  | dynamicImport target =>
    apply
      (reachFrame_alloc _ (pendingPromiseObject_edges promiseRoot) objects).bind
    intro a ha
    exact
      (reachFrame_requestImport r R cells A target).bind fun _ _ =>
        reachFrame_pure r R cells A (Val.obj a) (safeVal_obj.2 ha)
  | forInKeys => exact reachFrame_forInKeys away objects _ (safe_arg safe 0)
  | checkForInKeys =>
    exact reachFrame_checkForInKeys away _ _ (safe_arg safe 0) (safe_arg safe 1)
  | log => exact reachFrame_prim_log call args
  | create => exact reachFrame_objectCreate args (safe_arg safe 0) objects
  | getPrototypeOf => exact reachFrame_prim_getPrototypeOf away call args safe
  | getOwnPropertyDescriptor => exact reachFrame_getOwnPropertyDescriptor away (nativeErrorsFramed objects intrinsic) objects root _ _ (safe_arg safe 0)
  | hasOwnProperty => exact reachFrame_hasOwnProperty away (nativeErrorsFramed objects intrinsic) _ _ (safe_arg safe 0)
  | setPrototypeOf => exact reachFrame_prim_setPrototypeOf away call args safe
  | defineProperty => exact reachFrame_prim_defineProperty away call false hf root arrayRoot objects intrinsic args safe
  | reflectDefineProperty => exact reachFrame_prim_defineProperty away call true hf root arrayRoot objects intrinsic args safe
  | defineProperties => exact reachFrame_prim_defineProperties away call hf root arrayRoot objects intrinsic args safe

theorem perform_prim {r R cells A} (away : Away r R A) (call : Call W)
    (construct : Val → List Val → M W Val) (code) (hf : CallFramed G r R cells A call)
    (objects : ∀ a : Addr, Runs G r a.region → A (.obj a)) (root : A (.obj objectProto))
    (arrayRoot : A (.obj arrayProto)) (promiseRoot : A (.obj promiseProto))
    (intrinsic : ∀ i, A (.obj ⟨0, i⟩)) (p : Prim)
    (args : List WVal) :
    ReachFrame G r R cells A (fun _ => True) (perform call construct code cells (.prim p args)) := by
  have regular (op : Prim) :=
    (ReachFrame.mapM args fun a _ => reachFrame_fromW (W := W) (G := G) r R cells A a).bind
      fun values safe =>
      (reachFrame_prim away call hf objects root arrayRoot promiseRoot intrinsic op values safe).bind fun result hr =>
        (reachFrame_toW r R cells A result hr).bind fun v _ =>
          reachFrame_pure r R cells A (P := fun _ => True) (Told.value v) trivial
  cases p <;>
    first
    | exact regular _
    | exact reachFrame_unknown r R cells A _ _

/-- All requests frame separation when the invoked functions and constructors
frame their smaller executions. Fresh objects of the running region and the
intrinsic objects lie in the envelope. End markers retain their existing refusal. -/
theorem perform_reachFrame {r R cells A} (away : Away r R A)
    (outside : ∀ a : Addr, Runs G r a.region → A (.obj a)) (intrinsic : ∀ i, A (.obj ⟨0, i⟩))
    (call : Call W) (construct : Val → List Val → M W Val) (code : Nat)
    (hf : CallFramed G r R cells A call)
    (hc :
      ∀ f args,
        SafeVal A f →
          (∀ a ∈ args, SafeVal A a) → ReachFrame G r R cells A (SafeVal A) (construct f args))
    (req : Request) :
    ReachFrame G r R cells A (fun _ => True) (perform call construct code cells req) := by
  have root : A (.obj objectProto) := intrinsic _
  cases req with
  | readVar i
  | keys i
  | stringKeys i => exact perform_bindingOrKeys away call construct code _ rfl
  | writeVar i v
  | initVar i v => exact perform_bindingOrKeys away call construct code _ rfl
  | enqueueMicrotask callback =>
    exact (reachFrame_fromW r R cells A callback).bind fun v safe =>
      (reachFrame_enqueueJobs [.microtask v] (by simpa [Job.nodes, SafeVal] using safe)).bind fun _ _ =>
        reachFrame_pure r R cells A (P := fun _ => True) (Told.value (.prim .undef)) trivial
  | get o k => exact perform_get away call construct code hf root (intrinsic _) intrinsic o k
  | numericArray o =>
    exact (reachFrame_fromW r R cells A o).bind fun v safe =>
      (reachFrame_readNumericArray away (intrinsic _) v safe).bind fun numbers _ =>
        reachFrame_pure r R cells A (P := fun _ => True) (Told.numbers numbers) trivial
  | setEntry receiver index =>
    apply (reachFrame_fromW r R cells A receiver).bind
    intro value safe
    apply (reachFrame_readSet away (nativeErrorsFramed outside intrinsic) value safe).bind
    intro entries accessible
    split
    · rename_i key found
      exact (reachFrame_toW r R cells A key.val (accessible key (List.mem_of_getElem? found))).bind
        fun v _ => reachFrame_pure r R cells A (Told.setEntry (some v)) trivial
    · exact reachFrame_pure r R cells A (Told.setEntry none) trivial
  | set o k v => exact perform_set away call construct code hf o k v
  | delete o k => exact perform_delete away call construct code o k
  | has k o => exact perform_has away root call construct code k o
  | call f this args => exact perform_call call construct code hf f this args
  | construct f args => exact perform_construct call construct code hc f args
  | newObject p => exact perform_newObject r R cells call construct code p outside (fun _ => root)
  | newError kind message =>
    simp only [perform, Error.allocate]
    split
    · exact reachFrame_unknown r R cells A _ _
    · rename_i proto found
      have root := errorPrototype_accessible intrinsic found
      apply (reachFrame_alloc _ (by cases message <;> simp [Error.object, Obj.nodes,
        Property.nodes, Val.nodes, root]) outside).bind
      intro a ha
      exact (reachFrame_toW r R cells A _ (safeVal_obj.2 ha)).bind fun _ _ =>
        reachFrame_pure r R cells A _ trivial
  | newIntegerView name backing length target =>
    simp only [perform]
    split
    · rename_i kind _
      apply (reachFrame_fromW r R cells A target).bind
      intro v _
      split
      · exact reachFrame_unknown r R cells A _ _
      · apply (reachFrame_alloc _ (fun node edge => ?_) outside).bind
        · intro a ha
          exact (reachFrame_toW r R cells A _ (safeVal_obj.2 ha)).bind fun _ _ =>
            reachFrame_pure r R cells A _ trivial
        · simp [Obj.nodes] at edge
          subst node
          exact intrinsic _
    · exact reachFrame_unknown r R cells A _ _
  | newFunction part name length ctor =>
    exact
      perform_newFunction r R cells away call construct code part name length ctor outside
        (intrinsic _) root
  | prim p args => exact perform_prim away call construct code hf outside root (intrinsic _) (intrinsic _) intrinsic p args
  | done v
  | throw v => exact reachFrame_unknown r R cells _ _ _
  | unknown why => exact reachFrame_unknown r R cells _ _ _

end CoreJS

end
