module

public import EsmSplit.CoreJS.Host.HostFrame
import EsmSplit.CoreJS.KeyLookup

@[expose] public section

/-!
# Reachability of property requests

The lookup budget counts every object in the heap. Replacing a protected
region can change that count, even when the receiver cannot reach the region.
A successful search has a first hit along a path of distinct objects, so
the object count of either heap is enough for the same path.
The same path proof bounds the cycle check before changing a prototype.
Property writes preserve the envelope when both the target and inserted
values are accessible. Property deletion only removes existing edges.
-/

namespace CoreJS

variable {W : World}
variable {α : Type}

private inductive PrototypePath (s : State W) (test : Addr → Obj → Option α) (p : α) :
    Addr → List Addr → Prop
  | own {a o} : s.objAt a = some o → test a o = some p → PrototypePath s test p a [a]
  |
  inherited {a o parent rest} :
    s.objAt a = some o →
      test a o = none →
      o.proto = some parent →
      PrototypePath s test p parent rest → PrototypePath s test p a (a :: rest)

private theorem findOnPrototype_path {s : State W} {test : Addr → Obj → Option α} {p} {budget : Nat}
    {a : Addr} (h : findOnPrototype s test budget a = some p) :
    ∃ path, PrototypePath s test p a path ∧ path.length ≤ budget := by
  induction budget generalizing a with
  | zero => simp [findOnPrototype] at h
  | succ n ih =>
    cases ho : s.objAt a with
    | none => simp [findOnPrototype, ho] at h
    | some o =>
      cases hk : test a o with
      | some q =>
        simp only [findOnPrototype, ho, hk, Option.some.injEq] at h
        subst q
        exact ⟨[a], .own ho hk, by simp⟩
      | none =>
        cases hp : o.proto with
        | none => simp [findOnPrototype, ho, hk, hp] at h
        | some
          parent =>
          have ht : findOnPrototype s test n parent = some p := by
            simpa [findOnPrototype, ho, hk, hp] using h
          obtain ⟨rest, ht, hn⟩ := ih ht
          exact ⟨a :: rest, .inherited ho hk hp ht, by simpa using Nat.succ_le_succ hn⟩

private theorem PrototypePath.found {s : State W} {test : Addr → Obj → Option α} {p a path}
    (hp : PrototypePath s test p a path) {budget : Nat} (hbudget : path.length ≤ budget) :
    findOnPrototype s test budget a = some p := by
  induction hp generalizing budget with
  | own ho hk =>
    cases budget with
    | zero => simp at hbudget
    | succ n => simp [findOnPrototype, ho, hk]
  | inherited ho hk hproto _ ih =>
    cases budget with
    | zero => simp at hbudget
    | succ n =>
      simp only [findOnPrototype, ho, hk, hproto, Option.bind_some]
      exact ih (by simpa using hbudget)

private theorem PrototypePath.beforeHit {s : State W} {test : Addr → Obj → Option α} {p a path}
    (hp : PrototypePath s test p a path) {budget : Nat} (hbudget : budget < path.length) :
    findOnPrototype s test budget a = none := by
  induction hp generalizing budget with
  | own ho hk =>
    cases budget with
    | zero => rfl
    | succ n => simp at hbudget
  | inherited ho hk hproto _ ih =>
    cases budget with
    | zero => rfl
    | succ n =>
      simp only [findOnPrototype, ho, hk, hproto, Option.bind_some]
      exact ih (by simpa using hbudget)

private theorem PrototypePath.suffix {s : State W} {test : Addr → Obj → Option α} {p a path}
    (hp : PrototypePath s test p a path) {b : Addr} (hb : b ∈ path) :
    ∃ rest, PrototypePath s test p b rest ∧ rest.length ≤ path.length := by
  induction hp with
  | @own addr o ho hk =>
    simp only [List.mem_singleton] at hb
    subst b
    exact ⟨[addr], .own ho hk, Nat.le_refl _⟩
  | @inherited addr o parent rest ho hk hproto ht
    ih =>
    rcases List.mem_cons.mp hb with rfl | hb
    · exact ⟨b :: rest, .inherited ho hk hproto ht, Nat.le_refl _⟩
    · obtain ⟨suffix, hp, hlen⟩ := ih hb
      exact ⟨suffix, hp, Nat.le_trans hlen (Nat.le_succ _)⟩

private theorem PrototypePath.nodup {s : State W} {test : Addr → Obj → Option α} {p a path}
    (hp : PrototypePath s test p a path) : path.Nodup := by
  induction hp with
  | own => simp
  | @inherited addr o parent rest ho hk hproto ht
    ih =>
    refine List.nodup_cons.mpr ⟨fun h => ?_, ih⟩
    obtain ⟨suffix, hf, hlen⟩ := ht.suffix h
    have never :=
      (PrototypePath.inherited ho hk hproto ht).beforeHit (budget := suffix.length)
        (by simpa using Nat.lt_succ_of_le hlen)
    rw [hf.found (Nat.le_refl _)] at never
    contradiction

private theorem PrototypePath.existsObject {s : State W} {test : Addr → Obj → Option α} {p a path}
    (hp : PrototypePath s test p a path) : ∀ b ∈ path, ∃ o, s.objAt b = some o := by
  induction hp with
  | own ho _ => simpa using (show ∃ o, s.objAt _ = some o from ⟨_, ho⟩)
  | inherited ho _ _ _ ih =>
    intro b hb
    rcases List.mem_cons.mp hb with rfl | hb
    · exact ⟨_, ho⟩
    · exact ih b hb

private def objectAddresses : List (Array Obj) → Nat → List Addr
  | [], _ => []
  | region :: rest, i => (List.range region.size).map (Addr.mk i) ++ objectAddresses rest (i + 1)

private theorem objectAddresses_length (regions : List (Array Obj)) (base acc : Nat) :
    (objectAddresses regions base).length + acc =
      regions.foldl (fun n objects => n + objects.size) acc := by
  induction regions generalizing base acc with
  | nil => simp [objectAddresses]
  | cons region rest
    ih =>
    simp only [objectAddresses, List.length_append, List.length_map, List.length_range,
      List.foldl_cons]
    rw [← ih (base + 1) (acc + region.size)]
    omega

private theorem objectAddresses_mem {regions : List (Array Obj)} (base region index : Nat) {o : Obj}
    (h : regions[region]?.bind (·[index]?) = some o) :
    ⟨base + region, index⟩ ∈ objectAddresses regions base := by
  induction regions generalizing base region with
  | nil => simp at h
  | cons objects rest ih =>
    cases region with
    | zero =>
      simp only [List.getElem?_cons_zero, Option.bind_some] at h
      have hi := (Array.getElem?_eq_some_iff.mp h).1
      apply List.mem_append_left
      simp [List.mem_map, hi]
    | succ r =>
      simp only [List.getElem?_cons_succ] at h
      exact
        List.mem_append_right _ (by simpa [Nat.add_assoc, Nat.add_comm 1 r] using ih (base + 1) r h)

private theorem PrototypePath.withinCount {s : State W} {test : Addr → Obj → Option α} {p a path}
    (hp : PrototypePath s test p a path) : path.length ≤ s.objectCount := by
  have bound :=
    hp.nodup.length_le_of_subset (l₂ := objectAddresses s.heap.toList 0)
      (by
        intro b hb
        obtain ⟨_, h⟩ := hp.existsObject b hb
        unfold State.objAt at h
        simpa using
          objectAddresses_mem (regions := s.heap.toList) 0 b.region b.index (by simpa using h))
  rw [show (objectAddresses s.heap.toList 0).length = s.objectCount by
      simpa [State.objectCount, Array.foldl_toList] using
        objectAddresses_length s.heap.toList 0 0] at bound
  exact bound

private theorem Access.prototype {cells A} {s : State W} (hs : Access cells A s) {a o parent}
    (ha : A (.obj a)) (ho : s.objAt a = some o) (hp : o.proto = some parent) : A (.obj parent) :=
  hs.closed _ _ ha (.obj ho (by simp [Obj.nodes, hp]))

private theorem PrototypePath.transfer {cells A} {s t : State W} (hs : Access cells A s)
    (same : ∀ a, A (.obj a) → s.objAt a = t.objAt a) {test : Addr → Obj → Option α} {p a path}
    (hp : PrototypePath s test p a path) (ha : A (.obj a)) : PrototypePath t test p a path := by
  induction hp with
  | own ho hk => exact .own ((same _ ha).symm.trans ho) hk
  | inherited ho hk hproto _ ih =>
    exact .inherited ((same _ ha).symm.trans ho) hk hproto (ih (hs.prototype ha ho hproto))

theorem ownProperty_nodes {o : Obj} {key p node}
    (found : o.props.lookup key = some p) (edge : node ∈ p.nodes) : node ∈ o.nodes := by
  apply List.mem_append_left
  apply List.mem_append_left
  apply List.mem_append_right
  exact List.mem_flatMap.mpr ⟨(key, p), lookup_mem found, edge⟩

private theorem propertyAt_nodes {s : State W} {o : Obj} {key p node}
    (found : propertyAt s o key = some (.known (some p))) (edge : node ∈ p.nodes) : node ∈ o.nodes := by
  unfold propertyAt at found
  split at found
  · cases found
  · rename_i q _ h
    cases found
    exact ownProperty_nodes h edge
  · split at found
    · rename_i view index _ _
      cases h : view.validIntegerIndex? index with
      | none => simp [h] at found
      | some i =>
        cases element : W.integerElement view i s.world.state with
        | none => simp [h, element] at found
        | some value =>
          simp [h, element] at found
          subst p
          simp [Property.nodes, Val.nodes] at edge
    all_goals cases found

private theorem PrototypePath.propertySafe {cells A} {s : State W} (hs : Access cells A s)
    {key p a path} (hp : PrototypePath s (fun _ o => propertyAt s o key) (.known (some p)) a path)
    (ha : A (.obj a)) : ∀ node ∈ p.nodes, A node := by
  induction hp with
  | own ho hk =>
    intro node hn
    exact hs.closed _ _ ha (.obj ho (propertyAt_nodes hk hn))
  | inherited ho _ hproto _ ih => exact ih (hs.prototype ha ho hproto)

private theorem findOnPrototype_same {cells A} {s t : State W} (hs : Access cells A s)
    (ht : Access cells A t) (same : ∀ a, A (.obj a) → s.objAt a = t.objAt a) {a}
    (test : Addr → Obj → Option α) (ha : A (.obj a)) :
    findOnPrototype s test s.objectCount a = findOnPrototype t test t.objectCount a := by
  cases h : findOnPrototype s test s.objectCount a with
  | some p =>
    obtain ⟨_, path, _⟩ := findOnPrototype_path h
    have target := path.transfer hs same ha
    exact (target.found target.withinCount).symm
  | none =>
    cases h' : findOnPrototype t test t.objectCount a with
    | none => rfl
    | some p =>
      obtain ⟨_, path, _⟩ := findOnPrototype_path h'
      have target := path.transfer ht (fun addr accessible => (same addr accessible).symm) ha
      have present := target.found target.withinCount
      rw [h] at present
      contradiction

private theorem findProp_same {cells A} {s t : State W} (hs : Access cells A s)
    (ht : Access cells A t) (same : ∀ a, A (.obj a) → s.objAt a = t.objAt a) {a key}
    (host : s.world.state = t.world.state)
    (ha : A (.obj a)) : findProp s s.objectCount a key = findProp t t.objectCount a key := by
  unfold findProp
  have observes (o : Obj) : propertyAt s o key = propertyAt t o key := by
    simp only [propertyAt, host]
  have sameTest : (fun (_ : Addr) o => propertyAt s o key) =
      (fun (_ : Addr) o => propertyAt t o key) := by
    funext address o
    exact observes o
  rw [← sameTest]
  rw [findOnPrototype_same hs ht same (fun _ o => propertyAt s o key) ha]

private theorem proxyLookup_same {cells A} {s t : State W} (hs : Access cells A s)
    (ht : Access cells A t) (same : ∀ b, A (.obj b) → s.objAt b = t.objAt b) {a key}
    (host : s.world.state = t.world.state) (ha : A (.obj a)) :
    proxyLookup s a key = proxyLookup t a key := by
  unfold proxyLookup
  have tests : proxyLookupStep s key = proxyLookupStep t key := by
    funext address object
    simp [proxyLookupStep, propertyAt, host]
  rw [← tests, findOnPrototype_same hs ht same _ ha]

private theorem PrototypePath.proxySafe {s : State W} (hs : Access cells A s)
    {a key p path} (hp : PrototypePath s (proxyLookupStep s key) (some p) a path)
    (ha : A (.obj a)) : A (.obj p.target) ∧ A (.obj p.handler) := by
  induction hp with
  | own ho hit =>
    unfold proxyLookupStep at hit
    split at hit
    · rename_i actual found
      have eq : actual = p := by simpa using hit
      subst actual
      exact ProxySlots.safe hs ha ho found
    · simp [Option.map_eq_some_iff] at hit
  | inherited ho _ hproto _ ih => exact ih (hs.prototype ha ho hproto)

theorem reachFrame_proxyLookup {r R cells A} (away : Away r R A) {a : Addr} (ha : A (.obj a))
    (key : PropertyKey) :
    ReachFrame G r R cells A
      (fun result => ∀ p : ProxySlots, result = some p → A (.obj p.target) ∧ A (.obj p.handler))
      (inspectProxyLookup a key : M W (Option ProxySlots)) := by
  unfold inspectProxyLookup
  constructor
  · intro s H C hs _
    have same (b : Addr) (hb : A (.obj b)) : s.objAt b = (s.put r H C).objAt b := by
      have excluded : b.region ≠ r := away.region _ hb
      rw [State.objAt_put, ite_eq_right excluded]
    have eq := proxyLookup_same hs (hs.put away H C) same (key := key) rfl ha
    change Res.ok (proxyLookup (s.put r H C) a key) (s.put r H C) =
      Res.ok (proxyLookup s a key) (s.put r H C)
    rw [← eq]
  · intro s _ _
    exact Preserves.refl r R s
  · intro s hs _
    refine ⟨fun p hp => ?_, hs⟩
    unfold proxyLookup at hp
    cases found : findOnPrototype s (proxyLookupStep s key) s.objectCount a with
    | none => simp [found] at hp
    | some value =>
      have hit : value = some p := by simpa [found] using hp
      subst value
      obtain ⟨_, path, _⟩ := findOnPrototype_path found
      exact path.proxySafe hs ha
  · exact fun _ _ _ roots => roots

/-- Prototype lookup stays within the capability envelope, including when a
replacement changes the total heap size used as the walk's budget. -/
theorem reachFrame_lookupProp {r R cells A} (away : Away r R A) {a : Addr} (ha : A (.obj a))
    (key : PropertyKey) :
    ReachFrame G r R cells A (fun result => ∀ p, result = some p → ∀ node ∈ p.nodes, A node)
      (lookupProp a key : M W (Option Property)) := by
  constructor
  · intro s H C hs _
    have same (b : Addr) (hb : A (.obj b)) : s.objAt b = (s.put r H C).objAt b := by
      have excluded : b.region ≠ r := away.region _ hb
      rw [State.objAt_put, ite_eq_right excluded]
    let t := s.put r H C
    change lookupProp a key t = (lookupProp a key s).put r H C
    unfold lookupProp
    rw [← proxyLookup_same hs (hs.put away H C) same rfl ha]
    rw [← findProp_same hs (hs.put away H C) same rfl ha]
    have host : hostConstructorLookup s a key = hostConstructorLookup t a key := by
      unfold hostConstructorLookup
      have worldEq : s.world.state = t.world.state := rfl
      have sameTest : hostConstructorLookupStep s key = hostConstructorLookupStep t key := by
        funext addr obj
        simp only [hostConstructorLookupStep, propertyAt, worldEq]
      rw [← sameTest, findOnPrototype_same hs (hs.put away H C) same _ ha]
    rw [← host]
    cases proxyLookup s a key <;> cases hostConstructorLookup s a key <;>
      cases findProp s s.objectCount a key <;> rfl
  · intro s _ _
    unfold lookupProp
    cases proxyLookup s a key <;> cases hostConstructorLookup s a key <;>
      cases findProp s s.objectCount a key <;> exact Preserves.refl r R s
  · intro s hs _
    unfold lookupProp
    cases found : proxyLookup s a key
    case some => exact hs
    cases host : hostConstructorLookup s a key
    case true =>
      change Access cells A s
      exact hs
    simp only [Bool.false_eq_true, ite_false]
    unfold findProp
    cases hit : findOnPrototype s (fun _ o => propertyAt s o key) s.objectCount a with
    | none => exact ⟨by simp, hs⟩
    | some hitValue =>
      cases hitValue with
      | missingBacking | unobserved => exact hs
      | known descriptor =>
        refine ⟨fun p hp => ?_, hs⟩
        subst descriptor
        obtain ⟨_, path, _⟩ := findOnPrototype_path hit
        exact path.propertySafe hs ha
  · intro s _ _ roots
    unfold lookupProp
    cases proxyLookup s a key <;> cases hostConstructorLookup s a key <;>
      cases findProp s s.objectCount a key <;> exact roots

theorem reachFrame_throwErr {α : Type} (r R cells A) (P : α → Prop) (kind : ErrorKind)
    (message : String) : ReachFrame G r R cells A P (throwErr kind message : M W α) :=
  ⟨fun _ _ _ _ _ => rfl, fun s _ _ => Preserves.refl r R s, fun _ hs _ =>
    ⟨by simp [SafeVal, Val.nodes], hs⟩, fun _ _ _ roots => roots⟩

theorem reachFrame_toKey (r R cells A) (v : Val) :
    ReachFrame G r R cells A (fun _ => True) (toKey v : M W PropertyKey) :=
  reachFrame_lift _ (fun _ _ => trivial)

theorem reachFrame_defaultProxyTarget {r R cells A} (away : Away r R A)
    {a : Addr} (ha : A (.obj a)) (method : String) :
    ReachFrame G r R cells A (fun b => A (.obj b)) (defaultProxyTarget a method : M W Addr) := by
  unfold defaultProxyTarget
  apply (reachFrame_proxyOf away (.obj a) (safeVal_obj.2 ha)).bind
  intro slot hs
  cases slot with
  | none => exact reachFrame_pure r R cells A a ha
  | some proxy =>
    obtain ⟨target, handler⟩ := hs proxy rfl
    apply (reachFrame_lookupProp away handler (.str method)).bind
    intro _ _
    split <;> first
      | exact reachFrame_pure r R cells A proxy.target target
      | exact reachFrame_unknown r R cells A _ _

theorem reachFrame_hasProp {r R cells A} (away : Away r R A) (root : A (.obj objectProto)) (key base : Val)
    (hb : SafeVal A base) : ReachFrame G r R cells A (SafeVal A) (hasProp key base : M W Val) := by
  cases base <;> simp only [hasProp] <;>
    try
      first
      | exact reachFrame_throwErr r R cells A _ _ _
      | exact reachFrame_unknown r R cells A _ _
  case obj a =>
    exact
      (reachFrame_toKey r R cells A key).bind fun k _ =>
        (reachFrame_lookupProp away (safeVal_obj.1 hb) k).bind fun found _ =>
          reachFrame_pure r R cells A (P := SafeVal A) (Val.bool found.isSome)
            (by simp [SafeVal, Val.nodes])
  case host name =>
    apply (reachFrame_toKey r R cells A key).bind
    intro k _
    cases k with
    | str text => exact reachFrame_observeHostIn r R cells A name text
    | _ => exact reachFrame_hasHostSymbol away root name _

theorem reachFrame_checkOwnDataMethod {r R cells A} (away : Away r R A)
    {proto : Addr} (root : A (.obj proto)) (key : PropertyKey) (expected : Addr) (why : String) :
    ReachFrame G r R cells A (fun _ => True) (checkOwnDataMethod proto key expected why : M W Unit) := by
  unfold checkOwnDataMethod
  apply (reachFrame_getNonProxyObj away root).bind
  intro obj _
  split
  · split <;> first | exact reachFrame_pure r R cells A _ trivial | exact reachFrame_unknown r R cells A _ _
  · exact reachFrame_unknown r R cells A _ _

theorem reachFrame_checkArrayIteratorNext {r R cells A} (away : Away r R A)
    (root : A (.obj arrayIteratorProto)) :
    ReachFrame G r R cells A (fun _ => True) (checkArrayIteratorNext : M W Unit) := by
  exact reachFrame_checkOwnDataMethod away root _ _ _

theorem reachFrame_readDenseArrayWith_result {r R cells A α} (away : Away r R A) {P : α → Prop}
    (root : A (.obj arrayIteratorProto)) (read : Val → M W α) (bound : Nat) (why : String)
    (framed : ∀ item, SafeVal A item → ReachFrame G r R cells A P (read item))
    (v : Val) (safe : SafeVal A v) :
    ReachFrame G r R cells A (fun values => ∀ value ∈ values, P value) (readDenseArrayWith read bound why v) := by
  cases v <;> simp only [readDenseArrayWith] <;>
    try exact reachFrame_unknown r R cells A _ _
  case obj address =>
    have ha := safeVal_obj.1 safe
    apply (reachFrame_lookupProp away ha (.symbol (.wellKnown .iterator))).bind
    intro iterator _
    split
    · apply (reachFrame_checkArrayIteratorNext away root).bind
      intro _ _
      apply (reachFrame_getNonProxyObj away ha).bind
      intro obj ownSafe
      apply (reachFrame_lift (P := fun _ => True) _ (fun _ _ => trivial)).bind
      intro indices _
      apply ReachFrame.mapM
      intro index _
      cases found : obj.props.lookup (.str (toString index)) with
      | none =>
        apply (reachFrame_lookupProp away ha (.str (toString index))).bind
        intro inherited _
        cases inherited with
        | none => exact framed .undef (by simp [SafeVal, Val.nodes])
        | some _ => exact reachFrame_unknown r R cells A _ _
      | some property =>
        cases property with
        | data value writable enumerable configurable =>
          apply framed
          intro node edge
          exact ownSafe node (ownProperty_nodes found (by simpa [Property.nodes] using edge))
        | accessor | named | unobserved => exact reachFrame_unknown r R cells A _ _
    · exact reachFrame_unknown r R cells A _ _

theorem reachFrame_readDenseArrayWith {r R cells A α} (away : Away r R A)
    (root : A (.obj arrayIteratorProto)) (read : Val → M W α) (bound : Nat) (why : String)
    (framed : ∀ item, SafeVal A item → ReachFrame G r R cells A (fun _ => True) (read item))
    (v : Val) (safe : SafeVal A v) :
    ReachFrame G r R cells A (fun _ => True) (readDenseArrayWith read bound why v) := by
  simpa only [implies_true, forall_const] using
    reachFrame_readDenseArrayWith_result away root read bound why framed v safe

theorem reachFrame_readDenseArray {r R cells A α} (away : Away r R A)
    (root : A (.obj arrayIteratorProto)) (convert : Val → Option α) (bound : Nat)
    (why : String) (v : Val) (safe : SafeVal A v) :
    ReachFrame G r R cells A (fun _ => True) (readDenseArray convert bound why v : M W (List α)) := by
  unfold readDenseArray
  apply reachFrame_readDenseArrayWith away root _ bound why _ v safe
  intro item _
  split
  · exact reachFrame_pure r R cells A _ trivial
  · exact reachFrame_unknown r R cells A _ _

/-- Test an inherited or own property without exposing the protected region. -/
theorem perform_has {r R cells A} (away : Away r R A) (root : A (.obj objectProto)) (call : Call W)
    (construct : Val → List Val → M W Val) (code : Nat) (key base : WVal) :
    ReachFrame G r R cells A (fun _ => True) (perform call construct code cells (.has key base)) :=
  (reachFrame_fromW r R cells A key).bind fun k _ =>
    (reachFrame_fromW r R cells A base).bind fun o ho =>
      (reachFrame_hasProp away root k o ho).bind fun result safe =>
        (reachFrame_toW r R cells A result safe).bind fun w _ =>
          reachFrame_pure r R cells A (Told.value w) trivial

/-- A property read either returns a reachable data value or invokes a reachable getter. -/
private theorem reachFrame_getOrdinaryFrom {r R cells A} (away : Away r R A) (call : Call W)
    (framed :
      ∀ f base, SafeVal A f → SafeVal A base → ReachFrame G r R cells A (SafeVal A) (call f base []))
    {a} (ha : A (.obj a)) (base : Val) (hb : SafeVal A base) (key : PropertyKey) :
    ReachFrame G r R cells A (SafeVal A) (getOrdinaryFromWith (fun x => x) call a base key) := by
  unfold getOrdinaryFromWith
  apply (reachFrame_lookupProp away ha key).bind
  intro result safe
  cases result with
  | none =>
    exact reachFrame_pure r R cells A (P := SafeVal A) Val.undef (by simp [SafeVal, Val.nodes])
  | some prop =>
    have hp := safe prop rfl
    cases prop with
    | data v => exact reachFrame_pure r R cells A v hp
    | accessor getter
      setter =>
      have hg : SafeVal A getter := fun node hn => hp node (List.mem_append_left _ hn)
      cases getter
      case undef =>
        exact reachFrame_pure r R cells A (P := SafeVal A) Val.undef (by simp [SafeVal, Val.nodes])
      all_goals exact framed _ _ hg hb
    | named key => exact reachFrame_displayName key
    | unobserved => exact reachFrame_unknown r R cells A _ _

theorem reachFrame_readOwnProperty {r R cells A} (away : Away r R A)
    {addr : Addr} (ha : A (.obj addr)) (k : PropertyKey) :
    ReachFrame G r R cells A (fun result : Option Property =>
      ∀ p, result = some p → ∀ n ∈ p.nodes, A n) (readOwnProperty addr k : M W (Option Property)) := by
  unfold readOwnProperty
  apply (reachFrame_getNonProxyObj away ha).bind
  intro o safeObj
  constructor
  · intro s H C _ _
    rw [show propertyAt (s.put r H C) o k = propertyAt s o k from rfl]
    cases propertyAt s o k with
    | none => rfl
    | some result => cases result <;> rfl
  · intro s _ _
    cases propertyAt s o k with
    | none => exact Preserves.refl r R s
    | some result => cases result <;> exact Preserves.refl r R s
  · intro s hs _
    cases h : propertyAt s o k with
    | none => exact ⟨by simp, hs⟩
    | some hit =>
      cases hit with
      | missingBacking | unobserved => exact hs
      | known descriptor =>
        refine ⟨fun p found n edge => ?_, hs⟩
        subst descriptor
        exact safeObj n (propertyAt_nodes h edge)
  · intro s _ _ roots
    cases propertyAt s o k with
    | none => exact roots
    | some result => cases result <;> exact roots

theorem reachFrame_getOwnProperty {r R cells A} (away : Away r R A)
    {addr : Addr} (ha : A (.obj addr)) (k : PropertyKey) :
    ReachFrame G r R cells A (fun result : Option Property =>
      ∀ p, result = some p → ∀ n ∈ p.nodes, A n) (getOwnProperty addr k : M W (Option Property)) := by
  unfold getOwnProperty
  exact (reachFrame_defaultProxyTarget away ha "getOwnPropertyDescriptor").bind fun _ target =>
    reachFrame_readOwnProperty away target k

private theorem reachFrame_descriptorDisplay {r R cells A} (p : Property) :
    ReachFrame G r R cells A (SafeVal A) (p.descriptorDisplay : M W Val) := by
  cases p <;> first
  | exact reachFrame_displayName _
  | exact reachFrame_pure r R cells A Val.undef (by simp [SafeVal, Val.nodes])

private theorem reachFrame_proxyCheckGet {r R cells A} (away : Away r R A)
    {target : Addr} (ht : A (.obj target)) (key : PropertyKey) (result : Val)
    (safe : SafeVal A result) :
    ReachFrame G r R cells A (SafeVal A) (proxyCheckGet target key result : M W Val) := by
  unfold proxyCheckGet
  apply (reachFrame_readOwnProperty away ht key).bind
  intro found _
  cases found with
  | none => exact reachFrame_pure r R cells A result safe
  | some desc =>
    apply (reachFrame_descriptorDisplay desc).bind
    intro shown _
    apply (reachFrame_lift (P := fun _ => True) _ (by simp)).bind
    intro value _
    split
    · exact reachFrame_pure r R cells A result safe
    · exact reachFrame_typeError _

private theorem reachFrame_getFromWithFuel {r R cells A} (away : Away r R A) (call : Call W)
    (framed : ∀ fn this args, SafeVal A fn → SafeVal A this → (∀ v ∈ args, SafeVal A v) →
      ReachFrame G r R cells A (SafeVal A) (call fn this args))
    (depth : Nat) {a} (ha : A (.obj a)) (base : Val) (hb : SafeVal A base) (key : PropertyKey) :
    ReachFrame G r R cells A (SafeVal A) (getFromWithFuel (fun x => x) call depth a base key) := by
  induction depth generalizing a base key with
  | zero =>
    unfold getFromWithFuel
    apply (reachFrame_proxyLookup away ha key).bind
    intro found safe
    cases found with
    | none => exact reachFrame_getOrdinaryFrom away call (fun f b hf h => framed f b [] hf h (by simp)) ha base hb key
    | some _ => exact reachFrame_unknown r R cells A _ _
  | succ depth ih =>
    unfold getFromWithFuel getFromStep
    apply (reachFrame_proxyLookup away ha key).bind
    intro found safe
    cases found with
    | none => exact reachFrame_getOrdinaryFrom away call (fun f b hf h => framed f b [] hf h (by simp)) ha base hb key
    | some proxy =>
      obtain ⟨target, handler⟩ := safe proxy rfl
      apply (ih (a := proxy.handler) handler (.obj proxy.handler) (safeVal_obj.2 handler) (.str "get")).bind
      intro trap ht
      have forward := ih (a := proxy.target) target base hb key
      have keySafe : SafeVal A key.val := by cases key <;> simp [PropertyKey.val, SafeVal, Val.nodes]
      have argsSafe : ∀ v ∈ [.obj proxy.target, key.val, base], SafeVal A v := by
        intro value mem
        simp at mem
        rcases mem with eq | eq | eq
        · rw [eq]; exact safeVal_obj.2 target
        · rw [eq]; exact keySafe
        · rw [eq]; exact hb
      have invoke := framed trap (.obj proxy.handler) [.obj proxy.target, key.val, base] ht
        (safeVal_obj.2 handler) argsSafe
      have check (result : Val) (h : SafeVal A result) :
          ReachFrame G r R cells A (SafeVal A)
            (proxyCheckGetWith (fun x => x) (getFromWithFuel (fun x => x) call depth)
              proxy.target key result) := by
        unfold proxyCheckGetWith
        apply (reachFrame_proxyOf away (.obj proxy.target) (safeVal_obj.2 target)).bind
        intro slot hs
        cases slot with
        | none => exact reachFrame_proxyCheckGet away target key result h
        | some inner =>
          obtain ⟨underlying, owner⟩ := hs inner rfl
          apply (ih (a := inner.handler) owner (.obj inner.handler) (safeVal_obj.2 owner)
            (.str "getOwnPropertyDescriptor")).bind
          intro method _
          cases method <;> first
            | exact reachFrame_proxyCheckGet away underlying key result h
            | exact reachFrame_unknown r R cells A _ _
      have trapped := invoke.bind check
      cases trap <;> first | exact forward | exact trapped

theorem reachFrame_getFrom {r R cells A} (away : Away r R A) (call : Call W)
    (framed : ∀ fn this args, SafeVal A fn → SafeVal A this → (∀ v ∈ args, SafeVal A v) →
      ReachFrame G r R cells A (SafeVal A) (call fn this args))
    {a} (ha : A (.obj a)) (base : Val) (hb : SafeVal A base) (key : PropertyKey) :
    ReachFrame G r R cells A (SafeVal A) (getFrom call a base key) := by
  exact reachFrame_getFromWithFuel away call framed proxyGetDispatchLimit ha base hb key

theorem reachFrame_reflectedGetWith {r R cells A} (away : Away r R A) (call : Call W)
    (errors : NativeErrorsFramed W G r R cells A)
    (framed : ∀ fn this args, SafeVal A fn → SafeVal A this → (∀ value ∈ args, SafeVal A value) →
      ReachFrame G r R cells A (SafeVal A) (call fn this args)) (args : List Val)
    (safe : ∀ value ∈ args, SafeVal A value) :
    ReachFrame G r R cells A (SafeVal A) (reflectedGetWith (fun run => run) call args) := by
  cases args with
  | nil =>
    change ReachFrame G r R cells A (SafeVal A) (Error.raiseTypeUnobserved "Reflect.get target must be an object")
    exact errors .type (.unobserved _)
  | cons target rest =>
    cases target with
    | obj a =>
      let receiver := rest[1]?.getD (.obj a)
      have targetSafe : SafeVal A (.obj a) := safe _ (by simp)
      have receiverSafe : SafeVal A receiver := by
        cases rest with
        | nil => simpa [receiver] using targetSafe
        | cons _ tail =>
          cases tail with
          | nil => simpa [receiver] using targetSafe
          | cons explicit _ => exact safe explicit (by simp)
      change ReachFrame G r R cells A (SafeVal A)
        (do
          let key ← toKey (rest[0]?.getD .undef)
          let receiver := rest[1]?.getD (.obj a)
          getFromWith (fun run => run) call a receiver key)
      exact (reachFrame_toKey r R cells A (rest[0]?.getD .undef)).bind fun key _ =>
        reachFrame_getFrom away call framed (safeVal_obj.1 targetSafe) receiver receiverSafe key
    | host name =>
      change ReachFrame G r R cells A (SafeVal A) (unknown s!"Reflect.get reaches opaque host object {name}")
      exact reachFrame_unknown r R cells A (SafeVal A) _
    | error _ _ =>
      change ReachFrame G r R cells A (SafeVal A) (unknown "Reflect.get reaches an engine error")
      exact reachFrame_unknown r R cells A (SafeVal A) _
    | _ =>
      change ReachFrame G r R cells A (SafeVal A) (Error.raiseTypeUnobserved "Reflect.get target must be an object")
      exact errors .type (.unobserved _)

private theorem reachFrame_protoProp {r R cells A} (away : Away r R A) (call : Call W)
    (framed :
      ∀ f base args, SafeVal A f → SafeVal A base → (∀ v ∈ args, SafeVal A v) →
        ReachFrame G r R cells A (SafeVal A) (call f base args))
    (root : A (.obj objectProto)) (owner : String) (names : List String) (base : Val)
    (hb : SafeVal A base) (key : PropertyKey) :
    ReachFrame G r R cells A (SafeVal A) (protoProp call owner names base key) := by
  rcases key with _ | (_ | _ | _) <;> simp only [protoProp, protoPropWith] <;> try split
  all_goals
    first
    | exact reachFrame_pure r R cells A _ (by simp [SafeVal, Val.nodes])
    | exact reachFrame_getFrom away call framed root base hb _
    | exact reachFrame_unknown r R cells A _ _

private theorem reachFrame_symbolMember {r R cells A} (key : String) :
    ReachFrame G r R cells A (SafeVal A) (symbolMember key : M W Val) := by
  unfold symbolMember
  split
  · split
    · exact reachFrame_pure r R cells A _ (by simp [SafeVal, Val.nodes])
    · apply (reachFrame_readHostRef r R cells A (.property IntrinsicName.symbol key)).bind
      intro value _
      split
      · exact reachFrame_pure r R cells A _ (by simp [SafeVal, Val.nodes])
      · exact reachFrame_unknown r R cells A _ _
  · split
    · exact reachFrame_pure r R cells A _ (by simp [SafeVal, Val.nodes])
    · exact reachFrame_unknown r R cells A _ _

private theorem reachFrame_inheritedFunctionMethodIntact {r R cells A} (away : Away r R A)
    (root : A (.obj functionProto)) (key : String) (expected : Val) :
    ReachFrame G r R cells A (fun _ => True) (inheritedFunctionMethodIntact key expected : M W Bool) := by
  unfold inheritedFunctionMethodIntact
  exact (reachFrame_getNonProxyObj away root).bind fun _ _ => reachFrame_pure r R cells A _ trivial

private theorem reachFrame_readInheritedHostMethod {r R cells A} (away : Away r R A)
    (intrinsic : ∀ i, A (.obj ⟨0, i⟩)) (owner key : String) (expected : Val) :
    ReachFrame G r R cells A (SafeVal A) (readInheritedHostMethod owner key expected : M W Val) := by
  unfold readInheritedHostMethod
  apply (reachFrame_readObservedRef intrinsic (.property owner key)).bind
  intro value safe
  split
  · apply (reachFrame_inheritedFunctionMethodIntact away (intrinsic _) key expected).bind
    intro intact _
    split
    · exact reachFrame_pure r R cells A value safe
    · exact reachFrame_unknown r R cells A _ _
  · exact reachFrame_pure r R cells A value safe

private theorem reachFrame_readIntrinsicPrototype {r R cells A} (constructor owner handle : String)
    (prototype : Addr) (root : A (.obj prototype)) :
    ReachFrame G r R cells A (SafeVal A) (readIntrinsicPrototype constructor owner handle prototype : M W Val) := by
  unfold readIntrinsicPrototype
  apply (reachFrame_readHostRef r R cells A _).bind
  intro value _
  split
  · exact reachFrame_pure r R cells A _ (safeVal_obj.2 root)
  · exact reachFrame_unknown r R cells A _ _

private theorem reachFrame_hostMember {r R cells A} (away : Away r R A) (root : A (.obj objectProto)) (arrayRoot : A (.obj arrayProto))
    (intrinsic : ∀ i, A (.obj ⟨0, i⟩)) (name key : String) :
    ReachFrame G r R cells A (SafeVal A) (hostMember name key : M W Val) := by
  unfold hostMember
  split
  · exact reachFrame_readObservedRef intrinsic (.property name key)
  · split
    · exact reachFrame_symbolMember key
    · split
      · rename_i value _
        cases value <;> exact reachFrame_pure r R cells A _ (by simp [HostValue.val, SafeVal, Val.nodes])
      · split
        · exact reachFrame_readIntrinsicPrototype "Object" IntrinsicName.object Object.prototypeHandle objectProto root
        · split
          · exact reachFrame_readIntrinsicPrototype "Array" IntrinsicName.array Array.prototypeHandle arrayProto arrayRoot
          · split
            · exact reachFrame_readIntrinsicPrototype "Function" IntrinsicName.function Function.prototypeHandle functionProto (intrinsic _)
            · split
              · exact reachFrame_readIntrinsicPrototype "Error" Error.identity Error.prototypeHandle errorProto (intrinsic _)
              · split
                · exact reachFrame_readIntrinsicPrototype "DOMException" DOMException.identity
                    DOMException.prototypeHandle domExceptionHostProto (intrinsic _)
                · split
                  · exact reachFrame_readInheritedHostMethod away intrinsic name key _
                  · split
                    · exact reachFrame_pure r R cells A _ (safeVal_obj.2 (intrinsic _))
                    · split
                      · exact reachFrame_pure r R cells A _ (safeVal_obj.2 (intrinsic _))
                      · exact reachFrame_readObservedRef intrinsic (.property name key)

private theorem reachFrame_functionTagAbsent {r R cells A} (outside : 0 ≠ r) (name : String) :
    ReachFrame G r R cells A (fun _ : Bool => True) (functionTagAbsent name : M W Bool) := by
  unfold functionTagAbsent
  constructor
  · intro s H C _ _
    simp only [functionTag?_put outside]
    rfl
  · intro s _ _
    exact Preserves.refl r R s
  · intro s hs _
    exact ⟨trivial, hs⟩
  · exact fun _ _ _ roots => roots

private theorem stringOwn_safe {A s key v} (h : stringOwn s key = some (.ok v)) : SafeVal A v := by
  cases key with
  | symbol _ => cases h
  | str key =>
    simp only [stringOwn] at h
    split at h
    · cases h
      simp [SafeVal, Val.nodes]
    · simp only [bind, Option.bind, pure] at h
      split at h
      · cases h
      · dsimp only at h
        split at h
        · cases h
        · cases h
          simp [SafeVal, Val.nodes]

theorem reachFrame_getProp {r R cells A} (away : Away r R A) (call : Call W)
    (framed :
      ∀ f base args, SafeVal A f → SafeVal A base → (∀ v ∈ args, SafeVal A v) →
        ReachFrame G r R cells A (SafeVal A) (call f base args))
    (root : A (.obj objectProto)) (arrayRoot : A (.obj arrayProto)) (intrinsic : ∀ i, A (.obj ⟨0, i⟩))
    (base key : Val) (hb : SafeVal A base) :
    ReachFrame G r R cells A (SafeVal A) (getProp call base key) := by
  cases base <;> simp only [getProp, getPropWith] <;>
    try
      first
      | exact reachFrame_throwErr r R cells A _ _ _
      | exact reachFrame_unknown r R cells A _ _
  case obj a =>
    exact
      (reachFrame_toKey r R cells A key).bind fun k _ =>
        reachFrame_getFrom away call framed (safeVal_obj.1 hb) _ hb k
  case str s =>
    apply (reachFrame_toKey r R cells A key).bind
    intro k _
    cases h : stringOwn s k with
    | none =>
      apply (reachFrame_getFrom away call framed (a := SpecRealm.stringPrototype) (intrinsic _) _ hb k).bind
      intro value safe
      split
      · exact reachFrame_unknown r R cells A _ _
      · exact reachFrame_pure r R cells A value safe
    | some value => exact reachFrame_lift value (fun v hv => stringOwn_safe (hv ▸ h))
  case num =>
    exact
      (reachFrame_toKey r R cells A key).bind fun k _ =>
        reachFrame_protoProp away call framed root _ _ _ hb k
  case bool =>
    exact
      (reachFrame_toKey r R cells A key).bind fun k _ =>
        reachFrame_protoProp away call framed root _ _ _ hb k
  case host name =>
    apply (reachFrame_toKey r R cells A key).bind
    intro k _
    cases k with
    | str k => exact reachFrame_hostMember away root arrayRoot intrinsic name k
    | symbol sym =>
      cases htag : sym == .wellKnown .toStringTag with
      | false =>
        simp [htag]
        exact reachFrame_unknown r R cells A _ _
      | true =>
        have symEq : sym = .wellKnown .toStringTag := beq_iff_eq.mp htag
        subst sym
        cases hname : name == CollectionKind.weakMap.identity with
        | false =>
          simp
          exact reachFrame_unknown r R cells A _ _
        | true =>
          simp
          have outside : 0 ≠ r := away.region (.obj objectProto) root
          apply (reachFrame_functionTagAbsent outside name).bind
          intro absent _
          cases absent with
          | false => exact reachFrame_unknown r R cells A _ _
          | true => exact reachFrame_getFrom away call framed (intrinsic _) _ hb (.symbol (.wellKnown .toStringTag))

/-- Reading a property preserves reachability when calls to retrieved getters do. -/
theorem perform_get {r R cells A} (away : Away r R A) (call : Call W)
    (construct : Val → List Val → M W Val) (code : Nat)
    (framed :
      ∀ f base args, SafeVal A f → SafeVal A base → (∀ v ∈ args, SafeVal A v) →
        ReachFrame G r R cells A (SafeVal A) (call f base args))
    (root : A (.obj objectProto)) (arrayRoot : A (.obj arrayProto))
    (intrinsic : ∀ i, A (.obj ⟨0, i⟩)) (base key : WVal) :
    ReachFrame G r R cells A (fun _ => True) (perform call construct code cells (.get base key)) :=
  (reachFrame_fromW r R cells A base).bind fun o ho =>
    (reachFrame_fromW r R cells A key).bind fun k _ =>
      (reachFrame_getProp away call framed root arrayRoot intrinsic o k ho).bind fun result safe =>
        (reachFrame_toW r R cells A result safe).bind fun w _ =>
          reachFrame_pure r R cells A (Told.value w) trivial

private theorem deleteProps_keeps_edges (o : Obj) (key : PropertyKey) :
    ∀ node ∈ ({ o with props := o.props.filter (·.1 != key) }).nodes, node ∈ o.nodes := by
  intro node hn
  simp only [Obj.nodes, List.mem_append] at hn ⊢
  rcases hn with ((h | h) | h) | h
  · exact Or.inl (Or.inl (Or.inl h))
  · obtain ⟨p, hp, hnode⟩ := List.mem_flatMap.mp h
    exact Or.inl (Or.inl (Or.inr (List.mem_flatMap.mpr ⟨p, (List.mem_filter.mp hp).1, hnode⟩)))
  · exact Or.inl (Or.inr h)
  · exact Or.inr h

theorem reachFrame_deleteProp {r R cells A} (away : Away r R A) (base key : Val)
    (hb : SafeVal A base) : ReachFrame G r R cells A (SafeVal A) (deleteProp base key : M W Val) := by
  cases base <;> simp only [deleteProp] <;>
    try
      first
      | exact reachFrame_throwErr r R cells A _ _ _
      | exact reachFrame_unknown r R cells A _ _
  case obj a =>
    have ha := safeVal_obj.1 hb
    apply (reachFrame_toKey r R cells A key).bind
    intro k _
    apply (reachFrame_getNonProxyObj away ha).bind
    intro o _
    have ok : ReachFrame G r R cells A (SafeVal A) (pure (Val.bool true) : M W Val) :=
      reachFrame_pure r R cells A _ (by simp [SafeVal, Val.nodes])
    split
    · exact reachFrame_unknown r R cells A _ _
    · split
      · exact ok
      · exact reachFrame_unknown r R cells A _ _
      · split
        · exact
            (reachFrame_writeObj away a ha _
                  (fun o n h => Or.inl (deleteProps_keeps_edges o k n h))).bind
              (fun _ _ => ok)
        · exact reachFrame_throwErr r R cells A _ _ _
  case str =>
    apply (reachFrame_toKey r R cells A key).bind
    intro k _
    split
    · exact reachFrame_throwErr r R cells A _ _ _
    · exact reachFrame_pure r R cells A _ (by simp [SafeVal, Val.nodes])

/-- Deleting an own property removes edges from the reachable object. -/
theorem perform_delete {r R cells A} (away : Away r R A) (call : Call W)
    (construct : Val → List Val → M W Val) (code : Nat) (base key : WVal) :
    ReachFrame G r R cells A (fun _ => True) (perform call construct code cells (.delete base key)) :=
  (reachFrame_fromW r R cells A base).bind fun o ho =>
    (reachFrame_fromW r R cells A key).bind fun k _ =>
      (reachFrame_deleteProp away o k ho).bind fun result safe =>
        (reachFrame_toW r R cells A result safe).bind fun w _ =>
          reachFrame_pure r R cells A (Told.value w) trivial

def SafeDesc (A : HeapNode → Prop) (d : Desc) : Prop :=
  (∀ v, v ∈ d.value → SafeVal A v) ∧ (∀ v, v ∈ d.get → SafeVal A v) ∧ (∀ v, v ∈ d.set → SafeVal A v)

private theorem safe_default {A : HeapNode → Prop} {v : Option Val} {fallback : Val}
    (hv : ∀ x, x ∈ v → SafeVal A x) (hf : SafeVal A fallback) : SafeVal A (v.getD fallback) := by
  cases v with
  | none => exact hf
  | some x => exact hv x rfl

private theorem applyDesc_nodes {A : HeapNode → Prop} (d : Desc) (hd : SafeDesc A d)
    {old : Option Property} (ho : ∀ p, p ∈ old → ∀ n ∈ p.nodes, A n) {p : Property}
    (h : applyDesc old d = .ok (some p)) : ∀ n ∈ p.nodes, A n := by
  have undef : SafeVal A .undef := fun _ hn => by cases hn
  have data (v : Val) (w e c : Bool) (hv : SafeVal A v) :
    ∀ n ∈ (Property.data (d.value.getD v) w e c).nodes, A n := safe_default hd.1 hv
  have accessor (g setter : Val) (e c : Bool) (hg : SafeVal A g) (hs : SafeVal A setter) :
    ∀ n ∈ (Property.accessor (d.get.getD g) (d.set.getD setter) e c).nodes, A n := by
    intro n hn
    rcases List.mem_append.mp hn with h | h
    · exact safe_default hd.2.1 hg _ h
    · exact safe_default hd.2.2 hs _ h
  cases old with
  | none =>
    simp only [applyDesc, pure, Except.pure] at h
    split at h
    · cases h; exact accessor .undef .undef _ _ undef undef
    · cases h; exact data .undef _ _ _ undef
  | some old =>
    have oldNodes := ho old rfl
    cases old with
    | unobserved => cases h
    | data v w e c =>
      have vv : SafeVal A v := oldNodes
      simp [applyDesc, bind, Except.bind, pure, Except.pure] at h
      repeat' (split at h)
      all_goals
        cases h <;>
          first
          | exact data _ _ _ _ vv
          | exact accessor .undef .undef _ _ undef undef
    | accessor g setter e
      c =>
      have gg : SafeVal A g := fun n hn => oldNodes n (List.mem_append_left _ hn)
      have ss : SafeVal A setter := fun n hn => oldNodes n (List.mem_append_right _ hn)
      simp [applyDesc, bind, Except.bind, pure, Except.pure] at h
      repeat' (split at h)
      all_goals
        cases h <;>
          first
          | exact data .undef _ _ _ undef
          | exact accessor _ _ _ _ gg ss
    | named key w e c =>
      simp [applyDesc, pure, Except.pure] at h
      repeat' (split at h)
      all_goals
        cases h <;>
          first
          | exact accessor .undef .undef _ _ undef undef
          | exact fun n hn => hd.1 _ (by assumption) n hn
          | exact fun n hn => by cases hn

private theorem setOwn_nodes (o : Obj) (k : PropertyKey) (p : Property) :
    ∀ node ∈ ({ o with props := setOwn o.props k p }).nodes, node ∈ o.nodes ∨ node ∈ p.nodes := by
  intro node h
  simp only [Obj.nodes, List.mem_append] at h ⊢
  rcases h with ((h | h) | h) | h
  · exact Or.inl (Or.inl (Or.inl (Or.inl h)))
  · obtain ⟨entry, member, edge⟩ := List.mem_flatMap.mp h
    unfold setOwn at member
    split at member
    · obtain ⟨old, hOld, rfl⟩ := List.mem_map.mp member
      rcases old with ⟨oldKey, oldProperty⟩
      by_cases same : (oldKey == k) = true
      · simp only [same, ↓reduceIte] at edge
        exact Or.inr edge
      · simp only [same] at edge
        exact
          Or.inl
            (Or.inl (Or.inl (Or.inr (List.mem_flatMap.mpr ⟨(oldKey, oldProperty), hOld, edge⟩))))
    · rcases List.mem_append.mp member with hOld | hNew
      · exact Or.inl (Or.inl (Or.inl (Or.inr (List.mem_flatMap.mpr ⟨entry, hOld, edge⟩))))
      · simp only [List.mem_singleton] at hNew
        subst entry
        exact Or.inr edge
  · exact Or.inl (Or.inl (Or.inr h))
  · exact Or.inl (Or.inr h)

private theorem defineOwnProps_nodes (growth : Option Nat) (o : Obj) (k : PropertyKey)
    (p : Property) :
    ∀ node ∈ ({ o with props := defineOwnProps growth o k p }).nodes,
      node ∈ o.nodes ∨ node ∈ p.nodes := by
  intro node edge
  cases growth with
  | none => exact setOwn_nodes o k p node edge
  | some
    len =>
    rcases
      setOwn_nodes { o with props := setOwn o.props k p } (.str "length")
        (.data (.num (Float.ofNat len)) true false false) node edge with
      old | impossible
    · exact setOwn_nodes o k p node old
    · simp [Property.nodes, Val.nodes] at impossible

private theorem reachFrame_applyDesc {r R cells A} (old : Option Property) (d : Desc)
    (safe : SafeDesc A d) (oldSafe : ∀ p, p ∈ old → ∀ node ∈ p.nodes, A node) :
    ReachFrame G r R cells A (fun result => ∀ p, p ∈ result → ∀ node ∈ p.nodes, A node)
      (lift (applyDesc old d) : M W (Option Property)) := by
  apply reachFrame_lift
  intro result h p hp
  cases hp
  exact applyDesc_nodes d safe oldSafe h

theorem reachFrame_defineOwnWith {r R cells A} (away : Away r R A) {a : Addr} (ha : A (.obj a))
    (key : PropertyKey) (d : Desc) (safe : SafeDesc A d)
    {P : α → Prop} {reject : String → M W α} {commit : (Obj → Obj) → M W α}
    (rejects : ∀ why, ReachFrame G r R cells A P (reject why))
    (commits : ∀ f : Obj → Obj, (∀ o n, n ∈ (f o).nodes → n ∈ o.nodes ∨ A n) →
      ReachFrame G r R cells A P (commit f)) :
    ReachFrame G r R cells A P (defineOwnWith a key d reject commit) := by
  unfold defineOwnWith
  apply (reachFrame_getNonProxyObj away ha).bind
  intro current currentSafe
  split
  · exact rejects _
  split
  · exact reachFrame_unknown r R cells A _ _
  split
  · exact reachFrame_unknown r R cells A _ _
  · have ownSafe : ∀ p, p ∈ current.props.lookup key → ∀ node ∈ p.nodes, A node := by
      intro p hp node edge
      exact currentSafe node (ownProperty_nodes (show current.props.lookup key = some p from hp) edge)
    apply (reachFrame_applyDesc (current.props.lookup key) d safe ownSafe).bind
    intro result guard
    cases result with
    | none => exact rejects _
    | some p =>
      exact
        commits _ fun o node edge =>
          (defineOwnProps_nodes _ o key p node edge).imp id (guard p rfl node)

theorem reachFrame_defineOwn {r R cells A} (away : Away r R A) {a : Addr} (ha : A (.obj a))
    (key : PropertyKey) (d : Desc) (safe : SafeDesc A d) :
    ReachFrame G r R cells A (fun _ => True) (defineOwn a key d : M W Unit) := by
  exact reachFrame_defineOwnWith away ha key d safe
    (fun _ => reachFrame_throwErr r R cells A _ _ _) (reachFrame_writeObj away a ha)

private theorem reachFrame_defineOwnForSet {r R cells A} (away : Away r R A) {a : Addr}
    (ha : A (.obj a)) (k : PropertyKey) (d : Desc) (safe : SafeDesc A d) :
    ReachFrame G r R cells A (fun _ => True) (defineOwnForSet a k d : M W SetOutcome) := by
  apply reachFrame_defineOwnWith away ha k d safe
  · exact fun _ => reachFrame_pure r R cells A _ trivial
  · exact fun f hf => (reachFrame_writeObj away a ha f hf).bind fun _ _ =>
      reachFrame_pure r R cells A _ trivial

private theorem reachFrame_ordinarySetWithOwnDescriptorReceiver {r R cells A}
    (existing : Option Property) (k : PropertyKey) (value : Val) (safeValue : SafeVal A value)
    {define : Desc → M W SetOutcome}
    (framed : ∀ d, SafeDesc A d → ReachFrame G r R cells A (fun _ => True) (define d)) :
    ReachFrame G r R cells A (fun _ => True) (ordinarySetWithOwnDescriptorReceiver existing k value define) := by
  have opt (v : Val) (hv : v ∈ some value) : SafeVal A v := by
    cases hv
    exact safeValue
  have empty (v : Val) (hv : v ∈ (none : Option Val)) : SafeVal A v := by cases hv
  unfold ordinarySetWithOwnDescriptorReceiver
  split
  all_goals first
    | exact reachFrame_pure r R cells A _ trivial
    | exact reachFrame_unknown r R cells A _ _
    | exact framed _ ⟨opt, empty, empty⟩

private theorem reachFrame_setOnReceiverOutcome {r R cells A} (away : Away r R A) (receiver : Val)
    (safeReceiver : SafeVal A receiver) (k : PropertyKey) (value : Val)
    (safeValue : SafeVal A value) :
    ReachFrame G r R cells A (fun _ => True) (setOnReceiverOutcome receiver k value : M W SetOutcome) := by
  cases receiver <;> simp only [setOnReceiverOutcome] <;>
    try exact reachFrame_unknown r R cells A _ _
  all_goals try exact reachFrame_pure r R cells A _ trivial
  case obj target =>
    have ht := safeVal_obj.1 safeReceiver
    apply (reachFrame_getNonProxyObj away ht).bind
    intro o _
    exact reachFrame_ordinarySetWithOwnDescriptorReceiver _ k value safeValue
      (reachFrame_defineOwnForSet away ht k)

private theorem reachFrame_requireSetSuccess {r R cells A} (result : SetOutcome) :
    ReachFrame G r R cells A (fun _ => True) (result.requireSuccess : M W Unit) := by
  cases result with
  | applied => exact reachFrame_pure r R cells A _ trivial
  | rejected => exact reachFrame_throwErr r R cells A _ _ _

theorem reachFrame_setOnReceiver {r R cells A} (away : Away r R A) (receiver : Val)
    (safeReceiver : SafeVal A receiver) (k : PropertyKey) (value : Val)
    (safeValue : SafeVal A value) :
    ReachFrame G r R cells A (fun _ => True) (setOnReceiver receiver k value : M W Unit) := by
  exact (reachFrame_setOnReceiverOutcome away receiver safeReceiver k value safeValue).bind
    fun result _ => reachFrame_requireSetSuccess result

private theorem reachFrame_arraySortKey {r R cells A} (away : Away r R A) (snapshot : Obj)
    (safe : ∀ node ∈ snapshot.nodes, A node) (property : String) (index : Nat) :
    ReachFrame G r R cells A (fun _ => True) (arraySortKey snapshot property index : M W JSString) := by
  unfold arraySortKey
  split
  · rename_i address writable enumerable configurable found
    have access : A (.obj address) := safe _ (ownProperty_nodes found (by simp [Property.nodes, Val.nodes]))
    apply (reachFrame_getNonProxyObj away access).bind
    intro item _
    split
    · exact reachFrame_pure r R cells A _ trivial
    · exact reachFrame_unknown r R cells A _ _
  · exact reachFrame_unknown r R cells A _ _

private theorem reachFrame_writeArraySortItem {r R cells A} (away : Away r R A) (receiver : Val)
    (receiverSafe : SafeVal A receiver) (snapshot : Obj) (safe : ∀ node ∈ snapshot.nodes, A node)
    (source destination : Nat) :
    ReachFrame G r R cells A (fun _ => True)
      (writeArraySortItem receiver snapshot source destination : M W Unit) := by
  unfold writeArraySortItem
  split
  · rename_i value writable enumerable configurable found
    exact reachFrame_setOnReceiver away receiver receiverSafe _ value fun node edge =>
      safe node (ownProperty_nodes found edge)
  · exact reachFrame_unknown r R cells A _ _

private theorem reachFrame_writeArraySortOrder {r R cells A} (away : Away r R A) (receiver : Val)
    (receiverSafe : SafeVal A receiver) (snapshot : Obj) (safe : ∀ node ∈ snapshot.nodes, A node)
    (order : List Nat) :
    ReachFrame G r R cells A (fun _ => True)
      (writeArraySortOrder receiver snapshot order : M W Unit) := by
  unfold writeArraySortOrder
  apply (ReachFrame.mapM order.zipIdx fun (source, destination) _ =>
    reachFrame_writeArraySortItem away receiver receiverSafe snapshot safe source destination).bind
  intro _ _
  exact reachFrame_pure r R cells A _ trivial

theorem reachFrame_replayArraySort {r R cells A} (away : Away r R A) (property : String)
    (keys : List (List Nat)) (order : List Nat) (receiver comparator : Val)
    (receiverSafe : SafeVal A receiver) (comparatorSafe : SafeVal A comparator) :
    ReachFrame G r R cells A (SafeVal A)
      (ECMAScriptStartup.ArraySort.replay property keys order receiver comparator : M W Val) := by
  unfold ECMAScriptStartup.ArraySort.replay
  cases receiver <;> simp only [replayArraySort] <;> try exact reachFrame_unknown r R cells A _ _
  case obj target =>
    cases comparator <;> simp only <;> try exact reachFrame_unknown r R cells A _ _
    case obj address =>
      apply (reachFrame_getNonProxyObj away (safeVal_obj.1 comparatorSafe)).bind
      intro fn _
      apply (reachFrame_lift (P := fun _ => True)
        (ECMAScriptStartup.ArraySort.stringKeyComparator fn) (fun _ _ => trivial)).bind
      intro key _
      split
      · exact reachFrame_unknown r R cells A _ _
      · apply (reachFrame_getNonProxyObj away (safeVal_obj.1 receiverSafe)).bind
        intro snapshot guarded
        apply (reachFrame_lift (P := fun _ => True) _ (fun _ _ => trivial)).bind
        intro indices _
        apply (ReachFrame.mapM indices fun i _ => reachFrame_arraySortKey away snapshot guarded key i).bind
        intro input _
        apply (reachFrame_lift (P := fun _ => True) (checkArraySortOrder keys order input) (fun _ _ => trivial)).bind
        intro _ _
        apply (reachFrame_writeArraySortOrder away (.obj target) receiverSafe snapshot guarded order).bind
        intro _ _
        exact reachFrame_pure r R cells A _ receiverSafe

theorem reachFrame_sortDistinctStringRecords {r R cells A} (away : Away r R A)
    (receiver comparator : Val) (receiverSafe : SafeVal A receiver) (comparatorSafe : SafeVal A comparator) :
    ReachFrame G r R cells A (SafeVal A)
      (ECMAScriptStartup.ArraySort.distinctStringRecords receiver comparator : M W Val) := by
  unfold ECMAScriptStartup.ArraySort.distinctStringRecords
  cases receiver <;> simp only [sortDistinctStringRecords] <;> try exact reachFrame_unknown r R cells A _ _
  case obj target =>
    cases comparator <;> simp only <;> try exact reachFrame_unknown r R cells A _ _
    case obj address =>
      apply (reachFrame_getNonProxyObj away (safeVal_obj.1 comparatorSafe)).bind
      intro fn _
      apply (reachFrame_lift (P := fun _ => True)
        (ECMAScriptStartup.ArraySort.stringKeyComparator fn) (fun _ _ => trivial)).bind
      intro key _
      apply (reachFrame_getNonProxyObj away (safeVal_obj.1 receiverSafe)).bind
      intro snapshot guarded
      apply (reachFrame_lift (P := fun _ => True) _ (fun _ _ => trivial)).bind
      intro indices _
      apply (ReachFrame.mapM indices fun i _ => reachFrame_arraySortKey away snapshot guarded key i).bind
      intro input _
      apply (reachFrame_lift (P := fun _ => True) (distinctStringSortOrder input) (fun _ _ => trivial)).bind
      intro order _
      apply (reachFrame_writeArraySortOrder away (.obj target) receiverSafe snapshot guarded order).bind
      intro _ _
      exact reachFrame_pure r R cells A _ receiverSafe

private theorem reachFrame_arrayNumericSortKey {r R cells A} (away : Away r R A)
    (snapshot : Obj) (nodes : ∀ node ∈ snapshot.nodes, A node) (key : String) (index : Nat) :
    ReachFrame G r R cells A (fun _ => True) (arrayNumericSortKey snapshot key index : M W Float) := by
  unfold arrayNumericSortKey
  split
  · rename_i address _ _ _ found
    have ha : A (.obj address) := nodes _ (ownProperty_nodes found (by simp [Property.nodes, Val.nodes]))
    apply (reachFrame_getNonProxyObj away ha).bind
    intro entry _
    split
    · split
      · exact reachFrame_unknown r R cells A _ _
      · exact reachFrame_pure r R cells A _ trivial
    · exact reachFrame_unknown r R cells A _ _
  · exact reachFrame_unknown r R cells A _ _

theorem reachFrame_sortNumericTuples {r R cells A} (away : Away r R A)
    (receiver comparator : Val) (receiverSafe : SafeVal A receiver) (comparatorSafe : SafeVal A comparator) :
    ReachFrame G r R cells A (SafeVal A)
      (ECMAScriptStartup.ArraySort.numericTuples receiver comparator : M W Val) := by
  unfold ECMAScriptStartup.ArraySort.numericTuples
  cases receiver <;> simp only [sortNumericTuples] <;> try exact reachFrame_unknown r R cells A _ _
  case obj target =>
    cases comparator <;> simp only <;> try exact reachFrame_unknown r R cells A _ _
    case obj address =>
      apply (reachFrame_getNonProxyObj away (safeVal_obj.1 comparatorSafe)).bind
      intro obj _
      apply (reachFrame_lift (P := fun _ => True)
        (ECMAScriptStartup.ArraySort.numericTupleComparator obj) (fun _ _ => trivial)).bind
      intro key _
      apply (reachFrame_getNonProxyObj away (safeVal_obj.1 receiverSafe)).bind
      intro snapshot guarded
      apply (reachFrame_lift (P := fun _ => True) _ (fun _ _ => trivial)).bind
      intro indices _
      apply (ReachFrame.mapM indices fun index _ => reachFrame_arrayNumericSortKey away snapshot guarded key index).bind
      intro keys _
      apply (reachFrame_writeArraySortOrder away (.obj target) receiverSafe snapshot guarded _).bind
      intro _ _
      exact reachFrame_pure r R cells A _ receiverSafe

private theorem reachFrame_missingIntegerIndex {r R cells A} (away : Away r R A)
    {a : Addr} (ha : A (.obj a)) (k : PropertyKey) :
    ReachFrame G r R cells A (fun _ => True) (inspectMissingIntegerIndex a k : M W (Option Addr)) := by
  constructor
  · intro s H C hs _
    have same (b : Addr) (hb : A (.obj b)) : s.objAt b = (s.put r H C).objAt b := by
      have excluded : b.region ≠ r := away.region _ hb
      rw [State.objAt_put, ite_eq_right excluded]
    change Res.ok (missingIntegerIndexOwner (s.put r H C) a k) (s.put r H C) =
      Res.ok (missingIntegerIndexOwner s a k) (s.put r H C)
    unfold missingIntegerIndexOwner
    split
    · rw [findOnPrototype_same hs (hs.put away H C) same _ ha]
    · rfl
  · intro s _ _
    exact Preserves.refl r R s
  · intro s hs _
    exact ⟨trivial, hs⟩
  · exact fun _ _ _ roots => roots

theorem reachFrame_ordinarySetOutcome {r R cells A} (away : Away r R A) (call : Call W)
    (framed :
      ∀ f base v,
        SafeVal A f →
          SafeVal A base → SafeVal A v → ReachFrame G r R cells A (SafeVal A) (call f base [v]))
    {a : Addr} (ha : A (.obj a)) (receiver : Val) (safeReceiver : SafeVal A receiver)
    (k : PropertyKey) (value : Val) (safeValue : SafeVal A value) :
    ReachFrame G r R cells A (fun _ => True) (ordinarySetOutcome call a receiver k value) := by
  have define : ReachFrame G r R cells A (fun _ => True) (setOnReceiverOutcome receiver k value : M W SetOutcome) :=
    reachFrame_setOnReceiverOutcome away receiver safeReceiver k value safeValue
  unfold ordinarySetOutcome
  apply (reachFrame_lookupProp away ha k).bind
  intro result accessible
  cases result with
  | none =>
    apply (reachFrame_missingIntegerIndex away ha k).bind
    intro owner _
    cases owner with
    | none => exact define
    | some owner =>
      dsimp only
      split
      · apply (reachFrame_lift (P := fun _ => True) (toNumber value) (fun _ _ => trivial)).bind
        intro _ _
        exact reachFrame_pure r R cells A _ trivial
      · exact reachFrame_pure r R cells A _ trivial
  | some p =>
    have hp := accessible p rfl
    cases p with
    | unobserved => exact define
    | data _ writable | named _ writable =>
      cases writable
      · exact reachFrame_pure r R cells A _ trivial
      · exact define
    | accessor getter
      setter =>
      have hs : SafeVal A setter := fun n hn => hp n (List.mem_append_right _ hn)
      cases setter
      case undef => exact reachFrame_pure r R cells A _ trivial
      all_goals
        exact
          (framed _ _ _ hs safeReceiver safeValue).bind fun _ _ =>
            reachFrame_pure r R cells A (P := fun _ => True) SetOutcome.applied trivial

theorem reachFrame_setFrom {r R cells A} (away : Away r R A) (call : Call W)
    (framed :
      ∀ f base v,
        SafeVal A f →
          SafeVal A base → SafeVal A v → ReachFrame G r R cells A (SafeVal A) (call f base [v]))
    {a : Addr} (ha : A (.obj a)) (receiver : Val) (safeReceiver : SafeVal A receiver)
    (k : PropertyKey) (value : Val) (safeValue : SafeVal A value) :
    ReachFrame G r R cells A (fun _ => True) (setFrom call a receiver k value) := by
  exact (reachFrame_ordinarySetOutcome away call framed ha receiver safeReceiver k value safeValue).bind
    fun result _ => reachFrame_requireSetSuccess result

private theorem reachFrame_proxyCheckSet {r R cells A} (away : Away r R A)
    {target : Addr} (ht : A (.obj target)) (key : PropertyKey) (value : Val)
    (_safeValue : SafeVal A value) :
    ReachFrame G r R cells A (fun _ => True) (proxyCheckSet target key value : M W Unit) := by
  unfold proxyCheckSet
  apply (reachFrame_readOwnProperty away ht key).bind
  intro found _
  cases found with
  | none => exact reachFrame_pure r R cells A (P := fun _ => True) () trivial
  | some desc =>
    apply (reachFrame_descriptorDisplay desc).bind
    intro shown _
    apply (reachFrame_lift (P := fun _ => True) _ (fun _ _ => trivial)).bind
    intro allowed _
    by_cases allowedCheck : allowed
    · simp [allowedCheck]
      exact reachFrame_pure r R cells A (P := fun _ => True) () trivial
    · simp [allowedCheck]
      exact reachFrame_typeError _

private theorem reachFrame_setOnReceiverWithOutcome {r R cells A} (away : Away r R A)
    (call : Call W)
    (framed :
      ∀ f base args, SafeVal A f → SafeVal A base → (∀ v ∈ args, SafeVal A v) →
        ReachFrame G r R cells A (SafeVal A) (call f base args))
    (receiver : Val) (safeReceiver : SafeVal A receiver) (key : PropertyKey) (value : Val)
    (safeValue : SafeVal A value) :
    ReachFrame G r R cells A (fun _ => True) (setOnReceiverWithOutcome call receiver key value) := by
  cases receiver with
  | obj address =>
    apply (reachFrame_proxyOf away (.obj address) safeReceiver).bind
    intro found safeProxy
    cases found with
    | none => exact reachFrame_setOnReceiverOutcome away (.obj address) safeReceiver key value safeValue
    | some proxy =>
      obtain ⟨target, handler⟩ := safeProxy proxy rfl
      apply (reachFrame_getFrom away call framed handler (.obj proxy.handler)
        (safeVal_obj.2 handler) (.str "getOwnPropertyDescriptor")).bind
      intro ownTrap _
      cases ownTrap <;> try exact reachFrame_unknown r R cells A _ _
      all_goals
        apply (reachFrame_readOwnProperty away target key).bind
        intro existing _
        apply reachFrame_ordinarySetWithOwnDescriptorReceiver existing key value safeValue
        intro desc safeDesc
        apply (reachFrame_getFrom away call framed handler (.obj proxy.handler)
          (safeVal_obj.2 handler) (.str "defineProperty")).bind
        intro defineTrap _
        cases defineTrap <;> try exact reachFrame_unknown r R cells A _ _
        all_goals
          apply (reachFrame_getNonProxyObj away target).bind
          intro object _
          split
          · exact reachFrame_unknown r R cells A _ _
          · exact reachFrame_defineOwnForSet away target key desc safeDesc
  | undef => exact reachFrame_setOnReceiverOutcome away .undef safeReceiver key value safeValue
  | null => exact reachFrame_setOnReceiverOutcome away .null safeReceiver key value safeValue
  | bool b => exact reachFrame_setOnReceiverOutcome away (.bool b) safeReceiver key value safeValue
  | bigint n => exact reachFrame_setOnReceiverOutcome away (.bigint n) safeReceiver key value safeValue
  | num n => exact reachFrame_setOnReceiverOutcome away (.num n) safeReceiver key value safeValue
  | str s => exact reachFrame_setOnReceiverOutcome away (.str s) safeReceiver key value safeValue
  | symbol id => exact reachFrame_setOnReceiverOutcome away (.symbol id) safeReceiver key value safeValue
  | error kind msg => exact reachFrame_setOnReceiverOutcome away (.error kind msg) safeReceiver key value safeValue
  | host name => exact reachFrame_setOnReceiverOutcome away (.host name) safeReceiver key value safeValue

private theorem reachFrame_setOnReceiverWith {r R cells A} (away : Away r R A)
    (call : Call W)
    (framed :
      ∀ f base args, SafeVal A f → SafeVal A base → (∀ v ∈ args, SafeVal A v) →
        ReachFrame G r R cells A (SafeVal A) (call f base args))
    (receiver : Val) (safeReceiver : SafeVal A receiver) (key : PropertyKey) (value : Val)
    (safeValue : SafeVal A value) :
    ReachFrame G r R cells A (fun _ => True) (setOnReceiverWith call receiver key value) := by
  unfold setOnReceiverWith
  exact (reachFrame_setOnReceiverWithOutcome away call framed receiver safeReceiver key value safeValue).bind
    fun result _ => reachFrame_requireSetSuccess result

private theorem reachFrame_ordinarySetWithOutcome {r R cells A} (away : Away r R A)
    (call : Call W)
    (framed :
      ∀ f base args, SafeVal A f → SafeVal A base → (∀ v ∈ args, SafeVal A v) →
        ReachFrame G r R cells A (SafeVal A) (call f base args))
    {a : Addr} (ha : A (.obj a)) (receiver : Val) (safeReceiver : SafeVal A receiver)
    (key : PropertyKey) (value : Val) (safeValue : SafeVal A value) :
    ReachFrame G r R cells A (fun _ => True) (ordinarySetWithOutcome call a receiver key value) := by
  have define : ReachFrame G r R cells A (fun _ => True)
      (setOnReceiverWithOutcome call receiver key value : M W SetOutcome) :=
    reachFrame_setOnReceiverWithOutcome away call framed receiver safeReceiver key value safeValue
  unfold ordinarySetWithOutcome
  apply (reachFrame_lookupProp away ha key).bind
  intro result accessible
  cases result with
  | none =>
    apply (reachFrame_missingIntegerIndex away ha key).bind
    intro owner _
    cases owner with
    | none =>
      dsimp
      exact define
    | some owner =>
      dsimp
      split
      · exact (reachFrame_lift (P := fun _ => True) (toNumber value) (fun _ _ => trivial)).bind
          fun _ _ => reachFrame_pure r R cells A (P := fun _ => True) SetOutcome.applied trivial
      · exact reachFrame_pure r R cells A (P := fun _ => True) SetOutcome.applied trivial
  | some property =>
    have hp := accessible property rfl
    cases property with
    | unobserved => exact define
    | data _ writable | named _ writable =>
      cases writable
      · exact reachFrame_pure r R cells A (P := fun _ => True)
          (SetOutcome.rejected s!"cannot assign to read only property {key}") trivial
      · exact define
    | accessor getter setter =>
      have hs : SafeVal A setter := fun node hn => hp node (List.mem_append_right _ hn)
      cases setter
      case undef =>
        simpa using (reachFrame_pure r R cells A (P := fun _ => True)
          (SetOutcome.rejected s!"cannot set property {key}, which has only a getter") trivial)
      all_goals
        exact (framed _ receiver [value] hs safeReceiver (by simp [safeValue])).bind fun _ _ =>
          reachFrame_pure r R cells A (P := fun _ => True) SetOutcome.applied trivial

private theorem reachFrame_ordinarySetWith {r R cells A} (away : Away r R A)
    (call : Call W)
    (framed :
      ∀ f base args, SafeVal A f → SafeVal A base → (∀ v ∈ args, SafeVal A v) →
        ReachFrame G r R cells A (SafeVal A) (call f base args))
    {a : Addr} (ha : A (.obj a)) (receiver : Val) (safeReceiver : SafeVal A receiver)
    (key : PropertyKey) (value : Val) (safeValue : SafeVal A value) :
    ReachFrame G r R cells A (fun _ => True) (ordinarySetWith call a receiver key value) := by
  unfold ordinarySetWith
  exact (reachFrame_ordinarySetWithOutcome away call framed ha receiver safeReceiver key value safeValue).bind
    fun result _ => reachFrame_requireSetSuccess result

private theorem reachFrame_setFromWithOrdinaryOutcome {r R cells A} (away : Away r R A)
    (call : Call W)
    (framed :
      ∀ f base args, SafeVal A f → SafeVal A base → (∀ v ∈ args, SafeVal A v) →
        ReachFrame G r R cells A (SafeVal A) (call f base args))
    {a : Addr} (ha : A (.obj a)) (receiver : Val) (safeReceiver : SafeVal A receiver)
    (key : PropertyKey) (value : Val) (safeValue : SafeVal A value) :
    ReachFrame G r R cells A (fun _ => True) (do
      match ← inspectProxy receiver with
      | none => ordinarySetOutcome call a receiver key value
      | some _ => ordinarySetWithOutcome call a receiver key value : M W SetOutcome) := by
  have setterFrame : ∀ f base v, SafeVal A f → SafeVal A base → SafeVal A v →
      ReachFrame G r R cells A (SafeVal A) (call f base [v]) := by
    intro f base v hf hb hv
    exact framed f base [v] hf hb (by simp [hv])
  apply (reachFrame_proxyOf away receiver safeReceiver).bind
  intro found _
  cases found with
  | none => exact reachFrame_ordinarySetOutcome away call setterFrame ha receiver safeReceiver key value safeValue
  | some _ => exact reachFrame_ordinarySetWithOutcome away call framed ha receiver safeReceiver key value safeValue

private theorem reachFrame_setFromWithOutcomeFuel {r R cells A} (away : Away r R A)
    (call : Call W)
    (framed :
      ∀ f base args, SafeVal A f → SafeVal A base → (∀ v ∈ args, SafeVal A v) →
        ReachFrame G r R cells A (SafeVal A) (call f base args))
    (fuel : Nat) {a : Addr} (ha : A (.obj a)) (receiver : Val)
    (safeReceiver : SafeVal A receiver) (key : PropertyKey) (value : Val)
    (safeValue : SafeVal A value) :
    ReachFrame G r R cells A (fun _ => True) (setFromWithOutcomeFuel fuel call a receiver key value) := by
  induction fuel generalizing a receiver with
  | zero =>
    unfold setFromWithOutcomeFuel
    apply (reachFrame_proxyLookup away ha key).bind
    intro found safeProxy
    cases found with
    | none => exact reachFrame_setFromWithOrdinaryOutcome away call framed ha receiver safeReceiver key value safeValue
    | some _ => exact reachFrame_unknown r R cells A _ _
  | succ fuel ih =>
    unfold setFromWithOutcomeFuel
    apply (reachFrame_proxyLookup away ha key).bind
    intro found safeProxy
    cases found with
    | none => exact reachFrame_setFromWithOrdinaryOutcome away call framed ha receiver safeReceiver key value safeValue
    | some proxy =>
      obtain ⟨target, handler⟩ := safeProxy proxy rfl
      apply (reachFrame_getFrom away call framed handler (.obj proxy.handler)
        (safeVal_obj.2 handler) (.str "set")).bind
      intro trap safeTrap
      cases trap <;> dsimp
      all_goals
        try exact ih (a := proxy.target) target receiver safeReceiver
      all_goals
        have keySafe : SafeVal A key.val := by cases key <;> simp [PropertyKey.val, SafeVal, Val.nodes]
        have argsSafe : ∀ v ∈ [.obj proxy.target, key.val, value, receiver], SafeVal A v := by
          intro v member
          simp at member
          rcases member with eq | eq | eq | eq
          · rw [eq]; exact safeVal_obj.2 target
          · rw [eq]; exact keySafe
          · rw [eq]; exact safeValue
          · rw [eq]; exact safeReceiver
        apply (framed _ (.obj proxy.handler)
          [.obj proxy.target, key.val, value, receiver] safeTrap (safeVal_obj.2 handler) argsSafe).bind
        intro result _
        apply (reachFrame_lift (P := fun _ => True) _ (fun _ _ => trivial)).bind
        intro allowed _
        split
        · exact (reachFrame_proxyCheckSet away target key value safeValue).bind fun _ _ =>
            reachFrame_pure r R cells A (P := fun _ => True) SetOutcome.applied trivial
        · exact reachFrame_pure r R cells A (P := fun _ => True)
            (SetOutcome.rejected s!"Proxy set trap returned false for property {key}") trivial

private theorem reachFrame_setFromWithFuel {r R cells A} (away : Away r R A)
    (call : Call W)
    (framed :
      ∀ f base args, SafeVal A f → SafeVal A base → (∀ v ∈ args, SafeVal A v) →
        ReachFrame G r R cells A (SafeVal A) (call f base args))
    (fuel : Nat) {a : Addr} (ha : A (.obj a)) (receiver : Val)
    (safeReceiver : SafeVal A receiver) (key : PropertyKey) (value : Val)
    (safeValue : SafeVal A value) :
    ReachFrame G r R cells A (fun _ => True) (setFromWithFuel fuel call a receiver key value) := by
  unfold setFromWithFuel
  exact (reachFrame_setFromWithOutcomeFuel away call framed fuel ha receiver safeReceiver key value safeValue).bind
    fun result _ => reachFrame_requireSetSuccess result

private theorem reachFrame_setFromWithResult {r R cells A} (away : Away r R A) (call : Call W)
    (framed :
      ∀ f base args, SafeVal A f → SafeVal A base → (∀ v ∈ args, SafeVal A v) →
        ReachFrame G r R cells A (SafeVal A) (call f base args))
    {a : Addr} (ha : A (.obj a)) (receiver : Val) (safeReceiver : SafeVal A receiver)
    (key : PropertyKey) (value : Val) (safeValue : SafeVal A value) :
    ReachFrame G r R cells A (fun _ => True) (setFromWithResult call a receiver key value) := by
  unfold setFromWithResult setFromWithOutcome
  exact (reachFrame_setFromWithOutcomeFuel away call framed proxySetDispatchLimit ha receiver safeReceiver key value safeValue).bind
    fun result _ => reachFrame_pure r R cells A result.toBool trivial

theorem reachFrame_reflectedSetWith {r R cells A} (away : Away r R A) (call : Call W)
    (errors : NativeErrorsFramed W G r R cells A)
    (framed :
      ∀ f base args, SafeVal A f → SafeVal A base → (∀ value ∈ args, SafeVal A value) →
        ReachFrame G r R cells A (SafeVal A) (call f base args))
    (args : List Val) (safe : ∀ value ∈ args, SafeVal A value) :
    ReachFrame G r R cells A (SafeVal A)
      (reflectedSetWith (W := W) (m := M W) (fun run => run) call args) := by
  cases args with
  | nil =>
    change ReachFrame G r R cells A (SafeVal A) (Error.raiseTypeUnobserved "Reflect.set target must be an object")
    exact errors .type (.unobserved _)
  | cons target rest =>
    cases target with
    | obj a =>
      let value := rest[1]?.getD .undef
      let receiver := rest[2]?.getD (.obj a)
      have targetSafe : SafeVal A (.obj a) := safe _ (by simp)
      have undefSafe : SafeVal A .undef := by simp [SafeVal, Val.nodes]
      have valueSafe : SafeVal A value := by
        cases rest with
        | nil => simpa [value] using undefSafe
        | cons _ tail =>
          cases tail with
          | nil => simpa [value] using undefSafe
          | cons explicit _ => exact safe explicit (by simp)
      have receiverSafe : SafeVal A receiver := by
        cases rest with
        | nil => simpa [receiver] using targetSafe
        | cons _ tail =>
          cases tail with
          | nil => simpa [receiver] using targetSafe
          | cons _ tail =>
            cases tail with
            | nil => simpa [receiver] using targetSafe
            | cons explicit _ => exact safe explicit (by simp)
      change ReachFrame G r R cells A (SafeVal A)
        (do
          let key ← toKey (rest[0]?.getD .undef)
          let receiver := rest[2]?.getD (.obj a)
          let value := rest[1]?.getD .undef
          return .bool (← setFromWithResult call a receiver key value))
      exact (reachFrame_toKey r R cells A (rest[0]?.getD .undef)).bind fun key _ =>
        (reachFrame_setFromWithResult away call framed (safeVal_obj.1 targetSafe)
          receiver receiverSafe key value valueSafe).bind fun result _ =>
          reachFrame_pure r R cells A (Val.bool result) (by simp [SafeVal, Val.nodes])
    | host name =>
      change ReachFrame G r R cells A (SafeVal A) (unknown s!"Reflect.set reaches opaque host object {name}")
      exact reachFrame_unknown r R cells A (SafeVal A) _
    | error _ _ =>
      change ReachFrame G r R cells A (SafeVal A) (unknown "Reflect.set reaches an engine error")
      exact reachFrame_unknown r R cells A (SafeVal A) _
    | _ =>
      change ReachFrame G r R cells A (SafeVal A) (Error.raiseTypeUnobserved "Reflect.set target must be an object")
      exact errors .type (.unobserved _)

theorem reachFrame_setFromWith {r R cells A} (away : Away r R A) (call : Call W)
    (framed :
      ∀ f base args, SafeVal A f → SafeVal A base → (∀ v ∈ args, SafeVal A v) →
        ReachFrame G r R cells A (SafeVal A) (call f base args))
    {a : Addr} (ha : A (.obj a)) (receiver : Val) (safeReceiver : SafeVal A receiver)
    (key : PropertyKey) (value : Val) (safeValue : SafeVal A value) :
    ReachFrame G r R cells A (fun _ => True) (setFromWith call a receiver key value) := by
  unfold setFromWith
  exact reachFrame_setFromWithFuel away call framed proxySetDispatchLimit ha receiver safeReceiver key value safeValue

private theorem reachFrame_setHostProperty {r R cells A} (away : Away r R A)
    (owner key : String) (value : Val) (safe : SafeVal A value) :
    ReachFrame G r R cells A (fun _ => True) (setHostProperty owner key value : M W Unit) := by
  cases value <;> simp only [setHostProperty, Val.primitive?] <;>
    try first
    | exact reachFrame_unknown r R cells A _ _
    | exact (reachFrame_writeHostProperty r R cells A owner key _).bind fun _ _ =>
        reachFrame_pure r R cells A (P := fun _ => True) () trivial
  case obj addr =>
    apply (reachFrame_getNonProxyObj away (safeVal_obj.1 safe)).bind
    intro object _
    apply (reachFrame_toW r R cells A (.obj addr) safe).bind
    intro value _
    cases value <;> try exact reachFrame_unknown r R cells A _ _
    case handle handle =>
      exact (reachFrame_writeHostProperty r R cells A owner key (.handle handle object.code.isSome)).bind fun _ _ =>
        reachFrame_pure r R cells A (P := fun _ => True) () trivial

theorem reachFrame_setProp {r R cells A} (away : Away r R A) (call : Call W)
    (framed :
      ∀ f base args, SafeVal A f → SafeVal A base → (∀ v ∈ args, SafeVal A v) →
        ReachFrame G r R cells A (SafeVal A) (call f base args))
    (base key value : Val) (safeBase : SafeVal A base) (safeValue : SafeVal A value) :
    ReachFrame G r R cells A (fun _ => True) (setProp call base key value) := by
  cases base <;> simp only [setProp] <;>
    try
      first
      | exact reachFrame_throwErr r R cells A _ _ _
      | exact reachFrame_unknown r R cells A _ _
  case obj a =>
    apply (reachFrame_toKey r R cells A key).bind
    intro k _
    apply (reachFrame_proxyOf away (.obj a) safeBase).bind
    intro proxy _
    cases proxy with
    | some _ =>
      exact reachFrame_setFromWith away call framed (safeVal_obj.1 safeBase) (.obj a) safeBase k value safeValue
    | none =>
      apply (reachFrame_getNonProxyObj away (safeVal_obj.1 safeBase)).bind
      intro o _
      split
      · rename_i view index _ _
        apply (reachFrame_lift (P := fun _ => True) (toNumber value) (fun _ _ => trivial)).bind
        intro n _
        split
        · exact (reachFrame_writeHostProperty r R cells A view.backing _ (.prim (.num n))).bind
            fun _ _ => reachFrame_pure r R cells A () trivial
        · exact reachFrame_pure r R cells A () trivial
      all_goals
        exact reachFrame_setFromWith away call framed (safeVal_obj.1 safeBase) (.obj a) safeBase k value safeValue
  case str =>
    apply (reachFrame_toKey r R cells A key).bind
    intro k _
    split
    · exact reachFrame_throwErr r R cells A _ _ _
    · exact reachFrame_unknown r R cells A _ _
  case host owner =>
    apply (reachFrame_toKey r R cells A key).bind
    intro prop _
    cases prop <;> try exact reachFrame_unknown r R cells A _ _
    case str key => exact reachFrame_setHostProperty away owner key value safeValue

/-- Setting a property keeps reachable edges local, provided invoking an accessible setter does. -/
theorem perform_set {r R cells A} (away : Away r R A) (call : Call W)
    (construct : Val → List Val → M W Val) (code : Nat)
    (framed :
      ∀ f base args, SafeVal A f → SafeVal A base → (∀ v ∈ args, SafeVal A v) →
        ReachFrame G r R cells A (SafeVal A) (call f base args))
    (base key value : WVal) :
    ReachFrame G r R cells A (fun _ => True)
      (perform call construct code cells (.set base key value)) :=
  (reachFrame_fromW r R cells A base).bind fun o ho =>
    (reachFrame_fromW r R cells A key).bind fun k _ =>
      (reachFrame_fromW r R cells A value).bind fun v hv =>
        (reachFrame_setProp away call framed o k v ho hv).bind fun _ _ =>
          reachFrame_pure r R cells A (Told.value (.prim .undef)) trivial

private theorem safe_arg {A : HeapNode → Prop} {args : List Val} (safe : ∀ x ∈ args, SafeVal A x)
    (i : Nat) : SafeVal A (args.getD i .undef) := by
  rw [List.getD_eq_getElem?_getD]
  cases h : args[i]? with
  | none => exact fun _ hn => by cases hn
  | some x => exact safe x (List.mem_of_getElem? h)

theorem reachFrame_requireObj {r R cells A} (what : String) (v : Val) (safe : SafeVal A v) :
    ReachFrame G r R cells A (fun a => A (.obj a)) (requireObj what v : M W Addr) := by
  cases v <;>
    first
    | exact reachFrame_unknown r R cells A _ _
    | exact reachFrame_throwErr r R cells A _ _ _
    | exact reachFrame_pure r R cells A _ (safeVal_obj.1 safe)

theorem reachFrame_isCallable {r R cells A} (away : Away r R A) (v : Val) (safe : SafeVal A v) :
    ReachFrame G r R cells A (fun _ => True)
      (do
        pure (isCallable (← getState) v) : M W Bool) := by
  constructor
  · intro s H C _ _
    cases v <;> try rfl
    case obj a =>
      have ha : a.region ≠ r := away.region _ (safeVal_obj.1 safe)
      simp only [M.bind_apply, getState, isCallable, State.objAt_put, ite_eq_right ha]
      rfl
  · intro s _ _
    exact Preserves.refl r R s
  · intro s h _
    exact ⟨trivial, h⟩
  · exact fun _ _ _ roots => roots

private theorem reachFrame_descField {r R cells A} (away : Away r R A) (call : Call W)
    (framed :
      ∀ f base args, SafeVal A f → SafeVal A base → (∀ v ∈ args, SafeVal A v) →
        ReachFrame G r R cells A (SafeVal A) (call f base args))
    (root : A (.obj objectProto)) (arrayRoot : A (.obj arrayProto)) (intrinsic : ∀ i, A (.obj ⟨0, i⟩))
    {a : Addr} (ha : A (.obj a)) (v : Val) (safe : SafeVal A v)
    (key : String) :
    ReachFrame G r R cells A (fun o => ∀ x, x ∈ o → SafeVal A x)
      (do
        if (← lookupProp a key).isSome then
          some <$> getProp call v (.str key)
        else
          pure none) := by
  apply (reachFrame_lookupProp away ha key).bind
  intro result _
  split
  · exact
      (reachFrame_getProp away call framed root arrayRoot intrinsic v (.str key) safe).bind fun x hx =>
        reachFrame_pure r R cells A (some x)
          (fun _ hx' => by
            cases hx'; exact hx)
  · exact reachFrame_pure r R cells A none (fun _ h => by cases h)

private theorem reachFrame_descFlag {r R cells A} {m : M W (Option Val)}
    (frame : ReachFrame G r R cells A (fun o => ∀ x, x ∈ o → SafeVal A x) m) :
    ReachFrame G r R cells A (fun _ => True)
      (do
        match ← m with
        | some x =>
          some <$> lift (toBoolean x W.hostObject)
        | none =>
          pure none) := by
  apply frame.bind
  intro result _
  cases result with
  | none => exact reachFrame_pure r R cells A none trivial
  | some
    x =>
    change ReachFrame G r R cells A _ ((lift (toBoolean x W.hostObject)) >>= fun flag => pure (some flag))
    exact
      (reachFrame_lift (P := fun _ => True) (toBoolean x W.hostObject) (fun _ _ => trivial)).bind fun b _ =>
        reachFrame_pure r R cells A (some b) trivial

private theorem reachFrame_descCallable {r R cells A} (away : Away r R A) {m : M W (Option Val)}
    (objects : ∀ a : Addr, Runs G r a.region → A (.obj a))
    (intrinsic : ∀ i, A (.obj ⟨0, i⟩))
    (frame : ReachFrame G r R cells A (fun o => ∀ x, x ∈ o → SafeVal A x) m) (key : String) :
    ReachFrame G r R cells A (fun o => ∀ x, x ∈ o → SafeVal A x)
      (do
        match ← m with
        | some (.host name) =>
          unknown s!"host value {name} is inspected"
        | some (.error ..) =>
          unknown "an engine error is inspected"
        | some .undef =>
          pure (some .undef)
        | some f =>
          if isCallable (← getState) f then
            pure (some f)
          else
            Error.raiseTypeUnobserved s!"{key}ter must be a function"
        | none =>
          pure none) := by
  apply frame.bind
  intro result safe
  cases result with
  | none => exact reachFrame_pure r R cells A none safe
  | some f =>
    have hf := safe f rfl
    have check :
      ReachFrame G r R cells A (fun o => ∀ x, x ∈ o → SafeVal A x)
        (do
          if
              (←
                (do
                    pure (isCallable (← getState) f) : M W Bool)) then
            pure (some f)
          else
            Error.raiseTypeUnobserved s!"{key}ter must be a function") := by
      apply (reachFrame_isCallable away f hf).bind
      intro yes _
      split
      · exact reachFrame_pure r R cells A (some f) safe
      · exact nativeErrorsFramed objects intrinsic .type (.unobserved _)
    cases f
    case undef => exact reachFrame_pure r R cells A (some Val.undef) safe
    case host | error => exact reachFrame_unknown r R cells A _ _
    all_goals exact check

private theorem reachFrame_toDesc {r R cells A} (away : Away r R A) (call : Call W)
    (framed :
      ∀ f base args, SafeVal A f → SafeVal A base → (∀ v ∈ args, SafeVal A v) →
        ReachFrame G r R cells A (SafeVal A) (call f base args))
    (root : A (.obj objectProto)) (arrayRoot : A (.obj arrayProto))
    (objects : ∀ a : Addr, Runs G r a.region → A (.obj a))
    (intrinsic : ∀ i, A (.obj ⟨0, i⟩)) (v : Val) (safe : SafeVal A v) :
    ReachFrame G r R cells A (SafeDesc A) (toDesc call v) := by
  unfold toDesc
  have input : ReachFrame G r R cells A (fun a => A (.obj a)) (descriptorInput v : M W Addr) := by
    cases v <;> first
      | exact nativeErrorsFramed objects intrinsic .type (.unobserved _)
      | exact reachFrame_requireObj "property description" _ safe
  apply input.bind
  intro a ha
  have field := reachFrame_descField away call framed root arrayRoot intrinsic ha v safe
  apply (reachFrame_descFlag (field "enumerable")).bind
  intro enumerable _
  apply (reachFrame_descFlag (field "configurable")).bind
  intro configurable _
  apply (field "value").bind
  intro value hv
  apply (reachFrame_descFlag (field "writable")).bind
  intro writable _
  apply (reachFrame_descCallable away objects intrinsic (field "get") "get").bind
  intro getter hg
  apply (reachFrame_descCallable away objects intrinsic (field "set") "set").bind
  intro setter hs
  split
  · exact nativeErrorsFramed objects intrinsic .type (.unobserved _)
  · exact reachFrame_pure r R cells A _ ⟨hv, hg, hs⟩

private theorem reachFrame_definePropertiesKeys {r R cells A} (away : Away r R A)
    (errors : NativeErrorsFramed W G r R cells A)
    (source : Val) (safe : SafeVal A source) :
    ReachFrame G r R cells A (fun _ => True) (definePropertiesKeys source : M W (List PropertyKey)) := by
  cases source <;> simp only [definePropertiesKeys] <;>
    first
    | exact reachFrame_ownKeys away _ safe
    | exact errors .type (.unobserved _)
    | exact reachFrame_unknown r R cells A _ _
    | exact reachFrame_pure r R cells A _ trivial

private theorem reachFrame_definePropertiesOwnProperty {r R cells A} (away : Away r R A)
    (errors : NativeErrorsFramed W G r R cells A)
    (source : Val) (safe : SafeVal A source) (key : PropertyKey) :
    ReachFrame G r R cells A (fun result =>
      ∀ p, result = some p → ∀ node ∈ p.nodes, A node)
      (definePropertiesOwnProperty source key : M W (Option Property)) := by
  cases source with
  | obj address =>
    simp only [definePropertiesOwnProperty]
    exact reachFrame_readOwnProperty away (safeVal_obj.1 safe) key
  | str text =>
    simp only [definePropertiesOwnProperty]
    cases found : stringOwn text key with
    | none => exact reachFrame_pure r R cells A none (by intro p hp; cases hp)
    | some value =>
      change ReachFrame G r R cells A
        (fun result => ∀ p, result = some p → ∀ node ∈ p.nodes, A node)
        ((lift value : M W Val) >>= fun v =>
          pure (some (Property.data v false (key != .str "length") false)))
      exact (reachFrame_lift value (fun v hv => stringOwn_safe (hv ▸ found))).bind fun v hv =>
        reachFrame_pure r R cells A (some (Property.data v false (key != .str "length") false))
          (by
            intro p hp node edge
            cases hp
            simp only [Property.nodes, Val.nodes] at edge
            exact hv node edge)
  | undef => exact errors .type (.unobserved _)
  | null => exact errors .type (.unobserved _)
  | bool b => exact reachFrame_pure r R cells A none (by intro p hp; cases hp)
  | bigint _ => exact reachFrame_pure r R cells A none (by intro p hp; cases hp)
  | num n => exact reachFrame_pure r R cells A none (by intro p hp; cases hp)
  | symbol id => exact reachFrame_pure r R cells A none (by intro p hp; cases hp)
  | error kind message => exact reachFrame_unknown r R cells A _ _
  | host name => exact reachFrame_unknown r R cells A _ _

private theorem reachFrame_collectDefineProperties {r R cells A} (away : Away r R A)
    (call : Call W)
    (framed : ∀ f base args, SafeVal A f → SafeVal A base → (∀ v ∈ args, SafeVal A v) →
      ReachFrame G r R cells A (SafeVal A) (call f base args))
    (root : A (.obj objectProto)) (arrayRoot : A (.obj arrayProto))
    (objects : ∀ a : Addr, Runs G r a.region → A (.obj a))
    (intrinsic : ∀ i, A (.obj ⟨0, i⟩)) (source : Val) (safe : SafeVal A source) :
    ∀ keys, ReachFrame G r R cells A
      (fun result => ∀ key descriptor, (key, descriptor) ∈ result → SafeDesc A descriptor)
      (collectDefineProperties call source keys) := by
  intro keys
  induction keys with
  | nil => exact reachFrame_pure r R cells A [] (by simp)
  | cons key rest ih =>
    unfold collectDefineProperties
    apply (reachFrame_definePropertiesOwnProperty away (nativeErrorsFramed objects intrinsic) source safe key).bind
    intro own ownSafe
    cases own with
    | none => exact ih
    | some own =>
      by_cases enumerable : own.enumerable
      · simp only [enumerable]
        have getter := reachFrame_getProp away call framed root arrayRoot intrinsic source
          (propertyKeyValue key) safe
        apply getter.bind
        intro descriptor descriptorSafe
        apply (reachFrame_toDesc away call framed root arrayRoot objects intrinsic descriptor descriptorSafe).bind
        intro converted convertedSafe
        apply ih.bind
        intro tail tailSafe
        exact reachFrame_pure r R cells A ((key, converted) :: tail) (by
          intro current desc member
          simp only [List.mem_cons] at member
          rcases member with head | tailMember
          · cases head
            exact convertedSafe
          · exact tailSafe current desc tailMember)
      · simp only [enumerable]
        exact ih

private theorem reachFrame_definitionTarget {r R cells A}
    (errors : NativeErrorsFramed W G r R cells A) (name : String) (v : Val) (safe : SafeVal A v) :
    ReachFrame G r R cells A (fun a => A (.obj a)) (definitionTarget name v : M W Addr) := by
  cases v <;> simp only [definitionTarget] <;>
    first
    | exact errors .type (.unobserved _)
    | exact reachFrame_requireObj name _ safe

private theorem reachFrame_defineCollectedProperties {r R cells A} (away : Away r R A)
    (errors : NativeErrorsFramed W G r R cells A) (target : Addr) (targetSafe : A (.obj target)) :
    ∀ properties, (∀ key descriptor, (key, descriptor) ∈ properties → SafeDesc A descriptor) →
      ReachFrame G r R cells A (fun _ => True) (defineCollectedProperties (W := W) target properties) := by
  intro properties safe
  cases properties with
  | nil => exact reachFrame_pure r R cells A () trivial
  | cons item rest =>
    rcases item with ⟨key, descriptor⟩
    unfold defineCollectedProperties
    apply ReachFrame.bind
    · exact reachFrame_defineOwnWith away targetSafe key descriptor (safe key descriptor List.mem_cons_self)
        (P := fun _ => True) (fun why => errors .type (.unobserved why))
        (reachFrame_writeObj away target targetSafe)
    · exact fun _ _ => reachFrame_defineCollectedProperties away errors target targetSafe rest
        (fun nextKey nextDescriptor member => safe nextKey nextDescriptor (List.mem_cons_of_mem _ member))

private theorem reachFrame_objectDefineProperties {r R cells A} (away : Away r R A)
    (call : Call W)
    (framed : ∀ f base args, SafeVal A f → SafeVal A base → (∀ v ∈ args, SafeVal A v) →
      ReachFrame G r R cells A (SafeVal A) (call f base args))
    (root : A (.obj objectProto)) (arrayRoot : A (.obj arrayProto))
    (objects : ∀ a : Addr, Runs G r a.region → A (.obj a))
    (intrinsic : ∀ i, A (.obj ⟨0, i⟩)) (args : List Val)
    (safe : ∀ v ∈ args, SafeVal A v) :
    ReachFrame G r R cells A (SafeVal A) (objectDefineProperties call args) := by
  unfold objectDefineProperties
  apply (reachFrame_definitionTarget (nativeErrorsFramed objects intrinsic) "Object.defineProperties target" _ (safe_arg safe 0)).bind
  intro target targetSafe
  apply (reachFrame_definePropertiesKeys away (nativeErrorsFramed objects intrinsic) (args.getD 1 .undef) (safe_arg safe 1)).bind
  intro keys _
  apply (reachFrame_collectDefineProperties away call framed root arrayRoot objects intrinsic
    (args.getD 1 .undef) (safe_arg safe 1) keys).bind
  intro descriptors descriptorsSafe
  exact
    (reachFrame_defineCollectedProperties away (nativeErrorsFramed objects intrinsic) target targetSafe descriptors descriptorsSafe).bind
      fun _ _ => reachFrame_pure r R cells A (args.getD 0 .undef) (safe_arg safe 0)

/-- The descriptor map is fully converted before any target definition, preserving reachability
for descriptor getters and for each sequential target definition. -/
theorem reachFrame_prim_defineProperties {r R cells A} (away : Away r R A) (call : Call W)
    (framed : ∀ f base args, SafeVal A f → SafeVal A base → (∀ v ∈ args, SafeVal A v) →
      ReachFrame G r R cells A (SafeVal A) (call f base args))
    (root : A (.obj objectProto)) (arrayRoot : A (.obj arrayProto))
    (objects : ∀ a : Addr, Runs G r a.region → A (.obj a))
    (intrinsic : ∀ i, A (.obj ⟨0, i⟩)) (args : List Val)
    (safe : ∀ v ∈ args, SafeVal A v) :
    ReachFrame G r R cells A (SafeVal A) (prim call .defineProperties args) := by
  unfold prim
  exact reachFrame_objectDefineProperties away call framed root arrayRoot objects intrinsic args safe

/-- Object and Reflect definition only installs reachable descriptor values and accessor functions. -/
theorem reachFrame_prim_defineProperty {r R cells A} (away : Away r R A) (call : Call W) (reflect : Bool)
    (framed :
      ∀ f base args, SafeVal A f → SafeVal A base → (∀ v ∈ args, SafeVal A v) →
        ReachFrame G r R cells A (SafeVal A) (call f base args))
    (root : A (.obj objectProto)) (arrayRoot : A (.obj arrayProto))
    (objects : ∀ a : Addr, Runs G r a.region → A (.obj a))
    (intrinsic : ∀ i, A (.obj ⟨0, i⟩)) (args : List Val) (safe : ∀ x ∈ args, SafeVal A x) :
    ReachFrame G r R cells A (SafeVal A) (defineProperty call reflect args) := by
  unfold defineProperty
  apply (reachFrame_definitionTarget (nativeErrorsFramed objects intrinsic) _ _ (safe_arg safe 0)).bind
  intro a ha
  apply (reachFrame_toKey r R cells A _).bind
  intro key _
  apply (reachFrame_toDesc away call framed root arrayRoot objects intrinsic _ (safe_arg safe 2)).bind
  intro desc hd
  apply reachFrame_defineOwnWith away ha key desc hd
  · intro why
    cases reflect
    · exact nativeErrorsFramed objects intrinsic .type (.unobserved why)
    · exact reachFrame_pure r R cells A _ (by simp [SafeVal, Val.nodes])
  · intro update edges
    apply (reachFrame_writeObj away a ha update edges).bind
    intro _ _
    apply reachFrame_pure
    cases reflect
    · exact safeVal_obj.2 ha
    · simp [SafeVal, Val.nodes]

private theorem reachFrame_walkPrototype {r R cells A} (away : Away r R A) (target : Addr)
    (parent : Option Addr) (safe : ∀ a ∈ parent, A (.obj a)) :
    ReachFrame G r R cells A (fun _ => True) (walkPrototype target parent : M W Bool) := by
  constructor
  · intro s H C hs _
    have same (a : Addr) (ha : A (.obj a)) : s.objAt a = (s.put r H C).objAt a := by
      have excluded : a.region ≠ r := away.region _ ha
      rw [State.objAt_put, ite_eq_right excluded]
    unfold walkPrototype
    cases parent with
    | none => rfl
    | some a =>
      simp only [Option.bind_some]
      rw [← findOnPrototype_same hs (hs.put away H C) same (prototypeHit target) (safe a rfl)]
      cases answer : findOnPrototype s (prototypeHit target) s.objectCount a with
      | none => rfl
      | some hit => cases hit <;> rfl
  · intro s _ _
    unfold walkPrototype
    cases parent.bind (findOnPrototype s (prototypeHit target) s.objectCount) with
    | none => exact Preserves.refl r R s
    | some hit => cases hit <;> exact Preserves.refl r R s
  · intro s hs _
    unfold walkPrototype
    cases parent.bind (findOnPrototype s (prototypeHit target) s.objectCount) with
    | none => exact ⟨trivial, hs⟩
    | some hit =>
      cases hit
      · exact ⟨trivial, hs⟩
      · exact hs
  · intro s _ _ roots
    unfold walkPrototype
    cases parent.bind (findOnPrototype s (prototypeHit target) s.objectCount) with
    | none => exact roots
    | some hit => cases hit <;> exact roots

theorem reachFrame_chainContains {r R cells A} (away : Away r R A) {target : Addr}
    (ht : A (.obj target)) (parent : Option Addr) (hp : ∀ a ∈ parent, A (.obj a)) :
    ReachFrame G r R cells A (fun _ => True) (chainContains target parent : M W Bool) :=
  (reachFrame_getNonProxyObj away ht).bind fun _ _ => reachFrame_walkPrototype away target parent hp

private theorem reachFrame_setPrototype {r R cells A} (away : Away r R A) {target : Addr}
    (safeTarget : A (.obj target)) (parent : Option Addr) (safeParent : ∀ a ∈ parent, A (.obj a)) :
    ReachFrame G r R cells A (SafeVal A) (setModeledPrototype target parent : M W Val) := by
  unfold setModeledPrototype
  apply (reachFrame_getNonProxyObj away safeTarget).bind
  intro o _
  have keep : ReachFrame G r R cells A (SafeVal A) (pure (.obj target) : M W Val) :=
    reachFrame_pure r R cells A (Val.obj target) (safeVal_obj.2 safeTarget)
  split
  · exact keep
  split
  · exact reachFrame_typeError _
  apply (reachFrame_walkPrototype away target parent safeParent).bind
  intro cyclic _
  split
  · exact reachFrame_typeError _
  · apply (reachFrame_writeObj away target safeTarget _ ?_).bind
    · exact fun _ _ => keep
    · intro old node edge
      simp only [Obj.nodes, List.mem_append] at edge
      rcases edge with ((fromParent | fromProps) | fromCode) | fromRest
      · obtain ⟨a, ha, rfl⟩ := List.mem_map.mp fromParent
        exact Or.inr (safeParent a (by simpa using ha))
      · exact Or.inl (by simp [Obj.nodes, fromProps])
      · exact Or.inl (by simp [Obj.nodes, fromCode])
      · exact Or.inl (by simp only [Obj.nodes, List.mem_append]; exact Or.inr fromRest)

theorem reachFrame_prim_getPrototypeOf {r R cells A} (away : Away r R A) (call : Call W)
    (args : List Val) (safe : ∀ x ∈ args, SafeVal A x) :
    ReachFrame G r R cells A (SafeVal A) (prim call .getPrototypeOf args) := by
  have arg := safe_arg safe 0
  simp only [prim]
  generalize (args.getD 0 .undef) = v at arg ⊢
  cases v <;> simp only [] <;>
    try
      first
      | exact reachFrame_throwErr r R cells A _ _ _
      | exact reachFrame_unknown r R cells A _ _
  case obj a =>
    apply (reachFrame_getNonProxyObj away (safeVal_obj.1 arg)).bind
    intro o ho
    cases h : o.proto with
    | none => exact reachFrame_pure r R cells A Val.null (fun _ hn => by cases hn)
    | some p =>
      simp only [prototypeValue]
      repeat' split
      all_goals first
        | exact reachFrame_pure r R cells A (Val.obj p) (safeVal_obj.2 (ho _ (by simp [Obj.nodes, h])))
        | exact reachFrame_pure _ _ _ _ _ (by simp [SafeVal, Val.nodes])

private theorem descriptorObject_safe {A : HeapNode → Prop} (root : A (.obj objectProto))
    (p : Property) (safe : ∀ n ∈ p.nodes, A n) (shown : Val) (shownSafe : SafeVal A shown) :
    ∀ n ∈ (p.descriptorObject shown).nodes, A n := by
  intro n edge
  cases p <;>
    simp [Property.descriptorObject, Property.enumerable, Property.configurable, Obj.nodes, Property.nodes,
      Val.nodes] at edge
  case data =>
    rcases edge with rfl | edge
    · exact root
    · exact safe n edge
  case accessor =>
    rcases edge with rfl | getter | setter
    · exact root
    · exact safe n (List.mem_append_left _ getter)
    · exact safe n (List.mem_append_right _ setter)
  case named =>
    rcases edge with rfl | edge
    · exact root
    · exact shownSafe n edge
  case unobserved => subst n; exact root

private theorem reachFrame_fromPropertyDescriptor {r R cells A}
    (objects : ∀ a : Addr, Runs G r a.region → A (.obj a)) (root : A (.obj objectProto))
    (found : Option Property) (safe : ∀ p ∈ found, ∀ n ∈ p.nodes, A n) :
    ReachFrame G r R cells A (SafeVal A) (fromPropertyDescriptor found : M W Val) := by
  cases found with
  | none => exact reachFrame_pure r R cells A Val.undef (by simp [SafeVal, Val.nodes])
  | some p =>
    unfold fromPropertyDescriptor
    apply (reachFrame_descriptorDisplay p).bind
    intro shown shownSafe
    exact (reachFrame_alloc _ (descriptorObject_safe root p (safe p rfl) shown shownSafe) objects).bind
      fun a ha => reachFrame_pure r R cells A (Val.obj a) (safeVal_obj.2 ha)

private theorem reachFrame_readStringOwnProperty {r R cells A} (s : JSString) (k : PropertyKey) :
    ReachFrame G r R cells A (fun result =>
      ∀ p, result = some p → ∀ n ∈ p.nodes, A n) (readStringOwnProperty s k : M W (Option Property)) := by
  unfold readStringOwnProperty
  split
  · rename_i value found
    apply (reachFrame_lift value (fun v hv => stringOwn_safe (hv ▸ found))).bind
    intro v hv
    apply reachFrame_pure
    intro p found n edge
    cases found
    exact hv n edge
  · exact reachFrame_pure r R cells A none (by simp)

/-- A fresh descriptor exposes only edges already reachable from the receiver. -/
theorem reachFrame_getOwnPropertyDescriptor {r R cells A} (away : Away r R A)
    (errors : NativeErrorsFramed W G r R cells A)
    (objects : ∀ a : Addr, Runs G r a.region → A (.obj a)) (root : A (.obj objectProto))
    (receiver key : Val) (safe : SafeVal A receiver) :
    ReachFrame G r R cells A (SafeVal A) (getOwnPropertyDescriptor receiver key : M W Val) := by
  cases receiver <;> simp only [getOwnPropertyDescriptor] <;>
    first
    | exact errors .type (.unobserved _)
    | exact reachFrame_unknown r R cells A _ _
    | apply (reachFrame_toKey r R cells A key).bind
  case obj addr =>
    intro k _
    exact (reachFrame_getOwnProperty away (safeVal_obj.1 safe) k).bind fun _ h =>
      reachFrame_fromPropertyDescriptor objects root _ h
  case str s =>
    intro k _
    exact (reachFrame_readStringOwnProperty s k).bind fun _ h =>
      reachFrame_fromPropertyDescriptor objects root _ h
  case host name =>
    intro k _
    exact reachFrame_unknown r R cells A _ _
  all_goals intro k _; exact reachFrame_pure r R cells A Val.undef (by simp [SafeVal, Val.nodes])

theorem reachFrame_hasOwnProperty {r R cells A} (away : Away r R A)
    (errors : NativeErrorsFramed W G r R cells A)
    (receiver key : Val) (safe : SafeVal A receiver) :
    ReachFrame G r R cells A (SafeVal A) (hasOwnProperty receiver key : M W Val) := by
  unfold hasOwnProperty
  apply (reachFrame_toKey r R cells A key).bind
  intro k _
  cases receiver
  case obj addr =>
    apply (reachFrame_getOwnProperty away (safeVal_obj.1 safe) k).bind
    intro found _
    exact reachFrame_pure r R cells A (Val.bool found.isSome) (by simp [SafeVal, Val.nodes])
  all_goals first
    | exact errors .type (.unobserved _)
    | exact reachFrame_unknown r R cells A _ _
    | exact reachFrame_pure r R cells A _ (by simp [SafeVal, Val.nodes])

theorem reachFrame_objectHasOwn {r R cells A} (away : Away r R A)
    (errors : NativeErrorsFramed W G r R cells A)
    (receiver key : Val) (safe : SafeVal A receiver) :
    ReachFrame G r R cells A (SafeVal A) (objectHasOwn receiver key : M W Val) := by
  unfold objectHasOwn
  split
  · exact errors .type (.unobserved _)
  · exact reachFrame_hasOwnProperty away errors receiver key safe

private theorem reachFrame_ownDescriptorEntries {r R cells A}
    (objects : ∀ a : Addr, Runs G r a.region → A (.obj a)) (root : A (.obj objectProto))
    (read : PropertyKey → M W (Option Property))
    (safeRead : ∀ key, ReachFrame G r R cells A
      (fun found => ∀ p, found = some p → ∀ n ∈ p.nodes, A n) (read key))
    (keys : List PropertyKey) :
    ReachFrame G r R cells A (fun entries => ∀ entry ∈ entries, ∀ n ∈ entry.2.nodes, A n)
      (ownDescriptorEntries read keys) := by
  induction keys with
  | nil => exact reachFrame_pure r R cells A [] (by simp)
  | cons key rest ih =>
    unfold ownDescriptorEntries
    apply (safeRead key).bind
    intro found safe
    cases found with
    | none => exact ih
    | some property =>
      have propSafe : ∀ p ∈ some property, ∀ n ∈ p.nodes, A n := fun p h => safe p h
      apply (reachFrame_fromPropertyDescriptor objects root (some property) propSafe).bind
      intro descriptor descriptorSafe
      apply ih.bind
      intro tail tailSafe
      apply reachFrame_pure
      intro entry member n edge
      simp only [List.mem_cons] at member
      rcases member with rfl | member
      · exact descriptorSafe n edge
      · exact tailSafe entry member n edge

/-- The result and its descriptor objects contain only accessible heap edges. -/
theorem reachFrame_getOwnPropertyDescriptors {r R cells A} (away : Away r R A)
    (errors : NativeErrorsFramed W G r R cells A)
    (objects : ∀ a : Addr, Runs G r a.region → A (.obj a)) (root : A (.obj objectProto))
    (receiver : Val) (safe : SafeVal A receiver) :
    ReachFrame G r R cells A (SafeVal A) (getOwnPropertyDescriptors receiver : M W Val) := by
  have prepare : ReachFrame G r R cells A
      (fun props => ∀ entry ∈ props, ∀ n ∈ entry.2.nodes, A n)
      (ownDescriptors receiver : M W (List (PropertyKey × Property))) := by
    cases receiver <;> simp only [ownDescriptors] <;>
      try
        first
        | exact errors .type (.unobserved _)
        | exact reachFrame_unknown r R cells A _ _
        | exact reachFrame_pure r R cells A [] (by simp)
    case obj a =>
      apply (reachFrame_ownKeys away (.obj a) safe).bind
      intro keys _
      exact reachFrame_ownDescriptorEntries objects root (readOwnProperty a)
        (reachFrame_readOwnProperty away (safeVal_obj.1 safe)) keys
    case str s =>
      exact reachFrame_ownDescriptorEntries objects root (readStringOwnProperty s)
        (reachFrame_readStringOwnProperty s) _
  unfold getOwnPropertyDescriptors
  apply prepare.bind
  intro props h
  have edges : ∀ n ∈ ({ proto := some objectProto, props } : Obj).nodes, A n := by
    intro n edge
    simp [Obj.nodes] at edge
    rcases edge with rfl | ⟨key, property, member, node⟩
    · exact root
    · exact h (key, property) member n node
  exact (reachFrame_alloc _ edges objects).bind fun a ha =>
    reachFrame_pure r R cells A (Val.obj a) (safeVal_obj.2 ha)

private theorem reachFrame_prototypeArg {r R cells A} (v : Val) (safe : SafeVal A v) :
    ReachFrame G r R cells A (fun parent => ∀ a ∈ parent, A (.obj a))
      (match v with
        | .null => pure none
        | v => some <$> requireObj "object prototype" v :
        M W (Option Addr)) := by
  have require :=
    (reachFrame_requireObj (W := W) (G := G) (r := r) (R := R) (cells := cells) "object prototype" v
          safe).bind
      (fun a ha =>
        reachFrame_pure r R cells A (P := fun parent => ∀ p ∈ parent, A (.obj p)) (some a)
          (fun p hp => by
            cases hp; exact ha))
  cases v
  case null => exact reachFrame_pure r R cells A none (fun _ h => by cases h)
  all_goals exact require

/-- A prototype update checks the actual accessible chain for a cycle before installing its edge. -/
theorem reachFrame_prim_setPrototypeOf {r R cells A} (away : Away r R A) (call : Call W)
    (args : List Val) (safe : ∀ x ∈ args, SafeVal A x) :
    ReachFrame G r R cells A (SafeVal A) (prim call .setPrototypeOf args) := by
  have base := safe_arg safe 0
  simp only [prim]
  generalize args.getD 0 .undef = v at base ⊢
  let finish (parent : Option Addr) : M W Val :=
    match v with
    | .obj target => setModeledPrototype target parent
    | .host name => unknown s!"host value {name} is inspected"
    | .error .. => unknown "an engine error is inspected"
    | v => pure v
  have framed (parent : Option Addr) (hp : ∀ a ∈ parent, A (.obj a)) :
    ReachFrame G r R cells A (SafeVal A) (finish parent) := by
    cases v
    case obj a => exact reachFrame_setPrototype away (safeVal_obj.1 base) parent hp
    case host name => exact reachFrame_unknown r R cells A _ _
    case error kind msg => exact reachFrame_unknown r R cells A _ _
    all_goals exact reachFrame_pure r R cells A _ base
  have hp := safe_arg safe 1
  generalize (args.getD 1 .undef) = p at hp ⊢
  have update := (reachFrame_prototypeArg p hp).bind framed
  cases v
  case undef => exact reachFrame_throwErr r R cells A _ _ _
  case null => exact reachFrame_throwErr r R cells A _ _ _
  all_goals cases p <;> exact update

end CoreJS

end
