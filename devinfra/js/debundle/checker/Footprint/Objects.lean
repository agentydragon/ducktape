module

public import Checker.Footprint.Prototype
public import Checker.Footprint.Symbolic
import CoreJS.Runtime.GuardedPropertyWrite

public section

/-! Object operations in the footprint interpreter. -/

namespace Debundle.Checker.Footprint

open CoreJS HostFree

variable {s : Probe}

/-- Strict delete inspects the own descriptor without invoking an accessor.
The realm's own objects may be sealed by a host promise. -/
def deleteProp? (base key : Val) : Search (Run s (fun w => (deleteProp base key : M w Val))) :=
  match base with
  | .obj a => do
    (← Run.ofBlind (m := fun w => (toKey key : M w PropertyKey)) fun _ => blind_lift _).bind fun k => do
      (← object? a).bind fun o =>
        Run.branch (fun _ => failure) fun _ =>
          match o.props.lookup k with
          | none => return .ret (Val.bool true)
          | some .unobserved => failure
          | some (.data ..) | some (.named ..) | some (.accessor ..) =>
            Run.branch (fun _ => do
              if own : a.region ≠ 0 then
                let f := fun (o : Obj) => { o with props := o.props.filter (·.1 != k) }
                return (← (← modifyObj? a (Obj.withWrite f)).then_
                  (g := fun w _ => (pure (Val.bool true) : M w Val)) fun _ _ => blind_pure _).cast
                  fun w _ _ _ => by rw [writeObj_of_region own]
              else failure) fun _ => Run.ofBlind fun _ => blind_throw _
  | _ => failure

abbrev Invoke (n : Nat) := ∀ (s : Probe) (f this : Val) (args : List Val),
  Search (Symbolic s (fun w _ => (Machine.call n f this args : M w Val)))

private def readDescriptor? (n : Nat) (call : Invoke n) (base : Val) (p : Option Property) :
    Search (Run s (fun w => (match p with
      | none => pure .undef
      | some (.data v ..) => pure v
      | some (.accessor .undef ..) => pure .undef
      | some (.accessor getter ..) => Machine.call n getter base []
      | some .unobserved => unknown "unobserved own property"
      | some (.named key ..) => do return .str ((← getState).display.render key) : M w Val))) :=
  match p with
  | none => return .ret Val.undef
  | some (.data v ..) => return .ret v
  | some (.accessor getter ..) =>
    match getter with
    | .undef => return .ret Val.undef
    | .obj a => do return (← call s (.obj a) base []).run
    | _ => failure
  | _ => failure

/-- A getter runs with the original receiver, including for an inherited property. -/
private def getFromLookup? (n : Nat) (call : Invoke n) {a : Addr} {k : PropertyKey} (lookup : Lookup s a k) :
    Search (Run s (fun w => (getFrom (Machine.call n) a (.obj a) k : M w Val))) := do
  let read ← readDescriptor? n call (.obj a) lookup.descriptor
  return ⟨merge lookup.reads read.reads, read.edits, read.outcome, fun w t region agree => by
    have info := lookup.correct t (agree.mono fun _ mem => mem_merge.mpr (.inl mem))
    have body := read.runs w t region (agree.mono fun _ mem => mem_merge.mpr (.inr mem))
    refine ⟨body.1, fun host => ?_⟩
    rw [getFrom_of_noProxy _ _ info.1]
    simp only [getOrdinaryFromWith, M.bind_apply, info.2]
    exact body.2 (host.mono fun _ mem => mem_merge.mpr (.inr mem))⟩

private def getFrom? (n : Nat) (call : Invoke n) (a : Addr) (k : PropertyKey) :
    Search (Run s (fun w => (getFrom (Machine.call n) a (.obj a) k : M w Val))) := do
  getFromLookup? n call (← lookup? s a k)

/-- Full ordinary lookup after the symbolic own-property fast path. -/
def readProperty? (n : Nat) (call : Invoke n) (a : Addr) (key : Val) :
    Search (Run s (fun w => (getProp (Machine.call n) (.obj a) key : M w Val))) := do
  (← Run.ofBlind (m := fun w => (toKey key : M w PropertyKey)) fun _ => blind_lift _).bind fun k =>
    getFrom? n call a k

/-- A fresh property write depends on the absence of a descriptor on every
object in the chain. In particular, it cannot skip an inherited setter. -/
def setProperty? (n : Nat) (base key v : Val) :
    Search (Run s (fun w => (setProp (Machine.call n) base key v : M w Unit))) :=
  match base, key with
  | .obj a, .str text =>
    match text.toString?, found : s.objAt a with
    | some name, some o =>
      match field : o.props.lookup (.str name) with
      | none =>
        if ok : text = (name : JSString) ∧ a.region ≠ 0 ∧ o.proxy = none ∧ o.array = false ∧
            o.integerView = none ∧ o.extensible = true ∧ (integerIndex (.str name)).isCanonical = false then do
          let result ← lookup? s a (.str name)
          if absent : result.descriptor = none then
            let f := Obj.withWrite (Obj.replaceData name v true true)
            return ⟨merge result.reads [.object a], [.replace a (f o)], .ok (), fun w t _ agree => by
              obtain ⟨rfl, own, plain, ordinary, view, extensible, nonIndex⟩ := ok
              have here := (agree.object (a := a) (mem_merge.mpr (.inr (by simp)))).trans ((s.state_objAt a).trans found)
              have miss := (result.correct t (agree.mono fun _ mem => mem_merge.mpr (.inl mem))).2
              rw [absent] at miss
              refine ⟨⟨by simp only [Edit.Fits, here, Option.isSome_some], trivial⟩, fun _ => ?_⟩
              rw [setProp_fresh name v _ here plain ordinary view extensible field nonIndex miss,
                writeObj_of_region own]
              exact modifyObj_at here f⟩
          else failure
        else failure
      | some _ => setOwn? n (.obj a) (.str text) v
    | _, _ => failure
  | _, _ => failure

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
    (← keyOrder? a true).bind fun o =>
      Run.branch (fun _ => failure) fun _ => do
        (← startWatch? watch a o).bind fun _ => by
          cases h : o.proto with
          | none => exact pure (.ret _)
          | some b => exact do (← levels? watch n b).then_ fun _ _ => blind_pure _

def forInKeys? (a : Addr) : Search (Run s (fun w => (forInKeys (.obj a) : M w Val))) := do
  (← levels? true 32 a).bind fun levels => do
    (← alloc? (forInKeyTable levels)).then_ fun _ _ => blind_pure _

def checkForInKeys? (a table : Addr) :
    Search (Run s (fun w => (checkForInKeys (.obj a) (.obj table) : M w Val))) := do
  (← object? table).bind fun _ => do
    (← levels? false 32 a).bind fun _ => Run.branch (fun _ => return .ret Val.undef) fun _ => failure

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
  let result := (s.objAt a).any fun o => o.proxy.map (·.callable) |>.getD o.code.isSome
  return ⟨[.object a], [], .ok result, fun w t _ agree => ⟨trivial, fun _ => by
    change Res.ok (isCallable t (.obj a)) t = _
    simp only [isCallable, agree.object (a := a) (by simp), s.state_objAt]; rfl⟩⟩

private def descriptorField (n : Nat) (a : Addr) (k : String) {w : World} : M w (Option Val) := do
  if (← lookupProp a k).isSome then some <$> getProp (Machine.call n) (.obj a) (.str k)
  else pure none

private def field? (n : Nat) (call : Invoke n) (a : Addr) (k : String) :
    Search (Run s (fun w => (descriptorField n a k : M w (Option Val)))) := do
  let info ← lookup? s a k
  let found : Run s (fun w => (lookupProp a k : M w (Option Property))) :=
    ⟨info.reads, [], .ok info.descriptor, fun _ t _ agree => ⟨trivial, fun _ => (info.correct t agree).2⟩⟩
  -- Presence leaves the state unchanged. Reuse its evidence only for this Get:
  -- a getter can change the descriptor before the next field is examined.
  found.bind fun _ =>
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
  | .obj a => do
    let proto : Run s (fun w => (getProp (Machine.call n) (.obj ctor) (.str "prototype") : M w Val)) :=
      (← getFrom? n call ctor (.str "prototype")).cast fun _ _ _ _ => rfl
    proto.bind fun
      | .obj target => do
        let object ← object? a
        return (← object.bind (g := fun w o => (do return Val.bool (← chainContains target o.proto) : M w Val))
          fun o => do
            let chain : Run _ (fun w => (chainContains target o.proto : M w Bool)) ←
              (← object? target).bind fun _ => walkPrototype? target o.proto
            chain.then_ (g := fun w b => (pure (Val.bool b) : M w Val)) fun b _ => blind_pure (Val.bool b)).cast fun _ _ _ _ => rfl
      | _ => failure
  | .error .. | .host _ => failure
  | .undef | .null | .bool _ | .num _ | .str _ | .bigint _ | .symbol _ => return .ret (Val.bool false)

/-- InstanceofOperator resolves @@hasInstance before testing callability. -/
def instanceOf? (n : Nat) (call : Invoke n) (v ctor : Val) :
    Search (Run s (fun w => (instanceOf (Machine.call n) v ctor : M w Val))) :=
  match ctor with
  | .obj a => do
    let method : Run s (fun w => (getProp (Machine.call n) (.obj a) (.symbol (.wellKnown .hasInstance)) : M w Val)) :=
      (← getFrom? n call a (.symbol (.wellKnown .hasInstance))).cast fun _ _ _ _ => rfl
    method.bind fun hook =>
      Run.branch (fun _ => do
        (← callable? a).bind fun _ =>
          Run.branch (fun _ => ordinaryInstance? n call v a) fun _ => return .ret (Val.bool false))
      fun _ =>
        Run.branch (fun _ => do
          (← callable? a).bind fun _ =>
            Run.branch (fun _ => ordinaryInstance? n call v a) fun _ => Run.ofBlind fun _ => blind_throw _)
        fun _ => do
          (← call _ hook (.obj a) [v]).run.bind fun result => do
            if plain : Val.isHost result = false then
              Run.ofBlind fun w => by
                rw [toBoolean_local plain w.hostObject World.probe.hostObject]
                exact (blind_lift _).bind fun _ => blind_pure _
            else failure
  | _ => failure

end Debundle.Checker.Footprint
end
