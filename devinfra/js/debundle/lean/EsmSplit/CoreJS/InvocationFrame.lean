module

public import EsmSplit.CoreJS.AsyncPrefixFrame
public import EsmSplit.CoreJS.BindingFrame
public import EsmSplit.CoreJS.CallDispatch
public import EsmSplit.CoreJS.Host.HostFrame
public import EsmSplit.CoreJS.Request.Call
public import EsmSplit.CoreJS.Request.Property
import EsmSplit.CoreJS.KeyLookup

@[expose] public section

/-! # Frames for call and constructor dispatch

A nested invocation changes its supplied capture cells. The same closed heap
envelope remains valid when those captures are already accessible. Arguments
and results preserve their reachability through handle publication and lookup.

The caller supplies both local execution and the conversation with opaque
code. Each must preserve the same envelope for its own captured cells.
-/

namespace CoreJS

variable {W : World} {α β : Type}

theorem env_cells_safe {A : HeapNode → Prop} {env} (h : Env.Safe A env)
    {names : List Name} {a : Addr} (hmem : some a ∈ names.map (env.vars.lookup ·)) :
    A (.cell a) := by
  obtain ⟨name, _, hl⟩ := List.mem_map.mp hmem
  exact Env.Safe.lookup h hl

theorem opaque_cells_safe {A : HeapNode → Prop} {code part cells ctor}
    (h : ∀ node ∈ Code.nodes (.opaque code part cells ctor), A node) {a : Addr}
    (ha : some a ∈ cells) : A (.cell a) :=
  h _ (List.mem_filterMap.mpr ⟨some a, ha, rfl⟩)

/-- Opaque code may receive a different capture list on each call.
Every supplied cell must already be accessible. -/
def ConversationFramed (G : Nat → Prop) (r : Nat) (R : Addr → Prop) (A : HeapNode → Prop)
    (respond : Nat → List (Option Addr) → Told → M W Val) : Prop :=
  ∀ code inner told, (∀ a, some a ∈ inner → A (.cell a)) →
    ReachFrame G r R inner A (SafeVal A) (respond code inner told)

private theorem reachFrame_invokesOpaque {r R cells A} {respond : Nat → List (Option Addr) → Told → M W Val}
    (conversation : ConversationFramed G r R A respond)
    (callee this : Val) (args : List Val) (hc : SafeVal A callee) (ht : SafeVal A this)
    (ha : ∀ a ∈ args, SafeVal A a) (code part : Nat) (inner : List (Option Addr))
    (roots : ∀ a, some a ∈ inner → A (.cell a)) (isNew : Bool) :
    ReachFrame G r R cells A (SafeVal A)
      (do
        respond code inner (.run code part (← toW callee) (← toW this) (← args.mapM toW) isNew) :
        M W Val) := by
  apply (reachFrame_toW r R cells A callee hc).bind
  intro f _
  apply (reachFrame_toW r R cells A this ht).bind
  intro receiver _
  apply (reachFrame_toWList args ha).bind
  intro argv _
  exact (conversation code inner (.run code part f receiver argv isNew) roots).withCells roots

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
  rw [objectIdentityEligible_put away s H C _ head, regexpWordReplacement?_put away regexpRoot s H C name this args safe,
    weakMapToStringEligible_put (away.region (.obj regexpProto) regexpRoot)]

private def hostWorldCall {W : World}
    (converse : Nat → List (Option Addr) → Told → M W Val) (name : String) (this : Val) (args : List Val) :
    M W Val := do
  let receiver ← toW this
  let argv ← args.mapM toW
  converse hostCode [] (.host name receiver argv false)

private theorem reachFrame_hostWorldCall {r R cells A} {respond : Nat → List (Option Addr) → Told → M W Val}
    (conversation : ConversationFramed G r R A respond)
    (name : String) (this : Val) (args : List Val) (ht : SafeVal A this) (ha : ∀ a ∈ args, SafeVal A a) :
    ReachFrame G r R cells A (SafeVal A) (hostWorldCall (W := W) respond name this args : M W Val) := by
  have roots : ∀ a, some a ∈ ([] : List (Option Addr)) → A (.cell a) := by simp
  unfold hostWorldCall
  apply (reachFrame_toW r R cells A this ht).bind
  intro receiver _
  apply (reachFrame_toWList args ha).bind
  intro argv _
  exact (conversation hostCode [] (.host name receiver argv false) roots).withCells roots

/-- A modeled intrinsic, a host step, or a conversation that hands the world the receiver and arguments. -/
private theorem reachFrame_hostInvoke {r R cells A} {respond : Nat → List (Option Addr) → Told → M W Val} (away : Away r R A)
    (errors : NativeErrorsFramed W G r R cells A)
    (outside : ∀ a : Addr, Runs G r a.region → A (.obj a))
    (objectRoot : A (.obj objectProto)) (arrayRoot : A (.obj arrayProto))
    (regexpRoot : A (.obj regexpProto))
    (conversation : ConversationFramed G r R A respond)
    (name : String) (this : Val) (args : List Val) (ht : SafeVal A this) (ha : ∀ a ∈ args, SafeVal A a) :
    ReachFrame G r R cells A (SafeVal A) (hostInvoke (fun run => run) respond name this args : M W Val) := by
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
  let worldCall := hostWorldCall (W := W) respond name this args
  have hostFrame := reachFrame_hostCall (W := W) r R cells A errors name this args
    (fun ha => reachFrame_defaultProxyTarget away ha "ownKeys") outside arrayRoot regexpRoot away ht ha
  have worldFrame := reachFrame_hostWorldCall (cells := cells) conversation name this args ht ha
  have answersPut (s : State W) (H : Array Obj) (C : Array Binding) :
      hostAnswers (s.put r H C) name this args = hostAnswers s name this args :=
    hostAnswers_put away regexpRoot s H C name this args ha
  have answered : ReachFrame G r R cells A (SafeVal A) (fun s =>
      (if hostAnswers s name this args then
        hostCallWith name this args (regexpWordReplacement? s name this args) else worldCall) s) := by
    constructor
    · intro s H C hs hr
      rw [answersPut s H C]
      by_cases h : hostAnswers s name this args = true
      · simp only [ite_eq_left h]
        exact hostFrame.replace s H C hs hr
      · simp only [ite_eq_right h]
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
    · intro s hs hr
      by_cases h : hostAnswers s name this args = true
      · rw [ite_eq_left h]
        exact hostFrame.checkpoint s hs hr
      · rw [ite_eq_right h]
        exact worldFrame.checkpoint s hs hr
  have stop := reachFrame_unknown (W := W) (G := G) (α := Val) r R cells A (SafeVal A)
    "resuming a generator requires suspension semantics"
  have resumesPut (s : State W) (H : Array Obj) (C : Array Binding) :
      ((s.put r H C).programGenerator this && IntrinsicName.resumesGenerator name) =
        (s.programGenerator this && IntrinsicName.resumesGenerator name) := by
    rw [programGenerator_put away ht]
  change ReachFrame G r R cells A (SafeVal A) (fun s =>
    (if (s.programGenerator this && IntrinsicName.resumesGenerator name) then
        unknown "resuming a generator requires suspension semantics"
      else (if hostAnswers s name this args then
        hostCallWith name this args (regexpWordReplacement? s name this args) else worldCall)) s)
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
  · intro s hs hr
    cases h : (s.programGenerator this && IntrinsicName.resumesGenerator name)
    · simpa only [Bool.false_eq_true, ↓reduceIte] using answered.checkpoint s hs hr
    · simpa only [↓reduceIte] using stop.checkpoint s hs hr

/-- `new` of a host value: a conversation that hands the world the new target and the arguments. -/
theorem reachFrame_hostNew {r R cells A} {respond : Nat → List (Option Addr) → Told → M W Val}
    (conversation : ConversationFramed G r R A respond)
    (name : String) (target : Val) (args : List Val) (ht : SafeVal A target) (ha : ∀ a ∈ args, SafeVal A a) :
    ReachFrame G r R cells A (SafeVal A) (hostNew respond name target args : M W Val) := by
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

theorem objectCode_safe {A : HeapNode → Prop} {o : Obj} (safe : ∀ n ∈ o.nodes, A n)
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
      · exact fun _ _ _ roots => roots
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

theorem reachFrame_withKeyReflection {r R cells A} (away : Away r R A)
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
theorem dispatchCall_reachFrame {r R cells A} {respond : Nat → List (Option Addr) → Told → M W Val} (away : Away r R A)
    (errors : NativeErrorsFramed W G r R cells A)
    (objectRoot : A (.obj objectProto)) (arrayRoot : A (.obj arrayProto))
    (regexpRoot : A (.obj regexpProto))
    (outside : ∀ a : Addr, Runs G r a.region → A (.obj a))
    (conversation : ConversationFramed G r R A respond)
    (localBody : Func → Env → Val → List Val → M W Val)
    (run : ∀ f closed this args, Env.Safe A closed → SafeVal A this →
      (∀ a ∈ args, SafeVal A a) →
      ReachFrame G r R cells A (SafeVal A) (localBody f closed this args)) :
    CallFramed G r R cells A (dispatchCall (fun x => x) localBody respond) := by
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
      apply (reachFrame_checkOwnDataMethod away (intrinsic _) _ _ _).bind
      intro _ _
      apply (reachFrame_checkOwnDataMethod away (intrinsic _) _ _ _).bind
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
  · intro s _ _ roots
    unfold checkProxyHandler
    cases s.objAt handler <;> exact roots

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

end CoreJS

end
