module

public import Checker.Footprint.Prototype
public import Checker.Footprint.Symbolic
import CoreJS.Runtime.GuardedPropertyWrite

public section

/-! Object operations in the footprint interpreter. -/

namespace Debundle.Checker.Footprint

open CoreJS HostFree

variable {s : Probe}

/-- Callability is determined by this one heap object, including proxy slots.
The footprint therefore reads exactly its `.object` point. -/
theorem isCallable_object_agrees {w : World} {a : Addr} {t : State w}
    (agree : Alike [.object a] s.state t) :
    isCallable t (.obj a) = isCallable s.state (.obj a) := by
  have same := agree.object (a := a) (by simp)
  simp only [isCallable, same]

/-- Strict deletion's configurable decision is determined by the own
descriptor of the single object it reads. -/
theorem ownDeleteDecision_object_agrees {w : World} {a : Addr} {k : PropertyKey} {t : State w}
    (agree : Alike [.object a] s.state t) :
    (t.objAt a).map (·.ownDeleteDecision k) =
      (s.state.objAt a).map (·.ownDeleteDecision k) := by
  have same := agree.object (a := a) (by simp)
  simp only [same]

/-- Strict delete inspects the own descriptor without invoking an accessor.
The realm's own objects may be sealed by a host promise. -/
def deleteProp? (base key : Val) : Search (Run s (fun w => (deleteProp base key : M w Val))) :=
  match base with
  | .obj a => do
    (← Run.ofBlind (m := fun w => (toKey key : M w PropertyKey)) fun _ => blind_lift _).bind fun k => do
      (← object? a).bind fun o =>
        match o.ownDeleteDecision k with
        | .absent => return .ret (Val.bool true)
        | .unobserved | .integerIndex => failure
        | .remove =>
          if own : a.region ≠ 0 then do
            let f := fun (o : Obj) => { o with props := o.props.filter (·.1 != k) }
            return (← (← modifyObj? a (Obj.withWrite f)).then_
              (g := fun w _ => (pure (Val.bool true) : M w Val)) fun _ _ => blind_pure _).cast
              fun w _ _ _ => by rw [writeObj_of_region own]
          else failure
        | .reject => Run.ofBlind fun _ => blind_throw _
  | _ => failure

abbrev Invoke (n : Nat) := ∀ (s : Probe) (f this : Val) (args : List Val),
  Search (Symbolic s (fun w _ => (Machine.call n f this args : M w Val)))

private def lookupRun {a : Addr} {k : PropertyKey} (info : Lookup s a k) :
    Run s (fun w => (lookupProp a k : M w (Option Property))) :=
  ⟨info.reads, [], .ok info.descriptor, fun _ t _ agree => ⟨trivial, fun _ => (info.correct t agree).2⟩⟩

/-- Keep the continuation separate until the proxy guard has used the same
lookup evidence. This lets the caller add the path to the footprint once. -/
private structure AfterLookup {a : Addr} {k : PropertyKey} (info : Lookup s a k)
    {α : Type} (m : ∀ w, M w α) where
  action : ∀ w, M w α
  run : Search (Run s action)
  same : ∀ w (t : State w), lookupProp a k t = .ok info.descriptor t → m w t = action w t

private def composeLookup {a : Addr} {k : PropertyKey} (info : Lookup s a k)
    {α : Type} {g : ∀ w, Option Property → M w α}
    (next : ∀ p, Search (Run s (fun w => g w p))) :
    AfterLookup info (fun w => lookupProp a k >>= g w) :=
  ⟨_, next info.descriptor, fun w t found => by rw [M.bind_apply, found]⟩

private def ordinaryRead? (n : Nat) (call : Invoke n) {a : Addr} {k : PropertyKey} (info : Lookup s a k) :
    AfterLookup info (fun w => (getOrdinaryFromWith (fun x => x) (Machine.call n) a (.obj a) k : M w Val)) := by
  unfold getOrdinaryFromWith
  refine composeLookup info (fun p => ?_)
  exact match p with
  | none => return .ret Val.undef
  | some (.data v ..) => return .ret v
  | some (.accessor getter ..) =>
    match getter with
    | .undef => return .ret Val.undef
    | .obj f => do return (← call s (.obj f) (.obj a) []).run
    | _ => failure
  | _ => failure

/-- A getter runs with the original receiver, including for an inherited property. -/
private def getFromLookup? (n : Nat) (call : Invoke n) {a : Addr} {k : PropertyKey} (lookup : Lookup s a k) :
    Search (Run s (fun w => (getFrom (Machine.call n) a (.obj a) k : M w Val))) := do
  let step := ordinaryRead? n call lookup
  let read ← step.run
  return ⟨merge lookup.reads read.reads, read.edits, read.outcome, fun w t region agree => by
    have info := lookup.correct t (agree.mono fun _ mem => mem_merge.mpr (.inl mem))
    have body := read.runs w t region (agree.mono fun _ mem => mem_merge.mpr (.inr mem))
    refine ⟨body.1, fun host => ?_⟩
    rw [getFrom_of_noProxy _ _ info.1, step.same w t info.2]
    exact body.2 (host.mono fun _ mem => mem_merge.mpr (.inr mem))⟩

private def getFrom? (n : Nat) (call : Invoke n) (a : Addr) (k : PropertyKey) :
    Search (Run s (fun w => (getFrom (Machine.call n) a (.obj a) k : M w Val))) := do
  getFromLookup? n call (← lookup? s a k)

/-- Full ordinary lookup after the symbolic own-property fast path. -/
def readProperty? (n : Nat) (call : Invoke n) (a : Addr) (key : Val) :
    Search (Run s (fun w => (getProp (Machine.call n) (.obj a) key : M w Val))) := by
  simp only [getProp, getPropWith]
  refine compose (Run.ofBlind fun _ => blind_lift _) (fun k {_} => ?_)
  exact getFrom? n call a k

private def createOnReceiver (n : Nat) {a : Addr} {o : Obj} (name : String) (v : Val)
    (found : s.objAt a = some o) (field : o.props.lookup (.str name) = none)
    (own : a.region ≠ 0) (plain : o.proxy = none)
    (ordinary : (o.array && ((.str name : PropertyKey) == .str "length")) = false)
    (view : o.integerView = none) {growth : Option Nat} (index : ownIndexWrite o (.str name) = some growth) :
    Run s (fun w => (setOnReceiverWithOutcome (Machine.call n) (.obj a) (.str name) v : M w SetOutcome)) :=
  if extensible : o.extensible = true then
    let f := Obj.withWrite (Obj.replaceData growth name v true true)
    ⟨[.object a], [.replace a (f o)], .ok .applied, fun w t _ agree => by
      have here := (agree.object (a := a) (by simp)).trans ((s.state_objAt a).trans found)
      refine ⟨⟨by simp only [Edit.Fits, here, Option.isSome_some], trivial⟩, fun _ => ?_⟩
      rw [setOnReceiverWithOutcome_fresh name v _ here plain ordinary view index field, ite_eq_left extensible,
        M.bind_apply, writeObj_of_region own, modifyObj_at here]
      rfl⟩
  else
    ⟨[.object a], [], .ok (.rejected "cannot add property to a non-extensible object"), fun w t _ agree => by
      have here := (agree.object (a := a) (by simp)).trans ((s.state_objAt a).trans found)
      exact ⟨trivial, fun _ => by
        rw [setOnReceiverWithOutcome_fresh name v _ here plain ordinary view index field, ite_eq_right extensible]; rfl⟩⟩

/-- Own and inherited setters both get the original receiver and RHS.
A miss or inherited writable data can create an own property. -/
private def ordinaryWrite? (n : Nat) (call : Invoke n) {a : Addr} (name : String) (v : Val) (info : Lookup s a (.str name))
    (create : Search (Run s (fun w =>
      (setOnReceiverWithOutcome (Machine.call n) (.obj a) (.str name) v : M w SetOutcome)))) :
    AfterLookup info (fun w => (ordinarySetOutcome (Machine.call n) a (.obj a) (.str name) v
      (setOnReceiverWithOutcome (Machine.call n) (.obj a) (.str name) v) : M w SetOutcome)) := by
  unfold ordinarySetOutcome
  refine composeLookup info (fun p => ?_)
  cases p with
  | some descriptor =>
    exact match descriptor with
    | .data _ true .. | .named _ true .. => create
    | .data _ false .. | .named _ false .. | .accessor _ .undef .. => pure (.ret _)
    | .accessor _ (.obj setter) .. => by
      refine compose (do return (← call s (.obj setter) (.obj a) [v]).run) (fun _ {_} => ?_)
      exact pure (.ret SetOutcome.applied)
    | _ => failure
  | none =>
    refine composeMissingIndex a (.str name) (fun owner => ?_)
    cases owner with
    | none => exact create
    | some => exact failure

/-- Invalid integer indices still convert the RHS, but never write the backing store. -/
private def invalidElement? (n : Nat) {a : Addr} {o : Obj} (name : String) (v : Val)
    (found : s.objAt a = some o) (view : IntegerView) (slot : o.integerView = some view) :
    Search (Run s (fun w => (setProp (Machine.call n) (.obj a) (.str name) v : M w Unit))) := do
  let index := integerIndex (.str name)
  if ok : o.proxy = none ∧ index.isCanonical = true ∧ view.validIntegerIndex? index = none then
    let conversion ← compose (Run.ofBlind (m := fun w => (lift (toNumber v) : M w Float)) fun _ => blind_lift _)
      (g := fun w _ => (pure () : M w Unit)) fun _ {_} => pure (.ret ())
    return ⟨merge conversion.reads [.object a], conversion.edits, conversion.outcome, fun w t region agree => by
      have here := (agree.object (a := a) (mem_merge.mpr (.inr (by simp)))).trans ((s.state_objAt a).trans found)
      have direct : inspectProxy (.obj a) t = .ok none t := by simp [inspectProxy, State.proxyOf, here, ok.1]
      have get : getNonProxyObj a t = .ok o t := by simp [getNonProxyObj, here, ok.1]
      have body := conversion.runs w t region (agree.mono fun _ mem => mem_merge.mpr (.inl mem))
      refine ⟨body.1, fun host => ?_⟩
      have element : view.setElement index v = (lift (toNumber v) >>= fun _ => pure () : M w Unit) := by
        simp only [IntegerView.setElement, ok.2.2]
      have actual := body.2 (host.mono fun _ mem => mem_merge.mpr (.inl mem))
      rw [← element] at actual
      simp only [setProp, M.bind_apply, show toKey (.str name) t = .ok (.str name) t from rfl, direct, get, slot]
      have canonical := ok.2.1
      unfold index at actual canonical
      cases h : integerIndex (.str name) <;> rw [h] at actual canonical <;> first | exact actual | contradiction⟩
  else failure

/-- Keep the own-data fast path. For accessors and misses, share the lookup
evidence between proxy exclusion and OrdinarySet. -/
private def setString? (n : Nat) (call : Invoke n) (base key v : Val) :
    Search (Run s (fun w => (setProp (Machine.call n) base key v : M w Unit))) :=
  match base, key with
  | .obj a, .str text =>
    match text.toString?, found : s.objAt a with
    | some name, some o =>
      match slot : o.integerView with
      | some view =>
        if same : text = (name : JSString) then by
          subst text
          exact invalidElement? n name v found view slot
        else failure
      | none =>
        match field : o.props.lookup (.str name) with
        | some (.data _ true ..) => setOwn? n (.obj a) (.str text) v
        | prop =>
          if ok : text = (name : JSString) ∧ a.region ≠ 0 ∧ o.proxy = none ∧
              (o.array && ((.str name : PropertyKey) == .str "length")) = false then do
            let result ← lookup? s a (.str name)
            let ⟨_, own, plain, ordinary⟩ := ok
            let step := ordinaryWrite? n call name v result <|
              match prop, index : ownIndexWrite o (.str name) with
              | none, some _ => pure (createOnReceiver n name v found field own plain ordinary slot index)
              | _, _ => failure
            let write ← compose step.run
              (g := fun w outcome => (outcome.requireSuccess : M w Unit)) fun outcome {_} =>
                match outcome with
                | .applied => pure (.ret ())
                | .rejected _ => Run.ofBlind fun _ => blind_throw _
            return ⟨merge (merge result.reads [.object a]) write.reads, write.edits, write.outcome,
              fun w t region agree => by
                have guards := agree.mono (ps := merge result.reads [.object a]) fun _ mem => mem_merge.mpr (.inl mem)
                have here := (guards.object (a := a) (mem_merge.mpr (.inr (by simp)))).trans ((s.state_objAt a).trans found)
                have info := result.correct t (guards.mono fun _ mem => mem_merge.mpr (.inl mem))
                have body := write.runs w t region (agree.mono fun _ mem => mem_merge.mpr (.inr mem))
                refine ⟨body.1, fun host => ?_⟩
                rw [ok.1, setProp_of_noProxy name v _ here plain slot info.1, M.bind_apply, step.same w t info.2]
                rw [← M.bind_apply]
                exact body.2 (host.mono fun _ mem => mem_merge.mpr (.inr mem))⟩
          else failure
    | _, _ => failure
  | _, _ => failure

/-- Numeric references use the same key as the runtime's ToString. -/
def setProperty? (n : Nat) (call : Invoke n) (base key v : Val) :
    Search (Run s (fun w => (setProp (Machine.call n) base key v : M w Unit))) :=
  match base, key with
  | .obj a, .num x => do
    return (← setString? n call (.obj a) (.str (Num.toString x)) v).cast fun _ _ _ _ => rfl
  | b, k => setString? n call b k v

private def readOwnProperty? (source : Addr) (k : PropertyKey) :
    Search (Run s (fun w => (readOwnProperty source k : M w (Option Property)))) := do
  (← object? source).bind fun o => do
    if plain : o.integerView = none then
      match answer : propertyAt s.base o k with
      | none => return ⟨[], [], .ok none, fun w t _ _ => ⟨trivial, fun _ => by
          rw [propertyAt_plain plain k t s.base, answer]; rfl⟩⟩
      | some (.known p) => return ⟨[], [], .ok p, fun w t _ _ => ⟨trivial, fun _ => by
          rw [propertyAt_plain plain k t s.base, answer]; rfl⟩⟩
      | _ => failure
    else failure

private def copySpreadKeys? (n : Nat) (call : Invoke n) (target source : Addr) (own : target.region ≠ 0) :
    (keys : List PropertyKey) → {s : Probe} →
      Search (Run s (fun w => (copySpreadKeys (Machine.call n) target source keys : M w Unit)))
  | [], _ => return .ret ()
  | k :: keys, _ => do
    tick
    -- Read the next own property from the state left by this getter and write.
    by
      refine compose (readOwnProperty? source k) (fun _ {_} => ?_)
      repeat' first
        | exact copySpreadKeys? n call target source own keys
        | exact getFrom? n call source k
        | exact createData? target k _ own
        | refine Run.branch (fun _ => ?_) (fun _ => ?_)
        | refine compose ?_ (fun _ {_} => ?_)

private def keyOrder? (source : Addr) (loop : Bool) :
    Search (Run s (fun w => (getForKeyOrder source loop : M w Obj))) := do
  (← object? source).bind fun o =>
    Run.branch (fun _ => failure) fun _ =>
      Run.branch (fun _ => failure) fun _ => return .ret o

private def startWatch? (watch : Bool) (a : Addr) (o : Obj) :
    Search (Run s (fun w => (startForInWatch watch a o : M w Unit))) :=
  Run.branch (fun _ => modifyObj? a _) fun _ => return .ret ()

/-- The runtime decides the enumeration order and which inherited keys are
shadowed. Track every level, including the writes that start revision watches. -/
private def levels? (watch : Bool) : (n : Nat) → (a : Addr) → {s : Probe} →
    Search (Run s (fun w => (forInLevels watch n a : M w (List ForInLevel))))
  | 0, _, _ => failure
  | n+1, a, _ => do
    tick
    by
      simp only [forInLevels]
      refine compose (keyOrder? _ _) (fun o {_} => ?_)
      refine Run.branch (fun _ => failure) (fun _ => ?_)
      refine compose (startWatch? _ _ _) (fun _ {_} => ?_)
      cases o.proto <;> repeat' first
        | exact levels? watch n _
        | exact pure (.ret _)
        | refine compose ?_ (fun _ {_} => ?_)

def forInKeys? (a : Addr) : Search (Run s (fun w => (forInKeys (.obj a) : M w Val))) := by
  simp only [forInKeys, forInBaseLevels, map_eq_pure_bind]
  repeat' first
    | exact levels? _ _ _
    | exact alloc? _
    | exact pure (.ret _)
    | refine compose ?_ (fun _ {_} => ?_)

def checkForInKeys? (a table : Addr) :
    Search (Run s (fun w => (checkForInKeys (.obj a) (.obj table) : M w Val))) := by
  simp only [checkForInKeys, requireObj, pure_bind, forInBaseLevels]
  repeat' first
    | exact object? _
    | exact levels? _ _ _
    | refine Run.branch (fun _ => pure (.ret _)) (fun _ => failure)
    | refine compose ?_ (fun _ {_} => ?_)

def copySpread? (n : Nat) (call : Invoke n) (target : Addr) (excluded : List Name) (v : Val) :
    Search (Run s (fun w => (copySpread (Machine.call n) target excluded v : M w Unit))) :=
  match v with
  | .obj source => do
    if own : target.region ≠ 0 then
      -- Let CoreJS filter the snapshot before any property reads.
      by
        simp only [copySpread, ownKeys]
        repeat' first
          | exact keyOrder? source false
          | exact copySpreadKeys? n call target source own _
          | exact pure (.ret _)
          | refine compose ?_ (fun _ {_} => ?_)
    else failure
  | .undef | .null | .bigint _ | .num _ | .bool _ | .symbol _ => return .ret ()
  | _ => failure

private def callable? (a : Addr) :
    Search (Run s (fun w => (do pure (isCallable (← getState) (.obj a)) : M w Bool))) :=
  let result := isCallable s.state (.obj a)
  return ⟨[.object a], [], .ok result, fun w t _ agree => ⟨trivial, fun _ => by
    change Res.ok (isCallable t (.obj a)) t = _
    rw [isCallable_object_agrees (s := s) (agree := agree)]
    rfl⟩⟩

private def descriptorField (n : Nat) (a : Addr) (k : String) {w : World} : M w (Option Val) := do
  if (← lookupProp a k).isSome then some <$> getProp (Machine.call n) (.obj a) (.str k)
  else pure none

private def field? (n : Nat) (call : Invoke n) (a : Addr) (k : String) :
    Search (Run s (fun w => (descriptorField n a k : M w (Option Val)))) := do
  let info ← lookup? s a k
  -- Presence leaves the state unchanged. Reuse its evidence only for this Get:
  -- a getter can change the descriptor before the next field is examined.
  (lookupRun info).bind fun _ =>
    Run.branch (fun _ => do
      let read : Run s (fun w => (getProp (Machine.call n) (.obj a) (.str k) : M w Val)) :=
        (← getFromLookup? n call info).cast fun _ _ _ _ => rfl
      read.then_ fun _ _ => blind_pure _) fun _ => return .ret none

private def flag? (n : Nat) (call : Invoke n) (a : Addr) (k : String) :
    Search (Run s (fun w => (do
      match ← descriptorField n a k with
      | some x => some <$> lift (toBoolean x w.hostObject)
      | none => pure none : M w (Option Bool)))) := do
  (← field? n call a k).bind fun
    | some (.bool b) => return .ret (some b)
    | none => return .ret none
    | _ => failure

private def accessor? (n : Nat) (call : Invoke n) (a : Addr) (k : String) :
    Search (Run s (fun w => (do
      match ← descriptorField n a k with
      | some (.host name) => unknown s!"host value {name} is inspected"
      | some (.error ..) => unknown "an engine error is inspected"
      | some .undef => pure (some .undef)
      | some f =>
        if isCallable (← getState) f then pure (some f)
        else Error.raiseTypeUnobserved s!"{k}ter must be a function"
      | none => pure none : M w (Option Val)))) := do
  (← field? n call a k).bind fun
    | none => return .ret none
    | some .undef => return .ret (some Val.undef)
    | some (.obj b) => do
      let test ← callable? b
      return (← test.bind (g := fun w ok => (if ok then pure (some (Val.obj b))
        else Error.raiseTypeUnobserved s!"{k}ter must be a function" : M w (Option Val)))
        fun _ => Run.branch (fun _ => return .ret _) fun _ => failure).cast fun _ _ _ _ => rfl
    | _ => failure

private def requireDesc? (d : Option Desc) : Search (Run s (fun w => (requireDesc d : M w Desc))) :=
  match d with
  | some desc => return .ret desc
  | none => failure

private def toDesc? (n : Nat) (call : Invoke n) (a : Addr) :
    Search (Run s (fun w => (toDesc (Machine.call n) (.obj a) : M w Desc))) := by
  -- The evaluator supplies the field names, order and final classification.
  simp only [toDesc, descriptorInput, requireObj, pure_bind]
  repeat' first
    | exact flag? n call a _
    | exact accessor? n call a _
    | exact field? n call a _
    | exact requireDesc? _
    | refine compose ?_ (fun _ {_} => ?_)

/-- Both Object APIs reject failed definitions with a realm-dependent
TypeError. Only their success continuations differ. -/
private def defineOne? {α : Type} (a : Addr) (k : PropertyKey) (d : Desc)
    (commit : ∀ w, (Obj → Obj) → M w α)
    (write : ∀ {t : Probe} update, Search (Run t (fun w => commit w update))) :
    Search (Run s (fun w => (defineOwnWith a k d Error.raiseTypeUnobserved (commit w) : M w α))) := do
  (← object? a).bind fun original =>
    Run.branch (fun _ => failure) fun _ =>
      Run.branch (fun _ => failure) fun _ =>
        Run.branch (fun _ => failure) fun _ => do
          (← Run.ofBlind fun _ => blind_lift (applyDesc (original.props.lookup k) d)).bind fun
            | none => failure
            | some _ => write _

private def writeDefinition? (a : Addr) (own : a.region ≠ 0) (update : Obj → Obj) :
    Search (Run s (fun w => (writeObj a update : M w Unit))) := do
  return (← modifyObj? a (Obj.withWrite update)).cast fun _ _ _ _ => congrFun (writeObj_of_region own _) _

/-- Use the evaluator's descriptor conversion and DefineOwnProperty branches.
Refuse unsupported conversions and realm-dependent TypeError creation. -/
def defineProperty? (n : Nat) (call : Invoke n) (args : List Val) :
    Search (Run s (fun w => (defineProperty (Machine.call n) false args : M w Val))) :=
  match args with
  | [.obj a, key, .obj desc] => do
    if own : a.region ≠ 0 then
      by
        simp only [defineProperty, List.getD, List.getElem?_cons_zero, List.getElem?_cons_succ,
          Option.getD_some, definitionTarget, requireObj, pure_bind, Bool.false_eq_true, ↓reduceIte]
        repeat' first
          | exact Run.ofBlind (m := fun w => (toKey key : M w PropertyKey)) fun _ => blind_lift _
          | exact toDesc? n call desc
          | exact defineOne? a _ _ (fun w update => (do writeObj a update; pure (.obj a) : M w Val))
              fun update => do (← writeDefinition? a own update).then_ fun _ _ => blind_pure _
          | refine compose ?_ (fun _ {_} => ?_)
    else failure
  | _ => failure

private def descriptor? (n : Nat) (call : Invoke n) (v : Val) :
    Search (Run s (fun w => (toDesc (Machine.call n) v : M w Desc))) :=
  match v with
  | .obj a => toDesc? n call a
  | _ => failure

/-- The keys are fixed, but each own descriptor is read after all effects
of converting earlier entries. No target definitions occur in this phase. -/
private def collectDefinitions? (n : Nat) (call : Invoke n) (source : Addr) :
    (keys : List PropertyKey) → {s : Probe} →
    Search (Run s (fun w => (collectDefineProperties (Machine.call n) (.obj source) keys :
      M w (List (PropertyKey × Desc)))))
  | [], _ => return .ret []
  | k :: keys, _ => do
    tick
    -- Unfold just this iteration. Each recursive leaf uses the smaller
    -- snapshot tail, from the state left by this branch.
    by
      simp only [collectDefineProperties]
      refine compose (readOwnProperty? source k) (fun own {_} => ?_)
      cases own <;> repeat' first
        | exact collectDefinitions? n call source keys
        | exact readProperty? n call source _
        | exact descriptor? n call _
        | exact pure (.ret _)
        | refine Run.branch (fun _ => ?_) (fun _ => ?_)
        | refine compose ?_ (fun _ {_} => ?_)

private def applyDefinitions? (target : Addr) (own : target.region ≠ 0) :
    (ds : List (PropertyKey × Desc)) → {s : Probe} →
    Search (Run s (fun w => (defineCollectedProperties target ds : M w Unit)))
  | [], _ => return .ret ()
  | (k, d) :: ds, _ => do
    tick
    -- Follow the runtime binds so each write sees the preceding edits.
    by
      simp only [defineCollectedProperties]
      repeat' first
        | exact applyDefinitions? target own ds
        | exact defineOne? target k d (fun _ => writeObj target) (fun update => writeDefinition? target own update)
        | refine compose ?_ (fun _ {_} => ?_)

private def definitionKeys? (source : Addr) :
    Search (Run s (fun w => (definePropertiesKeys (.obj source) : M w (List PropertyKey)))) := do
  (← keyOrder? source false).bind fun o => return .ret (Obj.orderedOwnKeys o)

/-- Follow the evaluator's binds, solving each operation with its own
footprint rule. An unrecognized effect leaves an unsolved goal here. -/
def defineProperties? (n : Nat) (call : Invoke n) (args : List Val) :
    Search (Run s (fun w => (objectDefineProperties (Machine.call n) args : M w Val))) :=
  match args with
  | .obj target :: .obj source :: _ => do
    if own : target.region ≠ 0 then
      by
        unfold objectDefineProperties
        simp only [List.getD, List.getElem?_cons_zero, List.getElem?_cons_succ, Option.getD_some,
          definitionTarget, requireObj, pure_bind]
        repeat' first
          | exact definitionKeys? source
          | exact collectDefinitions? n call source _
          | exact applyDefinitions? target own _
          | exact pure (.ret _)
          | refine compose ?_ (fun _ {_} => ?_)
    else failure
  | _ => failure

private def ordinaryInstance? (n : Nat) (call : Invoke n) (v : Val) (ctor : Addr) :
    Search (Run s (fun w => (ordinaryInstance (Machine.call n) v (.obj ctor) : M w Val))) :=
  match v with
  | .obj _ => by
    simp only [ordinaryInstance, chainContains]
    refine compose (readProperty? n call _ _) (fun proto {_} => ?_)
    cases proto with
    | obj _ =>
      simp only [requireObj, pure_bind]
      repeat' first
        | exact object? _
        | exact walkPrototype? _ _
        | exact pure (.ret _)
        | refine compose ?_ (fun _ {_} => ?_)
    | _ => exact failure
  | .error .. | .host _ | .checkerSymbol _ _ => failure
  | .undef | .null | .bool _ | .num _ | .str _ | .bigint _ | .symbol _ => return .ret _

private def hookTruth? (v : Val) : Search (Run s (fun w => (lift (toBoolean v w.hostObject) : M w Bool))) :=
  if plain : Val.isHost v = false then
    Run.ofBlind fun w => by rw [toBoolean_local plain w.hostObject World.probe.hostObject]; exact blind_lift _
  else failure

/-- Follow InstanceofOperator's binds: even a non-callable RHS can supply a
custom method. Lookup, callability and invocation each see the preceding edits. -/
def instanceOf? (n : Nat) (call : Invoke n) (v ctor : Val) :
    Search (Run s (fun w => (instanceOf (Machine.call n) v ctor : M w Val))) :=
  match ctor with
  | .obj _ => by
    simp only [instanceOf, requireObj, pure_bind]
    repeat' first
      | exact readProperty? n call _ _
      | exact callable? _
      | exact ordinaryInstance? n call _ _
      | exact (do return (← call _ _ _ _).run)
      | exact hookTruth? _
      | exact pure (.ret _)
      | exact Run.ofBlind fun _ => blind_throw _
      | refine Run.branch (fun _ => ?_) (fun _ => ?_)
      | refine compose ?_ (fun _ {_} => ?_)
  | _ => failure

end Debundle.Checker.Footprint
end
