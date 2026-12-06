import EsmSplit.CoreJS.ExpressionFrame
import EsmSplit.CoreJS.InvocationFrame
import EsmSplit.CoreJS.IteratorFrame
import EsmSplit.CoreJS.Request.Allocation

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
    exact ⟨rfl, rfl, fun _ _ => rfl, rfl, fun _ h => h⟩
  · intro s hs _
    exact
      ⟨(fun _ h => by cases h), hs.handed, hs.supplied, fun n b hn edge => by
        cases edge with
        | obj ho hm => exact hs.closed _ _ hn (.obj ho hm)
        | cell hc hm => exact hs.closed _ _ hn (.cell hc hm)⟩

private theorem reachFrame_constructEmptyWeakMap {r R cells A} (away : Away r R A)
    (root : A (.obj (collectionProto .weakMap))) (iteratorRoot : A (.obj arrayIteratorProto))
    (objects : ∀ a : Addr, Runs G r a.region → A (.obj a))
    (iterable : Val) (safe : SafeVal A iterable) :
    ReachFrame G r R cells A (SafeVal A) (constructEmptyWeakMap iterable : M W Val) := by
  unfold constructEmptyWeakMap
  refine ReachFrame.bind (P := fun _ => True) ?_ fun _ _ => ?_
  · unfold checkEmptyWeakMapInput
    split
    · exact reachFrame_pure r R cells A _ trivial
    · apply (reachFrame_getObj away root).bind
      intro prototype _
      split
      · exact (reachFrame_readDenseArray away iteratorRoot _ _ _ iterable safe).bind fun _ _ =>
          reachFrame_pure r R cells A _ trivial
      · exact reachFrame_unknown r R cells A _ _
  · refine (reachFrame_alloc _ (by simpa [collectionObject, Obj.nodes] using root) objects).bind ?_
    intro address found
    exact reachFrame_pure r R cells A _ (safeVal_obj.2 found)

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

private theorem safe_arg {A : HeapNode → Prop} {args : List Val} (safe : ∀ x ∈ args, SafeVal A x)
    (i : Nat) : SafeVal A (args.getD i .undef) := by
  rw [List.getD_eq_getElem?_getD]
  cases h : args[i]? with
  | none => exact fun _ hn => by cases hn
  | some x => exact safe x (list_index_mem h)

private theorem reachFrame_readRegExp {r R cells A} (away : Away r R A) (call : Call W)
    (hf : CallFramed G r R cells A call) (root : A (.obj objectProto)) (getter : RegExpGetter)
    (v : Val) (safe : SafeVal A v) :
    ReachFrame G r R cells A (SafeVal A) (readRegExp call getter v) := by
  unfold readRegExp
  apply (reachFrame_requireObj _ v safe).bind
  intro a ha
  have slot (letter : Option Char) :
    ReachFrame G r R cells A (SafeVal A)
      (do
        regexpSlot a (← getObj a).regexp letter : M W Val) := by
    apply (reachFrame_getObj away ha).bind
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
        apply (reachFrame_getProp away call hf.getter root v (.str key) safe).bind
        intro value _
        apply (reachFrame_lift (P := fun _ => True) (toBoolean value W.hostObject) (fun _ _ => trivial)).bind
        intro enabled _
        exact ih.bind fun tail _ => reachFrame_pure r R cells A _ trivial
    exact
      (flags regexpFlagOrder).bind fun text _ =>
        reachFrame_pure r R cells A (P := SafeVal A) (Val.str text) (fun _ hn => by cases hn)

private theorem reachFrame_instanceOf {r R cells A} (away : Away r R A) (call : Call W)
    (hf : CallFramed G r R cells A call) (root : A (.obj objectProto)) (value ctor : Val)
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
        (reachFrame_getProp away call hf.getter root ctor (.str "prototype") hc).bind fun proto h =>
          ?_
      refine (reachFrame_requireObj _ proto h).bind fun target ht => ?_
      refine (reachFrame_getObj away (safeVal_obj.1 hv)).bind fun o ho => ?_
      have safeParent (p : Addr) (hp : p ∈ o.proto) : A (.obj p) := by
        have parent : o.proto = some p := hp
        exact ho _ (by simp [Obj.nodes, parent])
      exact (reachFrame_chainContains away ht o.proto safeParent).bind fun b _ => boolean b
  unfold instanceOf
  refine (reachFrame_requireObj _ ctor hc).bind fun _ _ => ?_
  refine
    (reachFrame_getProp away call hf.getter root ctor (.wellKnownSymbol .hasInstance) hc).bind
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
  · apply reachFrame_modifyObj away a address
    intro object node member
    exact Or.inl (by simpa [Obj.nodes] using member)
  · exact reachFrame_pure r R cells A _ trivial

private theorem reachFrame_forInLevels {r R cells A} (away : Away r R A) (watch : Bool) (n : Nat) (a : Addr)
    (address : A (.obj a)) : ReachFrame G r R cells A (fun _ => True) (forInLevels watch n a : M W _) := by
  induction n generalizing a with
  | zero => exact reachFrame_unknown r R cells A _ _
  | succ n ih =>
    simp only [forInLevels]
    apply (reachFrame_getObj away address).bind
    intro obj safe
    split
    · exact reachFrame_unknown r R cells A _ _
    · apply (reachFrame_startForInWatch away watch a address obj).bind
      intro _ _
      cases parent : obj.proto with
      | none =>
        simp only [M.pure_bind]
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
  apply (reachFrame_getObj away address).bind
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
  apply (reachFrame_lookupProp away ha (.symbol key)).bind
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
        defineOwn table (.symbol key) { value := some value, writable := w };
        pure value : M W Val) :=
    (reachFrame_defineOwn away ha (.symbol key) { value := some value, writable := w }
          ⟨someSafe hv, noneSafe, noneSafe⟩).bind
      fun _ _ => reachFrame_pure r R cells A value hv
  have install :
    ReachFrame G r R cells A (SafeVal A)
      (do
        defineOwn table (.symbol key) { get := some value, set := some setter };
        pure Val.undef : M W Val) :=
    (reachFrame_defineOwn away ha (.symbol key) { get := some value, set := some setter }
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
  simp only [templateArrayObject, Obj.nodes, List.mem_append, List.mem_flatMap, List.mem_map,
    Option.toList_some, List.mem_singleton, Option.toList_none, List.flatMap_nil, List.mem_nil_iff,
    or_false] at hn
  rcases hn with hroot | ⟨p, hmem, hnode⟩
  · obtain ⟨_, rfl, rfl⟩ := hroot
    exact root
  · rcases hmem with (⟨item, hitem, rfl⟩ | rfl) | ⟨v, hv, rfl⟩
    · exact safe item.1 (List.fst_mem_of_mem_zipIdx hitem) node hnode
    · cases hnode
    · exact rawSafe v (Option.mem_toList.mp hv) node hnode

theorem sparseArray_nodes {A : HeapNode → Prop} (root : A (.obj arrayProto)) (holes : List Nat)
    (values : List Val) (safe : ∀ v ∈ values, SafeVal A v) :
    ∀ n ∈ (sparseArrayObject holes values).nodes, A n := by
  intro node hn
  simp only [sparseArrayObject, Obj.nodes, List.mem_append, List.mem_flatMap, List.mem_map,
    List.mem_filter, Option.toList_some, List.mem_singleton, Option.toList_none, List.flatMap_nil,
    List.mem_nil_iff, or_false] at hn
  rcases hn with hroot | ⟨p, hmem, hnode⟩
  · obtain ⟨_, rfl, rfl⟩ := hroot
    exact root
  · rcases hmem with ⟨item, ⟨hitem, _⟩, rfl⟩ | rfl
    · exact safe item.1 (List.fst_mem_of_mem_zipIdx hitem) node hnode
    · cases hnode

private theorem reachFrame_stringSplit {r R cells A} (away : Away r R A) (call : Call W)
    (framed : CallFramed G r R cells A call) (objectRoot : A (.obj objectProto))
    (arrayRoot : A (.obj arrayProto)) (objects : ∀ a : Addr, Runs G r a.region → A (.obj a))
    (receiver separator limit : Val)
    (receiverSafe : SafeVal A receiver) (separatorSafe : SafeVal A separator)
    (limitSafe : SafeVal A limit) :
    ReachFrame G r R cells A (SafeVal A) (stringSplit call receiver separator limit) := by
  cases receiver <;> cases separator <;> simp only [stringSplit] <;>
    try exact reachFrame_unknown r R cells A _ _
  case str.str text delimiter =>
    apply (reachFrame_getProp away call framed.getter objectRoot _ _ separatorSafe).bind
    intro method methodSafe
    split
    · have limitFrame :
        ReachFrame G r R cells A (fun _ => True) (stringSplitLimit limit : M W Nat) := by
        cases limit <;> simp only [stringSplitLimit] <;>
          first
          | exact reachFrame_pure r R cells A _ trivial
          | exact reachFrame_unknown r R cells A _ _
      apply limitFrame.bind
      intro max _
      have partsSafe : ∀ v ∈ ((text.split delimiter).take max).map Val.str, SafeVal A v := by
        intro value mem
        obtain ⟨part, _, rfl⟩ := List.mem_map.1 mem
        simp [SafeVal, Val.nodes]
      exact (reachFrame_alloc _ (sparseArray_nodes arrayRoot [] _ partsSafe) objects).bind fun address found =>
        reachFrame_pure r R cells A _ (safeVal_obj.2 found)
    · apply framed method _ _ methodSafe separatorSafe
      intro value member
      simp only [List.mem_cons, List.not_mem_nil, or_false] at member
      rcases member with rfl | rfl
      · exact receiverSafe
      · exact limitSafe

private theorem reachFrame_constructPrimitiveSet {r R cells A} (away : Away r R A)
    (collectionRoot : ∀ k, A (.obj (collectionProto k))) (iteratorRoot : A (.obj arrayIteratorProto))
    (objects : ∀ a : Addr, Runs G r a.region → A (.obj a))
    (iterable : Val) (safe : SafeVal A iterable) :
    ReachFrame G r R cells A (SafeVal A) (constructPrimitiveSet iterable : M W Val) := by
  unfold constructPrimitiveSet
  refine ReachFrame.bind (P := fun _ => True) ?_ fun entries _ => ?_
  · unfold primitiveSetEntries
    split
    · exact reachFrame_pure r R cells A _ trivial
    · apply (reachFrame_getObj away setRoot).bind
      intro prototype _
      split <;>
        first
        | exact reachFrame_unknown r R cells A _ _
        | exact (reachFrame_readDenseArray away iteratorRoot _ _ _ iterable safe).bind fun _ _ =>
            reachFrame_pure r R cells A _ trivial
  · refine (reachFrame_alloc _ (by simpa [collectionObject, Obj.nodes] using setRoot) objects).bind ?_
    intro address found
    exact reachFrame_pure r R cells A _ (safeVal_obj.2 found)

private theorem reachFrame_readPrimitiveSet {r R cells A} (away : Away r R A)
    (receiver : Val) (safe : SafeVal A receiver) :
    ReachFrame G r R cells A (fun _ => True) (readPrimitiveSet receiver : M W (List Primitive)) := by
  cases receiver <;> simp only [readPrimitiveSet]
  case host =>
    exact reachFrame_unknown r R cells A _ _
  case obj address =>
    apply (reachFrame_getObj away (safeVal_obj.1 safe)).bind
    intro obj _
    split <;>
      first
      | exact reachFrame_pure r R cells A _ trivial
      | exact reachFrame_errorValue (.error .type _) (by simp [SafeVal, Val.nodes])
  all_goals exact reachFrame_errorValue (.error .type _) (by simp [SafeVal, Val.nodes])

private theorem reachFrame_readPrimitiveMapPair {r R cells A} (away : Away r R A)
    (root : A (.obj arrayIteratorProto)) (entry : Val) (safe : SafeVal A entry) :
    ReachFrame G r R cells A (fun _ => True) (readPrimitiveMapPair entry : M W (Primitive × Primitive)) := by
  unfold readPrimitiveMapPair
  apply (reachFrame_readDenseArray away root _ _ _ entry safe).bind
  intro values _
  split <;> first
  | exact reachFrame_pure r R cells A _ trivial
  | exact reachFrame_unknown r R cells A _ _

private theorem reachFrame_constructPrimitiveMap {r R cells A} (away : Away r R A)
    (mapRoot : A (.obj (collectionProto .map))) (iteratorRoot : A (.obj arrayIteratorProto))
    (objects : ∀ a : Addr, Runs G r a.region → A (.obj a))
    (iterable : Val) (safe : SafeVal A iterable) :
    ReachFrame G r R cells A (SafeVal A) (constructPrimitiveMap iterable : M W Val) := by
  unfold constructPrimitiveMap
  refine ReachFrame.bind (P := fun _ => True) ?_ fun entries _ => ?_
  · unfold primitiveMapEntries
    split
    · exact reachFrame_pure r R cells A _ trivial
    · apply (reachFrame_getObj away mapRoot).bind
      intro prototype _
      split
      · exact (reachFrame_readDenseArrayWith away iteratorRoot _ _ _
          (reachFrame_readPrimitiveMapPair away iteratorRoot) iterable safe).bind fun _ _ =>
            reachFrame_pure r R cells A _ trivial
      · exact reachFrame_unknown r R cells A _ _
  · refine (reachFrame_alloc _ (by simpa [collectionObject, Obj.nodes] using mapRoot) objects).bind ?_
    intro address found
    exact reachFrame_pure r R cells A _ (safeVal_obj.2 found)

private theorem reachFrame_readPrimitiveMap {r R cells A} (away : Away r R A)
    (receiver : Val) (safe : SafeVal A receiver) :
    ReachFrame G r R cells A (fun _ => True) (readPrimitiveMap receiver : M W (List (Primitive × Primitive))) := by
  cases receiver <;> simp only [readPrimitiveMap]
  case host =>
    exact reachFrame_unknown r R cells A _ _
  case obj address =>
    apply (reachFrame_getObj away (safeVal_obj.1 safe)).bind
    intro obj _
    split <;>
      first
      | exact reachFrame_pure r R cells A _ trivial
      | exact reachFrame_errorValue (.error .type _) (by simp [SafeVal, Val.nodes])
  all_goals exact reachFrame_errorValue (.error .type _) (by simp [SafeVal, Val.nodes])

theorem reachFrame_prim {r R cells A} (away : Away r R A) (call : Call W)
    (hf : CallFramed G r R cells A call) (objects : ∀ a : Addr, Runs G r a.region → A (.obj a))
    (root : A (.obj objectProto)) (arrayRoot : A (.obj arrayProto))
    (promiseRoot : A (.obj promiseProto)) (collectionRoot : ∀ k, A (.obj (collectionProto k)))
    (iteratorRoot : A (.obj arrayIteratorProto)) (p : Prim) (args : List Val)
    (safe : ∀ x ∈ args, SafeVal A x) : ReachFrame G r R cells A (SafeVal A) (prim call p args) := by
  cases p with
  | valueTypeof => exact reachFrame_unop away .typeof _ (safe_arg safe 0)
  | regExpGet getter => exact reachFrame_readRegExp away call hf root getter _ (safe_arg safe 0)
  | globalTypeof name => exact reachFrame_observeGlobalTypeof r R cells A name
  | globalRef name => exact reachFrame_readHostRef r R cells A (.binding name)
  | importMeta key => exact reachFrame_readHostRef r R cells A (.importMeta key)
  | wellKnownSymbol
    sym =>
    apply (reachFrame_readHostRef r R cells A (.property "Symbol" sym.member)).bind
    intro value _
    split
    · exact
        reachFrame_pure r R cells A (P := SafeVal A) (.wellKnownSymbol sym)
          (by simp [SafeVal, Val.nodes])
    · exact reachFrame_unknown r R cells A _ _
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
    exact reachFrame_instanceOf away call hf root _ _ (safe_arg safe 0) (safe_arg safe 1)
  | privateSlot op =>
    exact reachFrame_privateSlot away call hf op _ _ _ _ (safe_arg safe 0) (safe_arg safe 1)
      (safe_arg safe 2) (safe_arg safe 3)
  | callWithReceiver =>
    exact hf _ _ _ (safe_arg safe 0) (safe_arg safe 1) (fun v h => safe v (List.mem_of_mem_drop h))
  | checkArrayFrom =>
    apply (reachFrame_readHostRef r R cells A (.binding "Array")).bind
    intro receiver _
    split <;> try exact reachFrame_unknown r R cells A _ _
    apply (reachFrame_readHostRef r R cells A (.property "intrinsic.Array" "from")).bind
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
      apply (reachFrame_getObj away (safeVal_obj.1 sv)).bind
      intro o _
      split
      · exact reachFrame_unknown r R cells A _ _
      · apply (reachFrame_lookupProp away (safeVal_obj.1 sv) (.wellKnownSymbol .iterator)).bind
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
  | stringSplit =>
    exact reachFrame_stringSplit away call hf root arrayRoot objects _ _ _
      (safe_arg safe 0) (safe_arg safe 1) (safe_arg safe 2)
  | constructPrimitiveSet =>
    exact reachFrame_constructPrimitiveSet away (collectionRoot .set) iteratorRoot objects _ (safe_arg safe 0)
  | setHas =>
    apply (reachFrame_readPrimitiveSet away _ (safe_arg safe 0)).bind
    intro entries _
    split
    · exact reachFrame_pure r R cells A _ (by simp [SafeVal, Val.nodes])
    · exact reachFrame_unknown r R cells A _ _
  | setSize =>
    exact (reachFrame_readPrimitiveSet away _ (safe_arg safe 0)).bind fun _ _ =>
      reachFrame_pure r R cells A _ (by simp [SafeVal, Val.nodes])
  | constructPrimitiveMap =>
    exact reachFrame_constructPrimitiveMap away (collectionRoot .map) iteratorRoot objects _ (safe_arg safe 0)
  | constructEmptyWeakMap =>
    exact reachFrame_constructEmptyWeakMap away (collectionRoot .weakMap) iteratorRoot objects _ (safe_arg safe 0)
  | mapGet =>
    unfold prim mapGet
    apply (reachFrame_readPrimitiveMap away _ (safe_arg safe 0)).bind
    intro entries _
    split
    · apply reachFrame_pure
      split
      · rename_i key value _
        cases value <;> simp [SafeVal, Primitive.val, Val.nodes]
      · simp [SafeVal, Val.nodes]
    · exact reachFrame_unknown r R cells A _ _
  | dynamicImport target =>
    apply
      (reachFrame_alloc _ (by
        intro node h
        simp [Obj.nodes, PromiseSlot.nodes] at h
        subst node
        exact promiseRoot) objects).bind
    intro a ha
    exact
      (reachFrame_requestImport r R cells A target).bind fun _ _ =>
        reachFrame_pure r R cells A (Val.obj a) (safeVal_obj.2 ha)
  | forInKeys => exact reachFrame_forInKeys away objects _ (safe_arg safe 0)
  | checkForInKeys =>
    exact reachFrame_checkForInKeys away _ _ (safe_arg safe 0) (safe_arg safe 1)
  | log => exact reachFrame_prim_log call args
  | create => exact reachFrame_create call args (safe_arg safe 0) objects
  | getPrototypeOf => exact reachFrame_prim_getPrototypeOf away call args safe
  | getOwnPropertyDescriptor => exact reachFrame_getOwnPropertyDescriptor away objects root _ _ (safe_arg safe 0)
  | setPrototypeOf => exact reachFrame_prim_setPrototypeOf away call args safe
  | defineProperty => exact reachFrame_prim_defineProperty away call hf.getter root args safe

theorem perform_prim {r R cells A} (away : Away r R A) (call : Call W)
    (construct : Val → List Val → M W Val) (code) (hf : CallFramed G r R cells A call)
    (objects : ∀ a : Addr, Runs G r a.region → A (.obj a)) (root : A (.obj objectProto))
    (arrayRoot : A (.obj arrayProto)) (promiseRoot : A (.obj promiseProto))
    (collectionRoot : ∀ k, A (.obj (collectionProto k))) (iteratorRoot : A (.obj arrayIteratorProto))
    (p : Prim) (args : List WVal) :
    ReachFrame G r R cells A (fun _ => True) (perform call construct code cells (.prim p args)) := by
  have regular (op : Prim) :=
    (ReachFrame.mapM args fun a _ => reachFrame_fromW (W := W) (G := G) r R cells A a).bind
      fun values safe =>
      (reachFrame_prim away call hf objects root arrayRoot promiseRoot collectionRoot iteratorRoot op values safe).bind
        fun result hr =>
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
  | keys i => exact perform_bindingOrKeys away call construct code _ rfl
  | writeVar i v
  | initVar i v => exact perform_bindingOrKeys away call construct code _ rfl
  | get o k => exact perform_get away call construct code hf.getter root o k
  | numericArray o =>
    exact (reachFrame_fromW r R cells A o).bind fun v safe =>
      (reachFrame_readNumericArray away (intrinsic _) v safe).bind fun numbers _ =>
        reachFrame_pure r R cells A (P := fun _ => True) (Told.numbers numbers) trivial
  | set o k v => exact perform_set away call construct code hf.setter o k v
  | delete o k => exact perform_delete away call construct code o k
  | has k o => exact perform_has away call construct code k o
  | call f this args => exact perform_call call construct code hf f this args
  | construct f args => exact perform_construct call construct code hc f args
  | newObject p => exact perform_newObject r R cells call construct code p outside (fun _ => root)
  | newFunction part name length ctor =>
    exact
      perform_newFunction r R cells away call construct code part name length ctor outside
        (intrinsic _) root
  | prim p args =>
    exact perform_prim away call construct code hf outside root (intrinsic _) (intrinsic _)
      (fun _ => intrinsic _) (intrinsic _) p args
  | done v
  | throw v => exact reachFrame_unknown r R cells _ _ _
  | unknown why => exact reachFrame_unknown r R cells _ _ _

end CoreJS
