module

public import EsmSplit.CoreJS.AsyncPrefixFrame
public import EsmSplit.CoreJS.BindingFrame
public import EsmSplit.CoreJS.HostFrame
public import EsmSplit.CoreJS.Request.Property

@[expose] public section

/-! # Frames for call and constructor dispatch

A nested invocation changes its supplied capture cells. The same closed heap
envelope remains valid when those captures are already accessible. Arguments
and results preserve their reachability through handle publication and lookup.

Fuel-indexed calls reduce to the actual smaller evaluator steps. The call and
constructor lemmas state those steps as separate premises for their caller.
-/

namespace CoreJS

variable {W : World} {α β : Type}

/-- The graph envelope does not change when a nested call substitutes its lexical capabilities. -/
theorem ReachFrame.withCells {r R inside outside A P} {m : M W α} (hf : ReachFrame G r R inside A P m)
    (roots : ∀ a, some a ∈ inside → A (.cell a)) : ReachFrame G r R outside A P m := by
  constructor
  · intro s H C hs hr
    exact hf.replace s H C (hs.withCells roots) hr
  · intro s hs hr
    exact hf.preserves s (hs.withCells roots) hr
  · intro s hs hr
    have result := hf.accessible s (hs.withCells roots) hr
    cases h : m s <;> rw [h] at result
    · exact ⟨result.1, result.2.withCells hs.supplied⟩
    · exact ⟨result.1, result.2.withCells hs.supplied⟩
    · exact result.withCells hs.supplied
    · exact trivial
    · exact trivial

def CallFramed (G : Nat → Prop) (r : Nat) (R : Addr → Prop) (cells : List (Option Addr)) (A : HeapNode → Prop)
    (call : Call W) : Prop :=
  ∀ f this args,
    SafeVal A f →
      SafeVal A this →
      (∀ arg ∈ args, SafeVal A arg) → ReachFrame G r R cells A (SafeVal A) (call f this args)

/-- Invoke a reachable callable with a reachable receiver and arguments. -/
theorem perform_call {r R cells A} (call : Call W) (construct : Val → List Val → M W Val) (code)
    (hf : CallFramed G r R cells A call) (f this : WVal) (args : List WVal) :
    ReachFrame G r R cells A (fun _ => True)
      (perform call construct code cells (.call f this args)) :=
  (reachFrame_fromW r R cells A f).bind fun callee hc =>
    (reachFrame_fromW r R cells A this).bind fun receiver hr =>
      (reachFrame_fromWList r R cells A args).bind fun vs hv =>
        (hf callee receiver vs hc hr hv).bind fun v safe =>
          (reachFrame_toW r R cells A v safe).bind fun w _ =>
            reachFrame_pure r R cells A (Told.value w) trivial

/-- Invoke a reachable constructor with reachable arguments. -/
theorem perform_construct {r R cells A} (call : Call W) (construct : Val → List Val → M W Val)
    (code)
    (hf :
      ∀ f args,
        SafeVal A f →
          (∀ arg ∈ args, SafeVal A arg) → ReachFrame G r R cells A (SafeVal A) (construct f args))
    (f : WVal) (args : List WVal) :
    ReachFrame G r R cells A (fun _ => True)
      (perform call construct code cells (.construct f args)) :=
  (reachFrame_fromW r R cells A f).bind fun callee hc =>
    (reachFrame_fromWList r R cells A args).bind fun vs hv =>
      (hf callee vs hc hv).bind fun v safe =>
        (reachFrame_toW r R cells A v safe).bind fun w _ =>
          reachFrame_pure r R cells A (Told.value w) trivial

private theorem env_cells_safe {A : HeapNode → Prop} {env} (h : Env.Safe A env)
    {names : List Name} {a : Addr} (hmem : some a ∈ names.map (env.vars.lookup ·)) :
    A (.cell a) := by
  obtain ⟨name, _, hl⟩ := List.mem_map.mp hmem
  exact Env.Safe.lookup h hl

private theorem opaque_cells_safe {A : HeapNode → Prop} {code part cells ctor}
    (h : ∀ node ∈ Code.nodes (.opaque code part cells ctor), A node) {a : Addr}
    (ha : some a ∈ cells) : A (.cell a) :=
  h _ (List.mem_filterMap.mpr ⟨some a, ha, rfl⟩)

private theorem reachFrame_invokesOpaque {r R cells A n}
    (conversation :
      ∀ code inner told,
        (∀ a, some a ∈ inner → A (.cell a)) →
          ReachFrame G r R inner A (SafeVal A) (converse n code inner told : M W Val))
    (callee this : Val) (args : List Val) (hc : SafeVal A callee) (ht : SafeVal A this)
    (ha : ∀ a ∈ args, SafeVal A a) (code part : Nat) (inner : List (Option Addr))
    (roots : ∀ a, some a ∈ inner → A (.cell a)) (isNew : Bool) :
    ReachFrame G r R cells A (SafeVal A)
      (do
        converse n code inner (.run code part (← toW callee) (← toW this) (← args.mapM toW) isNew) :
        M W Val) := by
  apply (reachFrame_toW r R cells A callee hc).bind
  intro f _
  apply (reachFrame_toW r R cells A this ht).bind
  intro receiver _
  apply (reachFrame_toWList args ha).bind
  intro argv _
  exact (conversation code inner (.run code part f receiver argv isNew) roots).withCells roots

private theorem regexpWordReplaceEligible_put {r R A} (away : Away r R A)
    (regexpRoot : A (.obj regexpProto)) (s : State W) (H : Array Obj) (C : Array Binding)
    (name : String) (this : Val) (args : List Val) (safe : ∀ v ∈ args, SafeVal A v) :
    regexpWordReplaceEligible (s.put r H C) name this args = regexpWordReplaceEligible s name this args := by
  unfold regexpWordReplaceEligible
  cases this with
  | str text =>
    cases args with
    | nil => rfl
    | cons search rest =>
      cases search with
      | obj a =>
        cases rest with
        | nil => rfl
        | cons replacement tail =>
          cases replacement with
          | str literal =>
            have searchRoot : A (.obj a) :=
              (safeVal_obj).mp (safe (.obj a) (by simp))
            have searchAway : a.region ≠ r := by
              simpa [HeapNode.addr] using away.region (.obj a) searchRoot
            have regexpAway : regexpProto.region ≠ r := by
              simpa [HeapNode.addr] using away.region (.obj regexpProto) regexpRoot
            simp [State.objAt_put, searchAway, regexpAway]
          | _ => rfl
      | _ => rfl
  | _ => rfl

private theorem reachFrame_startGenerator {r R cells A} (away : Away r R A)
    (outside : ∀ a : Addr, Runs G r a.region → A (.obj a)) {callee : Addr} (hc : A (.obj callee))
    {this : Val} (ht : SafeVal A this) {args : List Val} (ha : ∀ a ∈ args, SafeVal A a) :
    ReachFrame G r R cells A (SafeVal A) (startGenerator callee this args : M W Val) := by
  unfold startGenerator
  apply (reachFrame_getNonProxyObj away hc).bind
  intro f nodes
  split
  · rename_i proto writable enumerable configurable found
    have hp : A (.obj proto) := nodes _ (by
      simp only [Obj.nodes, List.mem_append, List.mem_flatMap]
      exact Or.inl (Or.inl (Or.inr ⟨_, lookup_mem found, by simp [Property.nodes, Val.nodes]⟩)))
    refine (reachFrame_alloc _ ?_ outside).bind fun a fresh => reachFrame_pure r R cells A _ (safeVal_obj.2 fresh)
    intro node mem
    simp only [Obj.nodes, Obj.internalNodes, Obj.setData, Obj.mapData, Obj.mapValueCursor, Obj.proxy, Obj.generator,
      ObjKind.setData?, ObjKind.mapData?, ObjKind.mapValueCursor?, ObjKind.proxy?, ObjKind.generator?, ObjKind.promise?, SuspendedStart.nodes, List.mem_append, List.mem_flatMap,
      Option.toList_some, Option.toList_none, List.mem_cons, List.not_mem_nil,
      List.flatMap_cons, List.flatMap_nil, List.append_nil, List.map_cons, List.map_nil] at mem
    rcases mem with (protoNode | absurd) | absurd | calleeNode | thisNode | ⟨arg, argMem, argNode⟩
    · rw [protoNode]; exact hp
    · exact absurd.elim
    · exact absurd.elim
    · rw [calleeNode]; exact hc
    · exact ht _ thisNode
    · exact ha arg argMem _ argNode
  · exact reachFrame_unknown r R cells A _ _

private theorem programGenerator_put {r R A} (away : Away r R A) {this : Val} (ht : SafeVal A this)
    {s : State W} {H : Array Obj} {C : Array Binding} :
    (s.put r H C).programGenerator this = s.programGenerator this := by
  cases this with
  | obj a =>
    have har : a.region ≠ r := away.region _ (safeVal_obj.1 ht)
    simp only [State.programGenerator, State.objAt_put, ite_eq_right har]
  | _ => rfl

private theorem hostAnswers_put {r R A} (away : Away r R A)
    (regexpRoot : A (.obj regexpProto)) (s : State W) (H : Array Obj) (C : Array Binding)
    (name : String) (this : Val) (args : List Val) (safe : ∀ v ∈ args, SafeVal A v) :
    hostAnswers (s.put r H C) name this args = hostAnswers s name this args := by
  have head : SafeVal A (args.headD .undef) := by
    cases args with
    | nil => simp [SafeVal, Val.nodes]
    | cons arg _ => exact safe arg (by simp)
  unfold hostAnswers
  rw [objectIdentityEligible_put away s H C _ head, regexpWordReplaceEligible_put away regexpRoot s H C name this args safe,
    weakMapToStringEligible_put (away.region (.obj regexpProto) regexpRoot)]

private def hostWorldCall {W : World}
    (converse : Nat → List (Option Addr) → Told → M W Val) (name : String) (this : Val) (args : List Val) :
    M W Val := do
  let receiver ← toW this
  let argv ← args.mapM toW
  converse hostCode [] (.host name receiver argv false)

private theorem reachFrame_hostWorldCall {r R cells A n}
    (conversation :
      ∀ code inner told,
        (∀ a, some a ∈ inner → A (.cell a)) →
          ReachFrame G r R inner A (SafeVal A) (converse n code inner told : M W Val))
    (name : String) (this : Val) (args : List Val) (ht : SafeVal A this) (ha : ∀ a ∈ args, SafeVal A a) :
    ReachFrame G r R cells A (SafeVal A) (hostWorldCall (W := W) (converse n) name this args : M W Val) := by
  have roots : ∀ a, some a ∈ ([] : List (Option Addr)) → A (.cell a) := by simp
  unfold hostWorldCall
  apply (reachFrame_toW r R cells A this ht).bind
  intro receiver _
  apply (reachFrame_toWList args ha).bind
  intro argv _
  exact (conversation hostCode [] (.host name receiver argv false) roots).withCells roots

/-- A modeled intrinsic, a host step, or a conversation that hands the world the receiver and arguments. -/
private theorem reachFrame_hostInvoke {r R cells A n} (away : Away r R A)
    (errors : NativeErrorsFramed W G r R cells A)
    (outside : ∀ a : Addr, Runs G r a.region → A (.obj a))
    (objectRoot : A (.obj objectProto)) (arrayRoot : A (.obj arrayProto))
    (regexpRoot : A (.obj regexpProto))
    (conversation :
      ∀ code inner told,
        (∀ a, some a ∈ inner → A (.cell a)) →
          ReachFrame G r R inner A (SafeVal A) (converse n code inner told : M W Val))
    (name : String) (this : Val) (args : List Val) (ht : SafeVal A this) (ha : ∀ a ∈ args, SafeVal A a) :
    ReachFrame G r R cells A (SafeVal A) (hostInvoke (fun run => run) (converse n) name this args : M W Val) := by
  have head : SafeVal A (args.headD .undef) := by
    cases args with
    | nil => simp [SafeVal, Val.nodes]
    | cons source rest => exact ha source (by simp)
  unfold hostInvoke
  split
  · exact reachFrame_getOwnPropertyDescriptors away errors outside objectRoot _ head
  split
  · exact reachFrame_objectHasOwn away errors _ _ head
  split
  · exact reachFrame_collectionCall r R cells A errors _ this args away ht ha
  simp only [getState, bind]
  let worldCall := hostWorldCall (W := W) (converse n) name this args
  have hostFrame := reachFrame_hostCall (W := W) r R cells A errors name this args
    (fun ha => reachFrame_defaultProxyTarget away ha "ownKeys") outside arrayRoot regexpRoot away ht ha
  have worldFrame := reachFrame_hostWorldCall (cells := cells) conversation name this args ht ha
  have answersPut (s : State W) (H : Array Obj) (C : Array Binding) :
      hostAnswers (s.put r H C) name this args = hostAnswers s name this args :=
    hostAnswers_put away regexpRoot s H C name this args ha
  have answered : ReachFrame G r R cells A (SafeVal A) (fun s =>
      (if hostAnswers s name this args then hostCall name this args else worldCall) s) := by
    constructor
    · intro s H C hs hr
      rw [answersPut s H C]
      by_cases h : hostAnswers s name this args = true
      · rw [ite_eq_left h]
        exact hostFrame.replace s H C hs hr
      · rw [ite_eq_right h]
        exact worldFrame.replace s H C hs hr
    · intro s hs hr
      by_cases h : hostAnswers s name this args = true
      · rw [ite_eq_left h]
        exact hostFrame.preserves s hs hr
      · rw [ite_eq_right h]
        exact worldFrame.preserves s hs hr
    · intro s hs hr
      by_cases h : hostAnswers s name this args = true
      · rw [ite_eq_left h]
        exact hostFrame.accessible s hs hr
      · rw [ite_eq_right h]
        exact worldFrame.accessible s hs hr
  have stop := reachFrame_unknown (W := W) (G := G) (α := Val) r R cells A (SafeVal A)
    "resuming a generator requires suspension semantics"
  have resumesPut (s : State W) (H : Array Obj) (C : Array Binding) :
      ((s.put r H C).programGenerator this && IntrinsicName.resumesGenerator name) =
        (s.programGenerator this && IntrinsicName.resumesGenerator name) := by
    rw [programGenerator_put away ht]
  change ReachFrame G r R cells A (SafeVal A) (fun s =>
    (if (s.programGenerator this && IntrinsicName.resumesGenerator name) then
        unknown "resuming a generator requires suspension semantics"
      else (if hostAnswers s name this args then hostCall name this args else worldCall)) s)
  constructor
  · intro s H C hs hr
    rw [resumesPut s H C]
    cases h : (s.programGenerator this && IntrinsicName.resumesGenerator name)
    · simpa only [Bool.false_eq_true, ↓reduceIte] using answered.replace s H C hs hr
    · simpa only [↓reduceIte] using stop.replace s H C hs hr
  · intro s hs hr
    cases h : (s.programGenerator this && IntrinsicName.resumesGenerator name)
    · simpa only [Bool.false_eq_true, ↓reduceIte] using answered.preserves s hs hr
    · simpa only [↓reduceIte] using stop.preserves s hs hr
  · intro s hs hr
    cases h : (s.programGenerator this && IntrinsicName.resumesGenerator name)
    · simpa only [Bool.false_eq_true, ↓reduceIte] using answered.accessible s hs hr
    · simpa only [↓reduceIte] using stop.accessible s hs hr

/-- `new` of a host value: a conversation that hands the world the new target and the arguments. -/
private theorem reachFrame_hostNew {r R cells A n}
    (conversation :
      ∀ code inner told,
        (∀ a, some a ∈ inner → A (.cell a)) →
          ReachFrame G r R inner A (SafeVal A) (converse n code inner told : M W Val))
    (name : String) (target : Val) (args : List Val) (ht : SafeVal A target) (ha : ∀ a ∈ args, SafeVal A a) :
    ReachFrame G r R cells A (SafeVal A) (hostNew (converse n) name target args : M W Val) := by
  have roots : ∀ a, some a ∈ ([] : List (Option Addr)) → A (.cell a) := by simp
  have safe : SafeVal A (hostNewTarget W.errorRealm name target) := by
    unfold hostNewTarget
    split
    · simp [SafeVal, Val.nodes]
    · exact ht
  apply (reachFrame_toW r R cells A _ safe).bind
  intro receiver _
  apply (reachFrame_toWList args ha).bind
  intro argv _
  apply ((conversation hostCode [] (.host name receiver argv true) roots).withCells roots).bind
  intro result hs
  unfold hostConstructed
  cases result <;>
    first
    | exact reachFrame_pure r R cells A _ hs
    | exact reachFrame_unknown r R cells A _ _

private theorem objectCode_safe {A : HeapNode → Prop} {o : Obj} (safe : ∀ n ∈ o.nodes, A n)
    {code : Code} (hc : o.code = some code) : ∀ n ∈ code.nodes, A n := fun node hn =>
  safe node
    (List.mem_append_left _
      (List.mem_append_right _ (List.mem_flatMap.mpr ⟨code, by simp [hc], hn⟩)))

private theorem reachFrame_proxyCallTarget {r R cells A} (away : Away r R A)
    (callee : Val) (safe : SafeVal A callee) :
    ReachFrame G r R cells A (SafeVal A) (proxyCallTarget callee : M W Val) := by
  unfold proxyCallTarget
  apply (reachFrame_proxyOf away callee safe).bind
  intro slot hs
  cases slot with
  | none => exact reachFrame_pure r R cells A callee safe
  | some proxy =>
    obtain ⟨target, handler⟩ := hs proxy rfl
    dsimp only
    split
    · exact reachFrame_typeError _
    apply (reachFrame_lookupProp away handler (.str "apply")).bind
    intro _
    intro _
    split <;> first
      | exact reachFrame_pure r R cells A (Val.obj proxy.target) (safeVal_obj.2 target)
      | exact reachFrame_unknown r R cells A _ _

private theorem reachFrame_readProxyKeys {r R cells A} (away : Away r R A)
    {call : Call W} (framed : CallFramed G r R cells A call) {source : Addr}
    (root : A (.obj source)) (count index : Nat) :
    ReachFrame G r R cells A (fun _ => True) (readProxyKeys call source count index) := by
  induction count generalizing index with
  | zero => exact reachFrame_pure r R cells A _ trivial
  | succ count next =>
    simp only [readProxyKeys]
    apply (reachFrame_getFrom away call framed root _ (safeVal_obj.2 root) _).bind
    intro value _
    split
    all_goals first
      | exact reachFrame_typeError _
      | apply (reachFrame_toKey r R cells A _).bind
        intro key _
        apply (next (index + 1)).bind
        intro keys _
        exact reachFrame_pure r R cells A (key :: keys) trivial

private theorem reachFrame_activeProxyKeys {r R cells A} (away : Away r R A)
    {call : Call W} (framed : CallFramed G r R cells A call) {target : Addr}
    (root : A (.obj target)) (result : Val) (safe : SafeVal A result) :
    ReachFrame G r R cells A (fun _ => True) (activeProxyKeys call target result) := by
  unfold activeProxyKeys
  apply (reachFrame_requireObj _ result safe).bind
  intro source hs
  apply (reachFrame_getFrom away call framed hs result safe (.str "length")).bind
  intro length _
  apply (reachFrame_lift (P := fun _ => True) (proxyKeyCount length) (fun _ _ => trivial)).bind
  intro count _
  apply (reachFrame_readProxyKeys away framed hs count 0).bind
  intro keys _
  split
  · exact reachFrame_typeError _
  exact (reachFrame_getNonProxyObj away root).bind fun _ _ => reachFrame_lift _ (fun _ _ => trivial)

/-- The receiver lookup observes only its own reachable address. Reading
the tag then uses the ordinary property frame, including getter effects. -/
theorem reachFrame_withArgumentsTag {r R cells A} (away : Away r R A)
    (call : Call W) (framed : CallFramed G r R cells A call) (callee this : Val)
    (safe : SafeVal A this) (fallback : M W Val)
    (regular : ReachFrame G r R cells A (SafeVal A) fallback) :
    ReachFrame G r R cells A (SafeVal A) (withArgumentsTag call callee this fallback) := by
  unfold withArgumentsTag
  split
  · have inspect : ReachFrame G r R cells A (fun result => ∀ a, result = some a → A (.obj a))
        (fun s => .ok (strictArgumentsReceiver s this) s : M W (Option Addr)) := by
      constructor
      · intro s H C _ _
        change Res.ok (strictArgumentsReceiver (s.put r H C) this) (s.put r H C) =
          Res.ok (strictArgumentsReceiver s this) (s.put r H C)
        cases this <;> try rfl
        case obj a =>
          have ne : a.region ≠ r := away.region _ (safeVal_obj.mp safe)
          simp [strictArgumentsReceiver, State.objAt_put, ne]
      · intro s _ _
        exact Preserves.refl r R s
      · intro s hs _
        refine ⟨fun a h => ?_, hs⟩
        cases this with
        | obj address =>
          change (if (s.objAt address).any (·.strictArguments) then some address else none) = some a at h
          split at h
          · cases h
            exact safeVal_obj.mp safe
          · contradiction
        | _ => contradiction
    apply inspect.bind
    intro result reachable
    cases result with
    | none => exact regular
    | some a =>
      apply (reachFrame_getFrom away call framed (reachable a rfl) this safe _).bind
      intro tag _
      cases tag <;> first
        | exact reachFrame_pure r R cells A _ (by simp [SafeVal, Val.nodes])
        | exact reachFrame_unknown r R cells A _ _
  · exact regular

private theorem reachFrame_withKeyReflection {r R cells A} (away : Away r R A)
    (errors : NativeErrorsFramed W G r R cells A)
    (arrayRoot : A (.obj arrayProto)) (outside : ∀ a : Addr, Runs G r a.region → A (.obj a))
    (call : Call W) (framed : CallFramed G r R cells A call) (callee target : Val)
    (safe : SafeVal A target) (fallback : M W Val)
    (regular : ReachFrame G r R cells A (SafeVal A) fallback) :
    ReachFrame G r R cells A (SafeVal A) (withKeyReflection call callee target fallback) := by
  cases callee <;> simp only [withKeyReflection] <;> try exact regular
  split
  · rename_i kind _
    apply (reachFrame_proxyOf away target safe).bind
    intro slot hs
    cases slot with
    | none => exact regular
    | some proxy =>
      obtain ⟨underlying, handler⟩ := hs proxy rfl
      have keys : ReachFrame G r R cells A (fun _ => True) (proxyOwnKeys call proxy) := by
        unfold proxyOwnKeys
        apply (reachFrame_getFrom away call framed handler (.obj proxy.handler)
          (safeVal_obj.2 handler) (.str "ownKeys")).bind
        intro trap ht
        have active := (framed trap (.obj proxy.handler) [.obj proxy.target] ht (safeVal_obj.2 handler)
          (by simp [safeVal_obj, underlying])).bind (reachFrame_activeProxyKeys away framed underlying)
        cases trap <;> first
          | exact reachFrame_ownKeys away (.obj proxy.target) (safeVal_obj.2 underlying)
          | exact active
      apply keys.bind
      intro snapshot _
      apply reachFrame_constructArray arrayRoot errors (fun o ho => reachFrame_alloc o ho outside)
      intro value mem
      obtain ⟨key, _, eq⟩ := List.mem_filterMap.mp mem
      cases kind <;> cases key <;> simp [OwnKeyKind.value, PropertyKey.symbolValue?] at eq
      all_goals subst value; simp [SafeVal, Val.nodes]
  · exact regular

/-- Frame ordinary dispatch independently of the runner for local, non-opaque bodies. -/
theorem dispatchCall_reachFrame {r R cells A n} (away : Away r R A)
    (errors : NativeErrorsFramed W G r R cells A)
    (objectRoot : A (.obj objectProto)) (arrayRoot : A (.obj arrayProto))
    (regexpRoot : A (.obj regexpProto))
    (outside : ∀ a : Addr, Runs G r a.region → A (.obj a))
    (conversation :
      ∀ code inner told,
        (∀ a, some a ∈ inner → A (.cell a)) →
          ReachFrame G r R inner A (SafeVal A) (converse n code inner told : M W Val))
    (localBody : Func → Env → Val → List Val → M W Val)
    (run : ∀ f closed this args, Env.Safe A closed → SafeVal A this →
      (∀ a ∈ args, SafeVal A a) →
      ReachFrame G r R cells A (SafeVal A) (localBody f closed this args)) :
    CallFramed G r R cells A (dispatchCall (fun x => x) localBody (converse n)) := by
  intro callee this args hc ht ha
  simp only [dispatchCall, dispatchCallWithDeferred]
  apply (reachFrame_proxyCallTarget away callee hc).bind
  intro callable hc
  cases callable
  case host name => exact reachFrame_hostInvoke away errors outside objectRoot arrayRoot regexpRoot conversation name this args ht ha
  case obj a =>
    apply (reachFrame_getNonProxyObj away (safeVal_obj.1 hc)).bind
    intro obj safe
    cases kind : obj.code with
    | none => exact errors .type "not a function"
    | some code =>
      have caps := objectCode_safe safe kind
      cases code with
      | derived
      | derivedFields
      | derivedBody =>
        exact errors .type "class constructor cannot be invoked without 'new'"
      | host name => exact reachFrame_hostInvoke away errors outside objectRoot arrayRoot regexpRoot conversation name this args ht ha
      | «opaque» code part inner _ =>
        exact
          reachFrame_invokesOpaque conversation _ _ _ hc ht ha code part inner
            (fun a h => opaque_cells_safe caps h) false
      | awaitResume | awaitContinuation => exact reachFrame_unknown r R cells A _ _
      | closure f closed fields =>
        simp only []
        split
        · exact errors .type "class constructor cannot be invoked without 'new'"
        · cases h : f.opaqueBody with
          | none => exact run f closed this args caps ht ha
          | some body =>
            rcases body with ⟨code, part, free, invocation⟩
            cases invocation with
            | refused reason => exact reachFrame_unknown r R cells A _ _
            | suspended => exact reachFrame_startGenerator away outside (safeVal_obj.1 hc) ht ha
            | world =>
              have safeThis : SafeVal A (if f.kind.isArrow then closed.this else this) := by
                split
                · exact Env.Safe.this caps
                · exact ht
              exact
                reachFrame_invokesOpaque conversation _ _ _ hc safeThis ha code part _
                  (fun _ mem => env_cells_safe caps mem) false
  all_goals exact errors .type "not a function"

theorem AsyncPrefix.resolveObject_reachFrame {r R cells A} (away : Away r R A)
    (errors : NativeErrorsFramed W G r R cells A) {call : Call W}
    (framed : CallFramed G r R cells A call)
    (primitive : ∀ op args, (∀ value ∈ args, SafeVal A value) →
      ReachFrame G r R cells A (SafeVal A) (prim call op args)) :
    ObjectFramed G r R cells A call := by
  intro promise source hp hs
  have read : ReachFrame G r R cells A (SafeVal A)
      (if promise == source then Error.raiseType "Chaining cycle detected for promise #<Promise>"
        else getFrom call source (.obj source) (.str "then")) := by
    split
    · exact errors .type _
    · exact reachFrame_getFrom away call framed hs _ (safeVal_obj.2 hs) _
  unfold resolveObject
  apply read.attempt.bind
  intro result safe
  cases result with
  | error => exact settle_reachFrame away hp safe true
  | ok then_ =>
    apply (primitive _ _ ?_).bind
    · exact fun _ _ => reachFrame_pure _ _ _ _ _ (safeVal_obj.2 hp)
    · intro v hv
      simp only [List.mem_cons, List.not_mem_nil, or_false] at hv
      rcases hv with rfl | rfl | rfl
      · exact safeVal_obj.2 hp
      · exact safeVal_obj.2 hs
      · exact safe

theorem callFn_reachFrame_of_steps {r R cells A n} (away : Away r R A)
    (errors : NativeErrorsFramed W G r R cells A)
    (prev : CallFramed G r R cells A (callFn n : Call W))
    (promiseRoot : A (.obj promiseProto)) (objectRoot : A (.obj objectProto))
    (arrayRoot : A (.obj arrayProto))
    (regexpRoot : A (.obj regexpProto))
    (outside : ∀ a : Addr, Runs G r a.region → A (.obj a))
    (conversation :
      ∀ code inner told,
        (∀ a, some a ∈ inner → A (.cell a)) →
          ReachFrame G r R inner A (SafeVal A) (converse n code inner told : M W Val))
    (reflectGet :
      ∀ args, (∀ value ∈ args, SafeVal A value) →
        ReachFrame G r R cells A (SafeVal A)
          (reflectedGetWith (W := W) (m := M W) (fun run => run) (callFn (W := W) n) args))
    (reflectSet :
      ∀ args, (∀ value ∈ args, SafeVal A value) →
        ReachFrame G r R cells A (SafeVal A)
          (reflectedSetWith (W := W) (m := M W) (fun run => run) (callFn (W := W) n) args))
    (primitive :
      ∀ op args, (∀ value ∈ args, SafeVal A value) →
        ReachFrame G r R cells A (SafeVal A)
          (prim (W := W) (callFn (W := W) n) op args))
    (run :
      ∀ f closed this args,
        Env.Safe A closed →
          SafeVal A this →
          (∀ a ∈ args, SafeVal A a) →
          ReachFrame G r R cells A (SafeVal A)
            (do
              let env ← enterFunction f closed this args
              Flow.functionResult (← execStmts n env f.body) : M W Val))
    (runAsync :
      AsyncPrefix.ObjectFramed G r R cells A (callFn n : Call W) →
      ∀ f closed this args promise,
        Env.Safe A closed →
          SafeVal A this →
          (∀ a ∈ args, SafeVal A a) →
          A (.obj promise) →
          ReachFrame G r R cells A (fun result => ∀ value, result = some value → SafeVal A value)
            (do runAsyncBody (callFn n) (execStmts n) promise (← enterFunction f closed this args) f.body : M W (Option Val))) :
    CallFramed G r R cells A (callFn (n + 1) : Call W) := by
  intro callee this args hc ht ha
  by_cases reflectedGet : callee = .host IntrinsicName.reflectGet
  · subst callee
    exact reflectGet args ha
  by_cases reflectedSet : callee = .host IntrinsicName.reflectSet
  · subst callee
    exact reflectSet args ha
  by_cases native : callee = .host Object.definePropertiesHandle
  · subst callee
    exact primitive .defineProperties args ha
  by_cases reflected : callee = .host IntrinsicName.reflectDefineProperty
  · subst callee
    exact primitive .reflectDefineProperty args ha
  by_cases define : callee = .host Object.definePropertyHandle
  · subst callee
    exact primitive .defineProperty args ha
  by_cases read : callee = .host IntrinsicName.objectGetOwnPropertyDescriptor
  · subst callee
    exact primitive .getOwnPropertyDescriptor args ha
  have regular : callFn (W := W) (n + 1) callee this args =
      withArgumentsTag (callFn n) callee this
        (withKeyReflection (callFn n) callee (args.headD .undef)
          (dispatchCall (fun run => run) (runLocalCall (callFn n) (execStmts n)) (converse n) callee this args)) := by
    cases callee with
    | host name =>
      have notReflectGet : name ≠ IntrinsicName.reflectGet :=
        fun same => reflectedGet (congrArg Val.host same)
      have notReflectSet : name ≠ IntrinsicName.reflectSet :=
        fun same => reflectedSet (congrArg Val.host same)
      have different : name ≠ Object.definePropertiesHandle :=
        fun same => native (congrArg Val.host same)
      have notReflected : name ≠ IntrinsicName.reflectDefineProperty :=
        fun same => reflected (congrArg Val.host same)
      have notDefine : name ≠ Object.definePropertyHandle :=
        fun same => define (congrArg Val.host same)
      have notRead : name ≠ IntrinsicName.objectGetOwnPropertyDescriptor :=
        fun same => read (congrArg Val.host same)
      simp [callFn, notReflectGet, notReflectSet, different, notReflected, notDefine, notRead]
    | _ => rfl
  rw [regular]
  apply reachFrame_withArgumentsTag away (callFn n) prev callee this ht
  apply reachFrame_withKeyReflection away errors arrayRoot outside (callFn n) prev
  · cases args with
    | nil => simp [SafeVal, Val.nodes]
    | cons target rest => exact ha target (by simp)
  refine dispatchCall_reachFrame away errors objectRoot arrayRoot regexpRoot outside conversation
    (runLocalCall (callFn n) (execStmts n)) ?_ callee this args hc ht ha
  intro f closed self vs caps hs hv
  unfold runLocalCall
  split
  · have framed := AsyncPrefix.resolveObject_reachFrame away errors prev primitive
    exact AsyncPrefix.invokeBody_reachFrame away promiseProto promiseRoot outside framed
      fun promise hp => runAsync framed f closed self vs promise caps hs hv hp
  · exact run f closed self vs caps hs hv

theorem reachFrame_isConstructor {r R cells A} (away : Away r R A) (v : Val) (hv : SafeVal A v) :
    ReachFrame G r R cells A (fun _ => True) (isConstructor v : M W Bool) := by
  have yes := reachFrame_pure (W := W) (G := G) r R cells A (P := fun _ => True) true trivial
  have no := reachFrame_pure (W := W) (G := G) r R cells A (P := fun _ => True) false trivial
  cases v <;> simp only [isConstructor] <;> try exact no
  case host name =>
    split
    · exact yes
    · exact reachFrame_unknown r R cells A _ _
  case obj a =>
    apply (reachFrame_getNonProxyObj away (safeVal_obj.1 hv)).bind
    intro o _
    cases h : o.code with
    | none => exact no
    | some code =>
      cases code with
      | derived
      | derivedFields
      | derivedBody => exact yes
      | closure f env fields => exact reachFrame_pure r R cells A _ trivial
      | host name =>
        simp only []
        split
        · exact no
        · split
          · exact yes
          · exact reachFrame_unknown r R cells A _ _
      | «opaque» code part cells ctor => exact reachFrame_pure r R _ A ctor trivial
      | awaitResume | awaitContinuation => exact no

private theorem objectProto_safe {A : HeapNode → Prop} {o : Obj} (safe : ∀ n ∈ o.nodes, A n)
    {parent : Addr} (hp : o.proto = some parent) : SafeVal A (.obj parent) :=
  safeVal_obj.2 (safe (.obj parent) (by simp [Obj.nodes, hp]))

private theorem reachFrame_constructorReceiver {r R cells A} (root : A (.obj objectProto))
    (allocate :
      ∀ o : Obj,
        (∀ node ∈ o.nodes, A node) →
          ReachFrame G r R cells A (fun a => A (.obj a)) (alloc o : M W Addr))
    (proto : Val) (safe : SafeVal A proto) :
    ReachFrame G r R cells A (fun a => A (.obj a))
      (constructorReceiver proto : M W Addr) := by
  cases proto with
  | obj parent =>
    simp only [constructorReceiver, constructorProto, pure_bind]
    apply allocate
    simpa [Obj.nodes] using (safeVal_obj.1 safe)
  | host _ =>
    exact reachFrame_unknown r R cells A _ _
  | error _ _ =>
    exact reachFrame_unknown r R cells A _ _
  | _ =>
    simp only [constructorReceiver, constructorProto, pure_bind]
    apply allocate
    simpa [Obj.nodes] using root

private theorem reachFrame_baseConstructorResult {r R cells A}
    (receiver : Addr) (hr : SafeVal A (.obj receiver)) (result : Val) (hs : SafeVal A result) :
    ReachFrame G r R cells A (SafeVal A)
      (baseConstructorResult (.obj receiver) result : M W Val) := by
  cases result with
  | obj _ => exact reachFrame_pure r R cells A _ hs
  | error _ _ => exact reachFrame_pure r R cells A _ hs
  | host name =>
    by_cases object : (W.hostObject name).isSome
    · simp [baseConstructorResult, object]
      exact reachFrame_pure r R cells A _ hs
    · simp [baseConstructorResult, object]
      exact reachFrame_unknown r R cells A _ _
  | _ =>
    exact reachFrame_pure r R cells A _ hr

private theorem reachFrame_initDerivedFields {r R cells A n}
    (run :
      ∀ env a fs,
        Env.Safe A env →
          A (.obj a) → ReachFrame G r R cells A (fun _ => True) (evalFields n env a fs : M W Unit))
    (closed : Env) (safe : Env.Safe A closed) (receiver : Val) (hr : SafeVal A receiver)
    (fields : List (PropertyKey × Expr)) :
    ReachFrame G r R cells A (fun _ => True)
      (initDerivedFields (evalFields n) closed receiver fields : M W Unit) := by
  unfold initDerivedFields
  split
  · exact reachFrame_pure r R cells A () trivial
  · cases receiver <;> try exact reachFrame_unknown r R cells A _ _
    exact run _ _ _ (safe.setThis hr) (safeVal_obj.1 hr)

private theorem reachFrame_constructRegExp {r R cells A} (regexpRoot : A (.obj regexpProto))
    (allocate : ∀ o : Obj, (∀ node ∈ o.nodes, A node) →
      ReachFrame G r R cells A (fun a => A (.obj a)) (alloc o : M W Addr)) (args : List Val) :
    ReachFrame G r R cells A (SafeVal A) (constructRegExp args : M W Val) := by
  unfold constructRegExp
  split <;> try exact reachFrame_unknown r R cells A _ _
  apply (allocate _ ?_).bind
  · exact fun a ha => reachFrame_pure r R cells A (Val.obj a) (safeVal_obj.2 ha)
  · simpa [regexpObject, Obj.nodes, Property.nodes, Val.nodes] using regexpRoot

private theorem reachFrame_guardCollectionInput {r R cells A α} (away : Away r R A)
    {P : α → Prop}
    {kind method iterable} (root : A (.obj (collectionProto kind))) {empty : α} {read : M W α}
    (emptySafe : P empty) (framed : ReachFrame G r R cells A P read) :
    ReachFrame G r R cells A P (guardCollectionInput kind method iterable empty read) := by
  unfold guardCollectionInput
  split
  · exact reachFrame_pure r R cells A _ emptySafe
  · apply (reachFrame_getNonProxyObj away root).bind
    intro prototype _
    split <;> dsimp only <;> try exact reachFrame_unknown r R cells A _ _
    split <;> first | exact framed | exact reachFrame_unknown r R cells A _ _

private theorem reachFrame_checkIteratorMethod {r R cells A} (away : Away r R A)
    {proto : Addr} (root : A (.obj proto)) (key : PropertyKey) (expected : Addr) :
    ReachFrame G r R cells A (fun _ => True) (checkIteratorMethod proto key expected : M W Unit) := by
  unfold checkIteratorMethod
  apply (reachFrame_getNonProxyObj away root).bind
  intro obj _
  split
  · split <;> first | exact reachFrame_pure r R cells A _ trivial | exact reachFrame_unknown r R cells A _ _
  · exact reachFrame_unknown r R cells A _ _

private theorem reachFrame_constructPrimitiveSet {r R cells A} (away : Away r R A)
    (intrinsic : ∀ i, A (.obj ⟨0, i⟩))
    (setRoot : A (.obj (collectionProto .set))) (iteratorRoot : A (.obj arrayIteratorProto))
    (allocate : ∀ o : Obj, (∀ node ∈ o.nodes, A node) →
      ReachFrame G r R cells A (fun a => A (.obj a)) (alloc o : M W Addr))
    (iterable : Val) (safe : SafeVal A iterable) :
    ReachFrame G r R cells A (SafeVal A) (constructPrimitiveSet iterable : M W Val) := by
  unfold constructPrimitiveSet
  refine ReachFrame.bind (P := fun _ => True) ?_ fun entries _ => ?_
  · apply reachFrame_guardCollectionInput away setRoot trivial
    refine ReachFrame.bind (P := fun _ => True) ?_ fun _ _ => reachFrame_pure r R cells A _ trivial
    unfold primitiveSetInput
    split
    · unfold readStringIterator
      refine ReachFrame.bind (P := fun _ => True) ?_ fun _ _ => reachFrame_pure r R cells A _ trivial
      apply (reachFrame_checkIteratorMethod away (intrinsic _) _ _).bind
      intro _ _
      apply (reachFrame_checkIteratorMethod away (intrinsic _) _ _).bind
      exact fun _ _ => reachFrame_pure r R cells A _ trivial
    · exact reachFrame_readDenseArray away iteratorRoot _ _ _ iterable safe
  · refine (allocate _ ?_).bind ?_
    · intro node mem
      simp [collectionObject, Obj.nodes, List.mem_flatMap, Obj.setData, Obj.mapData, Obj.mapValueCursor, Obj.proxy] at mem
      rcases mem with rfl | ⟨_, hmem, edge⟩
      · exact setRoot
      · obtain ⟨p, _, rfl⟩ := hmem
        cases p <;> cases edge
    intro address found
    exact reachFrame_pure r R cells A _ (safeVal_obj.2 found)

private theorem reachFrame_readMapEntryProperty {r R cells A} (away : Away r R A)
    {address : Addr} (addressSafe : A (.obj address)) (key : String) :
    ReachFrame G r R cells A (SafeVal A) (readMapEntryProperty address key : M W Val) := by
  unfold readMapEntryProperty
  apply (reachFrame_lookupProp away addressSafe (.str key)).bind
  intro result accessible
  cases result with
  | none =>
    change ReachFrame G r R cells A (SafeVal A) (pure Val.undef)
    exact reachFrame_pure r R cells A Val.undef (by simp [SafeVal, Val.nodes])
  | some property =>
    have safeProperty := accessible property rfl
    cases property with
    | data value _ _ _ =>
      change ReachFrame G r R cells A (SafeVal A) (pure value)
      apply reachFrame_pure
      intro node member
      exact safeProperty node (by simpa [Property.nodes] using member)
    | accessor getter setter enumerable configurable =>
      change ReachFrame G r R cells A (SafeVal A)
        (unknown "Map entry Get requires an effectful accessor call")
      exact reachFrame_unknown r R cells A _ _
    | unobserved => exact reachFrame_unknown r R cells A _ _
    | named name writable enumerable configurable =>
      change ReachFrame G r R cells A (SafeVal A) (unknown "Map entry Get reaches a named binding")
      exact reachFrame_unknown r R cells A _ _

theorem reachFrame_readMapPair {r R cells A} (away : Away r R A)
    (entry : Val) (safe : SafeVal A entry) :
    ReachFrame G r R cells A (SafeMapEntry A)
      (readMapPair entry : M W (SetKey × Val)) := by
  cases entry with
  | obj address =>
    have addressSafe := (safeVal_obj).1 safe
    simp [readMapPair]
    apply (reachFrame_readMapEntryProperty away addressSafe "0").bind
    intro key keySafe
    apply (reachFrame_readMapEntryProperty away addressSafe "1").bind
    intro value valueSafe
    split
    · rename_i represented hk
      exact reachFrame_pure r R cells A _ ⟨setKey_safe keySafe hk, valueSafe⟩
    · exact reachFrame_unknown r R cells A _ _
  | host name =>
    unfold readMapPair
    exact reachFrame_unknown r R cells A _ _
  | error kind message =>
    unfold readMapPair
    exact reachFrame_unknown r R cells A _ _
  | undef | null | bool _ | bigint _ | num _ | str _ | symbol _ =>
    unfold readMapPair
    exact reachFrame_unknown r R cells A _ _

theorem mapEntries_fold_safe {A : HeapNode → Prop} (entries accumulated : List (SetKey × Val))
    (entrySafe : ∀ entry ∈ entries, SafeMapEntry A entry)
    (accumulatedSafe : ∀ entry ∈ accumulated, SafeMapEntry A entry) :
    ∀ entry ∈ entries.foldl (fun map (key, value) => insertMapEntry key value map) accumulated,
      SafeMapEntry A entry := by
  induction entries generalizing accumulated with
  | nil => exact accumulatedSafe
  | cons pair rest ih =>
    rcases pair with ⟨key, value⟩
    exact ih _ (fun entry mem => entrySafe entry (List.mem_cons_of_mem _ mem))
      (insertMapEntry_safe key value (entrySafe (key, value) (by simp)).1
        (entrySafe (key, value) (by simp)).2 accumulated accumulatedSafe)

theorem reachFrame_constructMap {r R cells A} (away : Away r R A)
    (mapRoot : A (.obj (collectionProto .map))) (iteratorRoot : A (.obj arrayIteratorProto))
    (allocate : ∀ o : Obj, (∀ node ∈ o.nodes, A node) →
      ReachFrame G r R cells A (fun a => A (.obj a)) (alloc o : M W Addr))
    (iterable : Val) (safe : SafeVal A iterable) :
    ReachFrame G r R cells A (SafeVal A) (constructMap iterable : M W Val) := by
  unfold constructMap mapEntries
  refine ReachFrame.bind (P := fun entries => ∀ entry ∈ entries, SafeMapEntry A entry) ?_ fun entries hs => ?_
  · apply reachFrame_guardCollectionInput away mapRoot
    · simp
    · exact (reachFrame_readDenseArrayWith_result away iteratorRoot _ _ _
        (reachFrame_readMapPair away) iterable safe).bind fun pairs accessible =>
      reachFrame_pure r R cells A _ (mapEntries_fold_safe pairs [] accessible (by simp))
  · refine (allocate _ ?_).bind ?_
    · intro node member
      simp [collectionObject, Obj.nodes, List.mem_flatMap, Obj.setData, Obj.mapData, Obj.mapValueCursor, Obj.proxy] at member
      rcases member with rfl | ⟨key, value, mem, edge⟩
      · exact mapRoot
      · rcases edge with keyEdge | valueEdge
        · exact (hs (key, value) mem).1 node keyEdge
        · exact (hs (key, value) mem).2 node valueEdge
    intro address found
    exact reachFrame_pure r R cells A _ (safeVal_obj.2 found)

private theorem reachFrame_constructWeakSet {r R cells A} (away : Away r R A)
    (root : A (.obj (collectionProto .weakSet))) (iteratorRoot : A (.obj arrayIteratorProto))
    (allocate : ∀ o : Obj, (∀ node ∈ o.nodes, A node) →
      ReachFrame G r R cells A (fun a => A (.obj a)) (alloc o : M W Addr))
    (iterable : Val) (safe : SafeVal A iterable) :
    ReachFrame G r R cells A (SafeVal A) (constructWeakSet iterable : M W Val) := by
  unfold constructWeakSet weakSetKeys
  refine ReachFrame.bind (P := fun _ => True) ?_ fun _ _ => ?_
  · apply reachFrame_guardCollectionInput away root trivial
    exact reachFrame_readDenseArray away iteratorRoot _ _ _ iterable safe
  · refine (allocate _ ?_).bind ?_
    · change ∀ node ∈ [HeapNode.obj (collectionProto .weakSet)], A node
      simpa using root
    intro address found
    exact reachFrame_pure r R cells A _ (safeVal_obj.2 found)

private theorem reachFrame_constructEmptyWeakMap {r R cells A} (away : Away r R A)
    (root : A (.obj (collectionProto .weakMap))) (iteratorRoot : A (.obj arrayIteratorProto))
    (allocate : ∀ o : Obj, (∀ node ∈ o.nodes, A node) →
      ReachFrame G r R cells A (fun a => A (.obj a)) (alloc o : M W Addr))
    (iterable : Val) (safe : SafeVal A iterable) :
    ReachFrame G r R cells A (SafeVal A) (constructEmptyWeakMap iterable : M W Val) := by
  unfold constructEmptyWeakMap
  refine ReachFrame.bind (P := fun _ => True) ?_ fun _ _ => ?_
  · apply reachFrame_guardCollectionInput away root trivial
    exact (reachFrame_readDenseArray away iteratorRoot _ _ _ iterable safe).bind fun _ _ =>
      reachFrame_pure r R cells A _ trivial
  · refine (allocate _ ?_).bind ?_
    · change ∀ node ∈ [HeapNode.obj (collectionProto .weakMap)], A node
      simpa using root
    intro address found
    exact reachFrame_pure r R cells A _ (safeVal_obj.2 found)

private theorem reachFrame_checkProxyHandler {r R cells A} (away : Away r R A) {handler : Addr}
    (hh : A (.obj handler)) :
    ReachFrame G r R cells A (fun _ => True) (checkProxyHandler handler : M W Unit) := by
  constructor
  · intro s H C _ _
    have excluded : handler.region ≠ r := away.region _ hh
    simp only [checkProxyHandler, State.objAt_put, ite_eq_right excluded]
    cases s.objAt handler <;> rfl
  · intro s _ _
    unfold checkProxyHandler
    cases s.objAt handler <;> exact Preserves.refl r R s
  · intro s hs _
    unfold checkProxyHandler
    cases s.objAt handler with
    | none => exact hs
    | some _ => exact ⟨trivial, hs⟩

private theorem reachFrame_proxyTargetCallable {r R cells A} (away : Away r R A) {target : Addr}
    (ht : A (.obj target)) :
    ReachFrame G r R cells A (fun _ => True) (proxyTargetCallable target : M W Bool) := by
  unfold proxyTargetCallable
  apply (reachFrame_proxyOf away (.obj target) (safeVal_obj.2 ht)).bind
  intro slot hs
  cases slot with
  | none =>
    apply (reachFrame_getNonProxyObj away ht).bind
    exact fun _ _ => reachFrame_pure r R cells A _ trivial
  | some inner =>
    dsimp only
    split
    · exact reachFrame_unknown r R cells A _ _
    apply (reachFrame_getNonProxyObj away (hs inner rfl).1).bind
    exact fun _ _ => reachFrame_pure r R cells A _ trivial

private theorem reachFrame_constructProxy {r R cells A} (away : Away r R A)
    (allocate : ∀ o : Obj, (∀ node ∈ o.nodes, A node) →
      ReachFrame G r R cells A (fun a => A (.obj a)) (alloc o : M W Addr))
    (args : List Val) (safe : ∀ v ∈ args, SafeVal A v) :
    ReachFrame G r R cells A (SafeVal A) (constructProxy args : M W Val) := by
  unfold constructProxy
  split
  · rename_i target handler targetEq handlerEq
    have arg (i : Nat) : SafeVal A (args[i]?.getD .undef) := by
      cases h : args[i]? with
      | none => exact fun _ hn => by cases hn
      | some x => exact safe x (List.mem_of_getElem? h)
    have head : SafeVal A (args.headD .undef) := by
      cases args with
      | nil => exact fun _ hn => by cases hn
      | cons value rest => exact safe value (by simp)
    have ht : A (.obj target) := safeVal_obj.1 (targetEq ▸ head)
    have hh : A (.obj handler) := safeVal_obj.1 (handlerEq ▸ arg 1)
    apply (reachFrame_proxyTargetCallable away ht).bind
    intro callable _
    apply (reachFrame_checkProxyHandler away hh).bind
    intro _ _
    apply (allocate (proxyObject target handler callable) ?_).bind
    · intro addr h
      exact reachFrame_pure r R cells A (Val.obj addr) (safeVal_obj.2 h)
    · intro node h
      simp [proxyObject, Obj.nodes, ProxySlots.nodes, Obj.setData, Obj.mapData, Obj.mapValueCursor, Obj.proxy] at h
      rcases h with rfl | rfl
      · exact ht
      · exact hh
  all_goals first | exact reachFrame_unknown r R cells A _ _ | exact reachFrame_typeError _

/-- A modeled host construct preserves reachability through its prototype and stored contents. -/
theorem reachFrame_constructHost {r R cells A} (away : Away r R A)
    (intrinsic : ∀ i, A (.obj ⟨0, i⟩))
    (errors : NativeErrorsFramed W G r R cells A)
    (collectionRoot : ∀ k, A (.obj (collectionProto k))) (iteratorRoot : A (.obj arrayIteratorProto))
    (arrayRoot : A (.obj arrayProto)) (regexpRoot : A (.obj regexpProto))
    (allocate :
      ∀ o : Obj,
        (∀ node ∈ o.nodes, A node) →
          ReachFrame G r R cells A (fun a => A (.obj a)) (alloc o : M W Addr))
    {other : M W Val} (hother : ReachFrame G r R cells A (SafeVal A) other)
    (name : String) (target : Val) (args : List Val)
    (safeArgs : ∀ v ∈ args, SafeVal A v) :
    ReachFrame G r R cells A (SafeVal A) (constructHost other name target args : M W Val) := by
  unfold constructHost
  split
  · exact reachFrame_constructArray arrayRoot errors allocate args safeArgs
  split
  · exact reachFrame_constructRegExp regexpRoot allocate args
  split
  · exact reachFrame_constructProxy away allocate args safeArgs
  split
  · split
    · refine (allocate _ fun node h => ?_).bind fun a ha =>
        reachFrame_pure r R cells A (Val.obj a) (safeVal_obj.2 ha)
      simp only [collectionObject, Obj.nodes, Obj.internalNodes, Option.toList_some, List.map_cons, List.map_nil,
        List.flatMap_nil, Option.toList_none, List.append_nil] at h
      rename_i k _ _ _ _ _ _
      cases k <;> simp [Obj.setData, Obj.mapData, Obj.mapValueCursor, Obj.proxy] at h <;> subst node <;> exact collectionRoot _
    · exact hother
  · split
    · exact reachFrame_constructPrimitiveSet away intrinsic (collectionRoot .set) iteratorRoot allocate _
        (safeArgs _ (by simp))
    · exact hother
  · split
    · exact reachFrame_constructMap away (collectionRoot .map) iteratorRoot allocate _
        (safeArgs _ (by simp))
    · exact hother
  · split
    · exact reachFrame_constructWeakSet away (collectionRoot .weakSet) iteratorRoot allocate _
        (safeArgs _ (by simp))
    · exact hother
  · split
    · exact reachFrame_constructEmptyWeakMap away (collectionRoot .weakMap) iteratorRoot allocate _
        (safeArgs _ (by simp))
    · exact hother
  · exact hother

/-- Constructor dispatch preserves reachability through allocation, argument evaluation and smaller calls. -/
theorem constructTarget_reachFrame_of_steps {r R cells A n} (away : Away r R A)
    (errors : NativeErrorsFramed W G r R cells A)
    (iteratorRoot : A (.obj arrayIteratorProto)) (root : A (.obj objectProto))
    (collectionRoot : ∀ k, A (.obj (collectionProto k)))
    (arrayRoot : A (.obj arrayProto)) (intrinsic : ∀ i, A (.obj ⟨0, i⟩)) (regexpRoot : A (.obj regexpProto))
    (allocate :
      ∀ o : Obj,
        (∀ node ∈ o.nodes, A node) →
          ReachFrame G r R cells A (fun a => A (.obj a)) (alloc o : M W Addr))
    (getter :
      CallFramed G r R cells A (callFn n : Call W))
    (conversation :
      ∀ code inner told,
        (∀ a, some a ∈ inner → A (.cell a)) →
          ReachFrame G r R inner A (SafeVal A) (converse n code inner told : M W Val))
    (fields :
      ∀ env a fs,
        Env.Safe A env →
          A (.obj a) → ReachFrame G r R cells A (fun _ => True) (evalFields n env a fs : M W Unit))
    (enter :
      ∀ f closed this args target,
        Env.Safe A closed →
          SafeVal A this →
          (∀ a ∈ args, SafeVal A a) →
          SafeVal A target →
          ReachFrame G r R cells A (fun env => Env.Safe A env)
            (enterFunction f closed this args target : M W Env))
    (stmts :
      ∀ env ss,
        Env.Safe A env →
          ReachFrame G r R cells A (fun flow => ∀ v, flow = .ret v → SafeVal A v)
            (execStmts n env ss : M W Flow))
    (evalArgsFrame :
      ∀ env es,
        Env.Safe A env →
          ReachFrame G r R cells A (fun vs => ∀ v ∈ vs, SafeVal A v)
            (evalArgs n env es : M W (List Val)))
    (smaller :
      ∀ target callee args,
        SafeVal A target →
          SafeVal A callee →
          (∀ a ∈ args, SafeVal A a) →
          ReachFrame G r R cells A (SafeVal A) (constructTarget n target callee args : M W Val))
    (target callee : Val) (args : List Val) (safeTarget : SafeVal A target)
    (safeCallee : SafeVal A callee) (safeArgs : ∀ a ∈ args, SafeVal A a) :
    ReachFrame G r R cells A (SafeVal A) (constructTarget (n + 1) target callee args : M W Val) := by
  cases callee
  case host name =>
    exact
      reachFrame_constructHost away intrinsic errors collectionRoot iteratorRoot arrayRoot regexpRoot allocate
        (reachFrame_hostNew conversation name target args safeTarget safeArgs) name target args
        safeArgs
  case obj a =>
    simp only [constructTarget]
    apply (reachFrame_getNonProxyObj away (safeVal_obj.1 safeCallee)).bind
    intro o safe
    cases hc : o.code with
    | none => exact reachFrame_typeError "not a constructor"
    | some code =>
      have caps := objectCode_safe safe hc
      have parentRun (original : Obj) (safeObj : ∀ node ∈ original.nodes, A node) (vs : List Val)
        (hvs : ∀ v ∈ vs, SafeVal A v) :
        ReachFrame G r R cells A (SafeVal A)
          (constructParent (constructTarget n target) original.proto vs : M W Val) := by
        unfold constructParent
        cases hp : original.proto with
        | none => exact reachFrame_typeError "superclass is not a constructor"
        | some p =>
          have parent := objectProto_safe safeObj hp
          apply (reachFrame_isConstructor away (.obj p) parent).bind
          intro test _
          cases test
          · exact reachFrame_typeError "superclass is not a constructor"
          · exact smaller target (.obj p) vs safeTarget parent hvs
      have active := reachFrame_getNonProxyObj (W := W) (G := G) (cells := cells) away (safeVal_obj.1 safeCallee)
      cases code with
      | host name =>
        simp only []
        split
        · simp only [constructDirectObject]
          split
          · exact reachFrame_unknown r R cells A _ _
          split
          · refine (allocate _ ?_).bind fun a ha =>
              reachFrame_pure r R cells A (Val.obj a) (safeVal_obj.2 ha)
            simpa [Obj.nodes] using root
          · apply reachFrame_objectIdentity away
            cases args with
            | nil => simp [SafeVal, Val.nodes]
            | cons v rest => exact safeArgs v (by simp)
        split
        · unfold constructCollectionParent
          split
          · apply (reachFrame_getProp away (callFn n) getter root arrayRoot intrinsic target (.str "prototype")
              safeTarget).bind
            intro proto hp
            cases proto <;> try exact reachFrame_unknown r R cells A _ _
            case obj parent =>
              refine (allocate _ fun node h => ?_).bind fun a ha =>
                reachFrame_pure r R cells A (Val.obj a) (safeVal_obj.2 ha)
              split at h <;>
                simp [collectionObject, Obj.nodes, Obj.internalNodes, Obj.setData, Obj.mapData,
                  Obj.mapValueCursor, Obj.proxy] at h <;> subst node <;> exact safeVal_obj.1 hp
          · exact reachFrame_unknown r R cells A _ _
        · exact reachFrame_hostNew conversation name target args safeTarget safeArgs
      | awaitResume | awaitContinuation => exact reachFrame_typeError "not a constructor"
      | derived =>
        exact active.bind fun original safeObj => parentRun original safeObj args safeArgs
      | derivedFields closed fs =>
        apply active.bind
        intro original safeObj
        apply (parentRun original safeObj args safeArgs).bind
        intro receiver hr
        exact
          (reachFrame_initDerivedFields fields closed caps receiver hr fs).bind fun _ _ =>
            reachFrame_pure r R cells A receiver hr
      | derivedBody before superArgs body closed
        fs =>
        let captured := capturesDerivedReceiver before superArgs
        apply
          (enter (derivedScope before superArgs body captured) closed .undef args target caps
              (fun _ h => by cases h) safeArgs safeTarget).bind
        intro env he
        apply (stmts env before he).bind
        intro initialFlow _
        cases initialFlow <;> try exact reachFrame_unknown r R cells A _ _
        case normal =>
          apply active.bind
          intro original safeObj
          have argvFrame :
            ReachFrame G r R cells A (fun vs => ∀ v ∈ vs, SafeVal A v)
              (evalSuperArguments (evalArgs n env) env args superArgs : M W (List Val)) := by
            cases superArgs with
            | explicit es => exact evalArgsFrame env es he
            | conditional choice yes
              no =>
              apply (reachFrame_readVar away errors env choice he).bind
              intro branch safeBranch
              clear safeBranch
              cases branch <;> try exact reachFrame_unknown r R cells A _ _
              case bool chosen =>
                cases chosen
                · exact evalArgsFrame env no he
                · exact evalArgsFrame env yes he
            | forward =>
              apply (reachFrame_getNonProxyObj away iteratorRoot).bind
              intro proto _
              split
              · split <;>
                  first
                  | exact reachFrame_pure r R cells A args safeArgs
                  | exact reachFrame_unknown r R cells A _ _
              · exact reachFrame_unknown r R cells A _ _
          apply argvFrame.bind
          intro argv hargv
          apply active.bind
          intro current _
          split
          · exact reachFrame_unknown r R cells A _ _
          · apply (parentRun original safeObj argv hargv).bind
            intro receiver hr
            have initializeReceiver :
              ReachFrame G r R cells A (fun _ => True)
                (initCapturedReceiver env receiver captured : M W Unit) := by
              unfold initCapturedReceiver
              split
              · exact reachFrame_initVar away env derivedReceiverName receiver he hr
              · exact reachFrame_pure r R cells A () trivial
            apply initializeReceiver.bind
            intro _ _
            apply (reachFrame_initDerivedFields fields closed caps receiver hr fs).bind
            intro _ _
            apply (stmts { env with this := receiver } body.body (Env.Safe.setThis he hr)).bind
            intro flow hflow
            cases flow
            case ret v =>
              have hv := hflow v rfl
              cases v <;>
                first
                | exact reachFrame_pure r R cells A _ hv
                | exact reachFrame_pure r R cells A _ hr
                | exact reachFrame_typeError _
                | exact reachFrame_unknown r R cells A _ _
            all_goals
              first
              | exact reachFrame_pure r R cells A _ hr
              | exact reachFrame_unknown r R cells A _ _
      | «opaque» code part inner ctor =>
        cases ctor
        · exact reachFrame_typeError "not a constructor"
        · simp only []
          apply
            (reachFrame_getProp away (callFn n) getter root arrayRoot intrinsic target (.str "prototype")
                safeTarget).bind
          intro proto hp
          apply (reachFrame_constructorReceiver root allocate proto hp).bind
          intro receiver hra
          have hr := safeVal_obj.2 hra
          apply (reachFrame_toW r R cells A (.obj a) safeCallee).bind
          intro f _
          apply (reachFrame_toW r R cells A (.obj receiver) hr).bind
          intro this _
          apply (reachFrame_toWList args safeArgs).bind
          intro argv _
          have roots (b : Addr) (hb : some b ∈ inner) : A (.cell b) := opaque_cells_safe caps hb
          apply
            ((conversation code inner (.run code part f this argv true) roots).withCells roots).bind
          intro result hs
          exact reachFrame_baseConstructorResult receiver hr result hs
      | closure f closed fs =>
        simp only []
        split
        · exact reachFrame_typeError "not a constructor"
        · apply
            (reachFrame_getProp away (callFn n) getter root arrayRoot intrinsic target (.str "prototype")
                safeTarget).bind
          intro proto hp
          apply (reachFrame_constructorReceiver root allocate proto hp).bind
          intro receiver hra
          have hr := safeVal_obj.2 hra
          have fieldEnv := Env.Safe.setThis caps hr
          apply (fields { closed with this := .obj receiver } receiver fs fieldEnv hra).bind
          intro _ _
          have finish (result : Val) (hs : SafeVal A result) :
            ReachFrame G r R cells A (SafeVal A)
              (baseConstructorResult (.obj receiver) result : M W Val) :=
            reachFrame_baseConstructorResult receiver hr result hs
          cases h : f.opaqueBody with
          | none =>
            simp only []
            apply (enter f closed (.obj receiver) args target caps hr safeArgs safeTarget).bind
            intro env he
            apply (stmts env f.body he).bind
            intro flow hflow
            cases flow
            case ret v => exact finish v (hflow v rfl)
            all_goals exact finish Val.undef (fun _ hn => by cases hn)
          | some data =>
            rcases data with ⟨code, part, free, invocation⟩
            cases invocation with
            | refused reason => exact reachFrame_unknown r R cells A _ _
            | suspended => exact reachFrame_unknown r R cells A _ _
            | world =>
              simp only []
              apply (reachFrame_toW r R cells A (.obj a) safeCallee).bind
              intro f _
              apply (reachFrame_toW r R cells A (.obj receiver) hr).bind
              intro this _
              apply (reachFrame_toWList args safeArgs).bind
              intro argv _
              let inner := free.map (closed.vars.lookup ·)
              have roots (b : Addr) (hb : some b ∈ inner) : A (.cell b) := env_cells_safe caps hb
              exact
                ((conversation code inner (.run code part f this argv true) roots).withCells
                      roots).bind
                  finish
  all_goals exact reachFrame_typeError "not a constructor"

theorem CallFramed.getter {r R cells A} {call : Call W} (hf : CallFramed G r R cells A call)
    (f base : Val) (safe : SafeVal A f) (recv : SafeVal A base) :
    ReachFrame G r R cells A (SafeVal A) (call f base []) :=
  hf f base [] safe recv (by simp)

theorem CallFramed.setter {r R cells A} {call : Call W} (hf : CallFramed G r R cells A call)
    (f base value : Val) (sf : SafeVal A f) (sb : SafeVal A base) (sv : SafeVal A value) :
    ReachFrame G r R cells A (SafeVal A) (call f base [value]) :=
  hf f base [value] sf sb fun _ h => List.mem_singleton.mp h ▸ sv

end CoreJS

end
