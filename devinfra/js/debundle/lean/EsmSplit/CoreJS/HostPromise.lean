import EsmSplit.CoreJS.StableIntrinsic
import EsmSplit.CoreJS.ThrowEquivalent

/-!
# Host promises

A host promise is one named assumption about the host. All promises are in one
flat list. A bundle such as `standard-globals` is a promise too: it stands for
the promises it implies. A run assumes the promises it is given
(`--host-promise`) and everything they imply. Every promise is a hypothesis of
`HostPromise.Worlds`, never an axiom.
-/

namespace CoreJS

inductive HostPromise where
  | intrinsic (d : StableIntrinsic)
  /-- Every module's `import.meta` lacks the own property `key` throughout the
  run. Its prototype is `null` (ECMA-262 `GetImportMeta`), so `import.meta.<key>`
  is `undefined` without effects in every module, and lowering it to one host
  read (`HostRef.importMeta`) is faithful. HTML's `HostGetImportMetaProperties`
  provides only `url` and `resolve`. -/
  | importMetaAbsent (key : String)
  /-- Reading the global binding `name` returns the host value `identity` and has
  no observable effects throughout initialization. -/
  | unreplacedBinding (name identity : String)
  /-- In any ECMAScript host, the standard global bindings the implied
  descriptors name still hold their intrinsics when the bundle initializes. -/
  | standardGlobals
  /-- The host starts with the native Array iterator and next descriptors.
  These two intrinsic prototype records stay unchanged during initialization. -/
  | nativeArrayIteration
  /-- The ordinary-object root has a null prototype and lacks the given own
  string key throughout initialization. The promise leaves other keys unrestricted. -/
  | objectPrototypeOwnAbsent (key : String)
  deriving DecidableEq

namespace HostPromise

def id : HostPromise → String
  | .intrinsic d => d.id
  | .importMetaAbsent key => s!"import-meta-absent-{key}"
  | .unreplacedBinding name _ => s!"unreplaced-{name}"
  | .standardGlobals => "standard-globals"
  | .nativeArrayIteration => "native-array-iteration"
  | .objectPrototypeOwnAbsent key => s!"object-prototype-own-absent:{key}"

/-- The global binding of the intrinsic collection constructor `k` is unreplaced. -/
def unreplacedCollection (k : CollectionKind) : HostPromise :=
  .unreplacedBinding k.global k.identity

/-- The promises this one stands for. Each is itself implication-free. -/
def implies : HostPromise → List HostPromise
  | .standardGlobals =>
    .intrinsic .standardMathPI :: .intrinsic .unreplacedSymbol :: CollectionKind.all.map unreplacedCollection
  | _ => []

def Satisfied : HostPromise → World → Prop
  | .intrinsic d, w => d.Satisfied w
  | .importMetaAbsent key, w => w.StableRead (.importMeta key) .undef
  | .unreplacedBinding name identity, w => w.StableRead (.binding name) (.identity identity)
  | .nativeArrayIteration, w =>
    w.sealedBy arrayProto = some "native-array-iteration" ∧
      w.sealedBy arrayIteratorProto = some "native-array-iteration"
  | .objectPrototypeOwnAbsent key, w =>
    (.str key, (.objectPrototypeOwnAbsent key : HostPromise).id) ∈ w.absentRootKeys
  | .standardGlobals, w =>
    StableIntrinsic.standardMathPI.Satisfied w ∧ StableIntrinsic.unreplacedSymbol.Satisfied w ∧
      ∀ k ∈ CollectionKind.all, w.StableRead (.binding k.global) (.identity k.identity)

theorem implied_satisfied {p q : HostPromise} {w : World} (hp : p.Satisfied w) (hq : q ∈ p.implies) :
    q.Satisfied w := by
  cases p with
  | standardGlobals =>
    simp only [implies, List.mem_cons, List.mem_map] at hq
    rcases hq with rfl | rfl | ⟨k, hk, rfl⟩
    · exact hp.1
    · exact hp.2.1
    · exact hp.2.2 k hk
  | intrinsic _ | importMetaAbsent _ | unreplacedBinding _ _ | nativeArrayIteration
  | objectPrototypeOwnAbsent _ => simp [implies] at hq

abbrev Worlds (ps : List HostPromise) (w : World) : Prop :=
  ∀ p ∈ ps, p.Satisfied w

def text : HostPromise → String
  | .intrinsic d => d.assumption
  | .importMetaAbsent key =>
    s!"import-meta-absent-{key}: Throughout the run, no module's import.meta object has an own property {key}; its prototype is null (ECMA-262), so import.meta.{key} evaluates to undefined with no observable effects in every module. HTML hosts provide only url and resolve."
  | .unreplacedBinding name identity =>
    s!"unreplaced-{name}: Throughout initialization, reading the global binding {name} returns the unreplaced intrinsic {identity} and has no observable effects."
  | .nativeArrayIteration =>
    "native-array-iteration: Initialization starts with the native %Array.prototype%[Symbol.iterator] and %ArrayIteratorPrototype%.next own data properties. Neither prototype object changes during initialization."
  | .objectPrototypeOwnAbsent key =>
    s!"Throughout initialization, %Object.prototype% has a null prototype and has no own property named {repr key}."
  | .standardGlobals =>
    "standard-globals: In any ECMAScript host, the standard global bindings that the promises it implies name still hold their intrinsics when the bundle initializes."

/-- `ps` and everything they imply. -/
def closure (ps : List HostPromise) : List HostPromise :=
  ps.flatMap fun p => p :: p.implies

theorem closure_worlds {ps : List HostPromise} {w : World} (h : Worlds ps w) : Worlds (closure ps) w := by
  intro q hq
  simp only [closure, List.mem_flatMap, List.mem_cons] at hq
  obtain ⟨p, hp, rfl | implied⟩ := hq
  · exact h _ hp
  · exact implied_satisfied (h _ hp) implied

/-- The stable intrinsics `ps` promise directly or by implication, for checks that use only those. -/
def intrinsics (ps : List HostPromise) : List StableIntrinsic :=
  (closure ps).filterMap fun
    | .intrinsic d => some d
    | _ => none

theorem intrinsics_worlds {ps : List HostPromise} {w : World} (h : Worlds ps w) :
    StableIntrinsic.Worlds (intrinsics ps) w := by
  intro d hd
  simp only [intrinsics, List.mem_filterMap] at hd
  obtain ⟨p, hp, found⟩ := hd
  cases p with
  | intrinsic d' =>
    cases found
    exact closure_worlds h _ hp
  | importMetaAbsent _ | unreplacedBinding _ _ | standardGlobals | nativeArrayIteration
  | objectPrototypeOwnAbsent _ => cases found

/-- Stable intrinsics given as promises hold where the intrinsics do. -/
theorem ofIntrinsics_worlds {ds : List StableIntrinsic} {w : World} (h : StableIntrinsic.Worlds ds w) :
    Worlds (ds.map .intrinsic) w := by
  intro p hp
  simp only [List.mem_map] at hp
  obtain ⟨d, hd, rfl⟩ := hp
  exact h d hd

/-- The `import.meta` keys some promise in `ps` makes absent in every module. -/
def importMetaAbsentKeys (ps : List HostPromise) : List String :=
  (closure ps).filterMap fun
    | .importMetaAbsent key => some key
    | _ => none

/-- The host reads a promise fixes, with the result it fixes for each. A bundle
fixes them through its implications. -/
def reads : HostPromise → List (HostRef × HostValue)
  | .intrinsic d =>
    (.binding d.binding, .identity d.owner) ::
      (if d.constant then [] else [(.property d.owner d.key, d.value)])
  | .importMetaAbsent key => [(.importMeta key, .undef)]
  | .unreplacedBinding name identity => [(.binding name, .identity identity)]
  | .standardGlobals | .nativeArrayIteration | .objectPrototypeOwnAbsent _ => []

/-- The CLI's fixed promise names. Key-specific promises are parsed by `ofId`. -/
def catalog : List HostPromise :=
  [.standardGlobals, .importMetaAbsent "env", .nativeArrayIteration, .intrinsic .objectFreeze,
    .intrinsic .objectDefineProperty]

def ofId (name : String) : Except String HostPromise :=
  let keyPrefix := "object-prototype-own-absent:"
  if name.startsWith keyPrefix then
    pure (.objectPrototypeOwnAbsent (name.drop keyPrefix.length).toString)
  else
    match catalog.find? (·.id == name) with
    | some p => pure p
    | none => throw s!"unknown host promise `{name}` (known: {", ".intercalate (catalog.map (·.id))}, {keyPrefix}<key>)"

end HostPromise

/-- The promises in force for a run: the given ones, then what they imply. Each
entry names the given promise that implies it, if any. -/
structure HostPromises where
  entries : List (HostPromise × Option String) := []

namespace HostPromises

/-- The promises given directly. Their closure is everything in force. -/
def given (a : HostPromises) : List HostPromise :=
  a.entries.filterMap fun (p, by_) => if by_.isNone then some p else none

private def source : Option String → String
  | none => "given"
  | some by_ => s!"implied by `{by_}`"

private def insert (a : HostPromises) (p : HostPromise) (impliedBy : Option String) :
    Except String HostPromises := do
  if let some (_, by_) := a.entries.find? (·.1.id == p.id) then
    throw s!"host promise `{p.id}` is given twice (already {source by_})"
  for (q, by_) in a.entries do
    for (ref, value) in p.reads do
      for (ref', value') in q.reads do
        if ref == ref' && value != value' then
          throw s!"host promise `{p.id}` contradicts `{q.id}` ({source by_}) on the same host read"
  return { entries := a.entries ++ [(p, impliedBy)] }

/-- Give one more promise, with what it implies. A promise already in force, or
one fixing a host read that a promise in force fixes to another result, is refused. -/
def add (a : HostPromises) (p : HostPromise) : Except String HostPromises := do
  p.implies.foldlM (fun acc q => acc.insert q (some p.id)) (← a.insert p none)

end HostPromises

instance : Repr HostPromise where
  reprPrec p prec := reprPrec p.id prec

namespace LinkedBehavior

theorem ScheduleEquivalent.mono {level : Guarantee} {worlds worlds' : World → Prop} {a b : Program}
    (h : ScheduleEquivalent level worlds a b) (sub : ∀ w, worlds' w → worlds w) :
    ScheduleEquivalent level worlds' a b := by
  cases level with
  | allOutcomes => exact fun w hw => h w (sub w hw)
  | normalCompletion => exact fun w hw => h w (sub w hw)

end LinkedBehavior

end CoreJS
