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
  /-- Named, inspectable rows of stable reference and type observations. -/
  | observations (name : String) (facts : HostPremises)
  /-- The ordinary-object root has a null prototype and lacks the given own
  string key throughout initialization. The promise leaves other keys unrestricted. -/
  | objectPrototypeOwnAbsent (key : String)
  deriving DecidableEq

namespace HostPromise

def id : HostPromise → String
  | .observations name _ => name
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
  | .observations _ facts, w => facts.Satisfied w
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
  | objectPrototypeOwnAbsent _ | observations _ _ => simp [implies] at hq

abbrev Worlds (ps : List HostPromise) (w : World) : Prop :=
  ∀ p ∈ ps, p.Satisfied w

def text : HostPromise → String
  | .observations name facts => name ++ ": " ++ "; ".intercalate facts.assumptions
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
  | objectPrototypeOwnAbsent _ | observations _ _ => cases found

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
  | .observations _ facts => facts.refs
  | .intrinsic d =>
    (.binding d.binding, .identity d.owner) ::
      (if d.constant then [] else [(.property d.owner d.key, d.value)])
  | .importMetaAbsent key => [(.importMeta key, .undef)]
  | .unreplacedBinding name identity => [(.binding name, .identity identity)]
  | .standardGlobals | .nativeArrayIteration | .objectPrototypeOwnAbsent _ => []

/-- Gather just the observable facts justified by the selected promises. In
particular, a stable read does not itself establish the type of its result. -/
def premisesFor (ps : List HostPromise) : HostPremises :=
  let rows := closure ps
  let typed := rows.filterMap fun | .observations _ facts => some facts | _ => none
  { refs := rows.flatMap reads, typeofBindings := typed.flatMap (·.typeofBindings),
    typeofIdentities := typed.flatMap (·.typeofIdentities) }

/-- Admit a read only when it is in the premise table satisfied by the world. -/
private def readEvidence {w : World} {facts : HostPremises} (h : facts.Satisfied w) (r : HostRef) (v : HostValue) :
    Option (PLift (w.StableRead r v)) :=
  if found : facts.refs.lookup r = some v then some ⟨h.2.1 r v found⟩ else none

private def intrinsicEvidence {w : World} {facts : HostPremises} (h : facts.Satisfied w) (d : StableIntrinsic) :
    Option (PLift (d.Satisfied w)) := do
  let ⟨binding⟩ ← readEvidence h (.binding d.binding) (.identity d.owner)
  if constant : d.constant = false then
    let ⟨member⟩ ← readEvidence h (.property d.owner d.key) d.value
    return ⟨binding, fun _ => member⟩
  else return ⟨binding, fun bad => False.elim (constant bad)⟩

/-- Evidence for the promises expressible as stable world observations. Sealed
heap records require separate evidence, not just equal answers to lookups. -/
private def observationEvidence {w : World} {facts : HostPremises} (h : facts.Satisfied w) :
    (p : HostPromise) → Option (PLift (p.Satisfied w))
  | .observations _ required =>
    if included : facts.covers required then some ⟨h.of_covers included⟩ else none
  | .intrinsic d => intrinsicEvidence h d
  | .unreplacedBinding n id => readEvidence h (.binding n) (.identity id)
  | .importMetaAbsent k => readEvidence h (.importMeta k) .undef
  | .standardGlobals => do
    let ⟨math⟩ ← intrinsicEvidence h .standardMathPI
    let ⟨symbol⟩ ← intrinsicEvidence h .unreplacedSymbol
    if cs : ∀ k ∈ CollectionKind.all, facts.refs.lookup (.binding k.global) = some (.identity k.identity) then
      return ⟨math, symbol, fun k hk => h.2.1 _ _ (cs k hk)⟩
    else none
  | .nativeArrayIteration | .objectPrototypeOwnAbsent _ => none

def admitObservations {facts : HostPremises} {w : World} (h : facts.Satisfied w) :
    (ps : List HostPromise) → Except String (PLift (Worlds ps w))
  | [] => .ok ⟨by intro p hp; cases hp⟩
  | p :: ps => do
    let some ⟨first⟩ := observationEvidence h p | throw s!"startup observations do not establish {p.id}"
    let ⟨rest⟩ ← admitObservations h ps
    return ⟨by
      intro q hq
      rcases List.mem_cons.mp hq with rfl | member
      · exact first
      · exact rest q member⟩

private def bindings (rows : List (String × String)) : List (HostRef × HostValue) :=
  rows.map fun (n,id) => (.binding n, .identity id)

private def sameNames (names : List String) := names.map fun n => (n,n)

private def methods (owner : String) (keys : List String) : List (HostRef × HostValue) :=
  keys.map fun k => (.property owner k, .identity s!"{owner}.{k}")

/-- Additional observations in an unreplaced ECMAScript realm. The Symbol,
Math and collection binding reads already come from `standard-globals`. -/
def ecmascriptStartup : HostPromise := Id.run do
  let arrays := ["Uint8Array", "Uint16Array", "Int32Array", "Uint32Array"]
  let types := fun (names : List String) => names.map fun n => (n, "function")
  return .observations "ecmascript-startup" {
    typeofIdentities := types (["Proxy", "%Error%", "%Promise%",
      "Array.prototype.at", "Math.clz32", "intrinsic.Object.is", "intrinsic.Object.assign",
      "Error.isError", "Error.prototype.toString"] ++ arrays)
    refs := bindings ([("Object", "intrinsic.Object"), ("Array", "intrinsic.Array"), ("RegExp", "intrinsic.RegExp"),
      ("Error", "%Error%"), ("Promise", "%Promise%")] ++ sameNames
      (["Date", "String", "Number", "Proxy", "parseInt", "encodeURIComponent"] ++ arrays)) ++
      methods "intrinsic.Object" ["assign", "create", "defineProperty", "is", "getOwnPropertyDescriptor",
        "getOwnPropertyNames", "getPrototypeOf", "keys", "values", "prototype"] ++
      methods "intrinsic.Array" ["isArray", "prototype"] ++
      methods "Symbol" ["replace", "split", "isConcatSpreadable"] ++ methods "Date" ["now"] ++ methods "Math" ["clz32"] ++
      [(.property "Math" "LN2", .number 0x3fe62e42fefa39ef),
       (.property "String.fromCharCode" "apply", .identity "Function.prototype.apply"),
       (.property "intrinsic.Object.assign" "apply", .identity "Function.prototype.apply"),
       (.property "Object.prototype.hasOwnProperty" "call", .identity "Function.prototype.call")] }

/-- Selected Web APIs in a Window deployment. Optional capabilities such as
Worker and clipboard availability still require separate deployment evidence. -/
def windowStartup : HostPromise := Id.run do
  let functions := ["reportError", "setTimeout", "clearTimeout", "queueMicrotask", "MessageChannel",
    "AbortController", "requestAnimationFrame", "HTMLCanvasElement"]
  let objects := ["document", "location", "navigator", "performance"]
  let aliases := HostProfile.aliases.map fun n => (n, "window")
  let globals := aliases ++ sameNames (objects ++ functions) ++ [("DOMException", "%DOMException%")]
  let windowMembers := aliases ++ sameNames ["document", "location", "navigator", "queueMicrotask",
    "AbortController", "requestAnimationFrame"] ++ [("DOMException", "%DOMException%"), ("Object", "intrinsic.Object"),
    ("Error", "%Error%"), ("Promise", "%Promise%")]
  let typed := fun (t : String) (names : List String) => names.map fun n => (n,t)
  return .observations "window-startup" {
    typeofIdentities := typed "object" ("window" :: objects) ++ typed "function" (functions ++ ["%DOMException%",
      "Performance.prototype.now", "get DOMException.prototype.code", "get DOMException.prototype.name",
      "get DOMException.prototype.message"])
    refs := bindings globals ++ (windowMembers.map fun (k,id) => (.property "window" k, .identity id)) ++
      [(.property "document" "getElementById", .identity "Document.prototype.getElementById"),
       (.property "document" "nodeType", .number 0x4022000000000000),
       (.property "performance" "now", .identity "Performance.prototype.now"),
       (.property "HTMLCanvasElement" "prototype", .identity "HTMLCanvasElement.prototype")] ++
      (["window", "document"].flatMap fun owner => ["addEventListener", "removeEventListener"].map fun k =>
        (.property owner k, .identity s!"EventTarget.prototype.{k}")) }

/-- The CLI's fixed promise names. Key-specific promises are parsed by `ofId`. -/
def catalog : List HostPromise :=
  [ecmascriptStartup, windowStartup, .standardGlobals, .importMetaAbsent "env", .nativeArrayIteration, .intrinsic .objectFreeze,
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
  -- Check the whole set, including two different values for the same key
  -- inside a proposed observation bundle. Identical rows are compatible.
  let conflicts {α β : Type} [BEq α] [BEq β] (a b : List (α × β)) :=
    a.any fun (k,v) => b.any fun (k',v') => k == k' && v != v'
  for (q, by_) in (p, impliedBy) :: a.entries do
    if conflicts p.reads q.reads then
      throw s!"host promise `{p.id}` contradicts `{q.id}` ({source by_}) on the same host read"
    if let .observations _ x := p then
      if let .observations _ y := q then
        if conflicts x.typeofBindings y.typeofBindings || conflicts x.typeofIdentities y.typeofIdentities then
          throw s!"host promise `{p.id}` contradicts `{q.id}` ({source by_}) on the same typeof observation"
  let entries := a.entries ++ [(p, impliedBy)]
  let tables := entries.filterMap fun | (.observations _ facts, _) => some facts | _ => none
  let identities := tables.flatMap (·.typeofIdentities)
  for (id,t) in identities do
    if (intrinsicType? id).any (· != t) then
      throw s!"host promise `{p.id}` contradicts the intrinsic type of {id}"
  let globals := tables.flatMap (·.typeofBindings)
  for (q,_) in entries do
    for (ref,v) in q.reads do
      if let .binding n := ref then
        if let some t := globals.lookup n then
          if (v.typeof? (fun id => identities.lookup id)).any (· != t) then
            throw s!"host promise `{p.id}` contradicts the type of the value read from {n}"
  return { entries }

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
