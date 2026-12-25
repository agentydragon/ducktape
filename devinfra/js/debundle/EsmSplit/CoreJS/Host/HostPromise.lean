module

public import EsmSplit.CoreJS.Host.SharedMeta
public import EsmSplit.CoreJS.Runtime.ECMAScript.Premises
public import EsmSplit.CoreJS.Runtime.Web.Window.Premises
public import EsmSplit.CoreJS.StableIntrinsicDescriptor

@[expose] public section

/-!
# Host promises

A host promise is one named assumption about the host. All promises are in one
flat list. A group such as `ecmascript` states its world observations directly.
Those rows may also establish facts used by individual checker rules. A run assumes the promises it is given
(a spec's `host` section or `--host-promise`) and everything they imply. Every promise is a hypothesis of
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
  /-- In every module, reading `import.meta.require` has no effects, and calling it with an absolute
  path does the same. One host read (`HostRef.importMeta`) stands for the callee of such a call. Nothing else
  about the function is promised, not even that two modules get the same object. -/
  | importMetaAbsoluteRequire
  /-- Reading the global binding `name` returns the host value `identity` and has
  no observable effects throughout initialization. -/
  | unreplacedBinding (name identity : String)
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
  | .importMetaAbsoluteRequire => "import-meta-absolute-require"
  | .unreplacedBinding name _ => s!"unreplaced-{name}"
  | .nativeArrayIteration => "native-array-iteration"
  | .objectPrototypeOwnAbsent key => s!"object-prototype-own-absent:{key}"

/-- The global binding of the intrinsic collection constructor `k` is unreplaced. -/
def unreplacedCollection (k : CollectionKind) : HostPromise :=
  .unreplacedBinding k.global k.identity

def Satisfied : HostPromise → World → Prop
  | .observations _ facts, w => facts.Satisfied w
  | .intrinsic d, w => d.Satisfied w
  | .importMetaAbsent key, w => w.StableRead (.importMeta key) .undef
  | .importMetaAbsoluteRequire, w => w.StableRead (.importMeta "require") (.identity "import.meta.require")
  | .unreplacedBinding name identity, w => w.StableRead (.binding name) (.identity identity)
  | .nativeArrayIteration, w =>
    w.sealedBy arrayProto = some "native-array-iteration" ∧
      w.sealedBy arrayIteratorProto = some "native-array-iteration"
  | .objectPrototypeOwnAbsent key, w =>
    (.str key, (.objectPrototypeOwnAbsent key : HostPromise).id) ∈ w.absentRootKeys
/-- Evidence is a projection from one table of observations; checker rules
and the executable replay therefore agree on each stable binding read. -/
abbrev Evidence (facts : HostPremises) (P : World → Prop) :=
  PLift (∀ w, facts.Satisfied w → P w)

def readEvidence (facts : HostPremises) (r : HostRef) (v : HostValue) :
    Option (Evidence facts (fun w => w.StableRead r v)) :=
  if found : facts.refs.lookup r = some v then some ⟨fun _ h => h.2.1 r v found⟩ else none

def observationEvidence (facts : HostPremises) :
    (p : HostPromise) → Option (Evidence facts p.Satisfied)
  | .observations _ required =>
    if included : facts.covers required then some ⟨fun _ h => h.of_covers included⟩ else none
  | .intrinsic d => do
    let ⟨binding⟩ ← readEvidence facts (.binding d.binding.name) (.identity d.binding.identity.handle)
    if constant : d.constant = false then
      let ⟨member⟩ ← readEvidence facts (.property d.binding.identity.handle d.property.key) d.property.value
      return ⟨fun w h => ⟨binding w h, fun _ => member w h⟩⟩
    else return ⟨fun w h => ⟨binding w h, fun bad => False.elim (constant bad)⟩⟩
  | .unreplacedBinding n id => readEvidence facts (.binding n) (.identity id)
  | .importMetaAbsent k => readEvidence facts (.importMeta k) .undef
  | .importMetaAbsoluteRequire => readEvidence facts (.importMeta "require") (.identity "import.meta.require")
  | .nativeArrayIteration | .objectPrototypeOwnAbsent _ => none

def methodPromises : List HostPromise :=
  [.intrinsic .objectFreeze, .intrinsic .objectDefineProperty, .intrinsic .objectDefineProperties, .intrinsic .mathMin]

/-- The named facts consumed by existing initializer rules. Project them
only when the selected observations actually establish them. -/
def implies : HostPromise → List HostPromise
  | .observations _ facts =>
    let candidates := .intrinsic .standardMathPI :: .intrinsic .unreplacedSymbol ::
      (methodPromises ++ CollectionKind.all.map unreplacedCollection)
    candidates.filter fun q => (observationEvidence facts q).isSome
  | _ => []

theorem implied_satisfied {p q : HostPromise} {w : World} (hp : p.Satisfied w) (hq : q ∈ p.implies) :
    q.Satisfied w := by
  cases p with
  | observations name facts =>
    have yes := (List.mem_filter.mp hq).2
    cases found : observationEvidence facts q with
    | none => simp [found] at yes
    | some proof => exact proof.down w hp
  | _ => simp [implies] at hq

abbrev Worlds (ps : List HostPromise) (w : World) : Prop :=
  ∀ p ∈ ps, p.Satisfied w

/-- Constructor admission uses only the selected observation tables. A
standalone named promise or an implied descriptor is not such a table.
Keep the witness independent of the world until the caller specializes it. -/
def observedBinding? (ps : List HostPromise) (binding identity : String) :
    Option (PLift (∀ w, Worlds ps w → w.StableRead (.binding binding) (.identity identity))) :=
  ps.attach.findSome? fun
    | ⟨.observations _ obs, mem⟩ => do
      let ⟨read⟩ ← readEvidence obs (.binding binding) (.identity identity)
      return ⟨fun w hw => read w (hw _ mem)⟩
    | _ => none

/-- `%Object%.prototype` leads a program to built-in objects that the model holds
in memory with their standard content. `Satisfied` speaks only of reads that the
host answers, so the assumption about that content is stated here. -/
def standardObjects (facts : HostPremises) : List String :=
  if facts.refs.any (·.1 == .property IntrinsicName.object "prototype") then
    ["the built-in objects start with their standard properties and attributes, so no code changed them before the program"]
  else []

def text : HostPromise → String
  | .observations name facts => name ++ ": " ++ "; ".intercalate (standardObjects facts ++ facts.assumptions)
  | .intrinsic d => d.assumption
  | .importMetaAbsent key =>
    s!"import-meta-absent-{key}: Throughout the run, no module's import.meta object has an own property {key}; its prototype is null (ECMA-262), so import.meta.{key} evaluates to undefined with no observable effects in every module. HTML hosts provide only url and resolve."
  | .importMetaAbsoluteRequire =>
    "import-meta-absolute-require: Throughout the run, reading import.meta.require has no observable effects in any module, and calling import.meta.require(path) with an absolute path does the same whichever module calls it: it loads the same file, returns the same value or throws the same error, and does not tell the loaded code who asked. Bun's function does this for ES modules, but a CommonJS file sees its caller in module.parent. Browsers and Node.js have no such function."
  | .unreplacedBinding name identity =>
    s!"unreplaced-{name}: Throughout initialization, reading the global binding {name} returns the unreplaced intrinsic {identity} and has no observable effects."
  | .nativeArrayIteration =>
    "native-array-iteration: Initialization starts with the native %Array.prototype%[Symbol.iterator] and %ArrayIteratorPrototype%.next own data properties. Neither prototype object changes during initialization."
  | .objectPrototypeOwnAbsent key =>
    s!"Throughout initialization, %Object.prototype% has a null prototype and has no own property named {repr key}."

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
  | importMetaAbsent _ | importMetaAbsoluteRequire | unreplacedBinding _ _ | nativeArrayIteration
  | objectPrototypeOwnAbsent _ | observations _ _ => cases found

/-- Stable intrinsics given as promises hold where the intrinsics do. -/
theorem ofIntrinsics_worlds {ds : List StableIntrinsic} {w : World} (h : StableIntrinsic.Worlds ds w) :
    Worlds (ds.map .intrinsic) w := by
  intro p hp
  simp only [List.mem_map] at hp
  obtain ⟨d, hd, rfl⟩ := hp
  exact h d hd

/-- The uses of `import.meta` that some promise in `ps` makes the same in every module. -/
def sharedMeta (ps : List HostPromise) : List SharedMeta :=
  (closure ps).filterMap fun
    | .importMetaAbsent key => some (.absentKey key)
    | .importMetaAbsoluteRequire => some .absoluteRequire
    | _ => none

/-- The stable read results stated by a promise. -/
def reads : HostPromise → List (HostRef × HostValue)
  | .observations _ facts => facts.refs
  | .intrinsic d =>
    (.binding d.binding.name, .identity d.binding.identity.handle) ::
      (if d.constant then [] else [(.property d.binding.identity.handle d.property.key, d.property.value)])
  | .importMetaAbsent key => [(.importMeta key, .undef)]
  | .importMetaAbsoluteRequire => [(.importMeta "require", .identity "import.meta.require")]
  | .unreplacedBinding name identity => [(.binding name, .identity identity)]
  | .nativeArrayIteration | .objectPrototypeOwnAbsent _ => []

def omitReads (written : List HostRef) (p : HostPromise) :
    Option ((q : HostPromise) ×' (∀ w, p.Satisfied w → q.Satisfied w)) :=
  if !p.reads.any (fun (r, _) => written.contains r) then some ⟨p, fun _ h => h⟩
  else match p with
  | .observations name facts =>
    let kept := {facts with refs := facts.refs.filter fun (r, _) => !written.contains r}
    if covered : facts.covers kept then
      some ⟨.observations name kept, fun _ h => HostPremises.Satisfied.of_covers h covered⟩
    else none
  | _ => none

/-- Remove observations contradicted by writes in the supplied source. The returned
proof lets the checker use the remaining premises under the original deployment contract. -/
def withoutReads (written : List HostRef) : (ps : List HostPromise) →
    (qs : List HostPromise) ×' (∀ w, Worlds ps w → Worlds qs w)
  | [] => ⟨[], fun _ h => h⟩
  | p :: ps =>
    let ⟨rest, valid⟩ := withoutReads written ps
    match omitReads written p with
    | none => ⟨rest, fun w h => valid w (fun r hr => h r (List.mem_cons_of_mem _ hr))⟩
    | some ⟨q, established⟩ => ⟨q :: rest, fun w h r hr => by
        rcases List.mem_cons.mp hr with rfl | member
        · exact established w (h p (by simp))
        · exact valid w (fun r hr => h r (List.mem_cons_of_mem _ hr)) r member⟩

/-- Gather just the observable facts justified by the selected promises. In
particular, a stable read does not itself establish the type of its result. -/
def premisesFor (ps : List HostPromise) : HostPremises :=
  let typed := ps.filterMap fun | .observations _ facts => some facts | _ => none
  { refs := ps.flatMap reads, typeofBindings := typed.flatMap (·.typeofBindings),
    typeofIdentities := typed.flatMap (·.typeofIdentities) }

def admitObservations {facts : HostPremises} {w : World} (h : facts.Satisfied w) :
    (ps : List HostPromise) → Except String (PLift (Worlds ps w))
  | [] => .ok ⟨by intro p hp; cases hp⟩
  | p :: ps => do
    let some ⟨first⟩ := observationEvidence facts p | throw s!"startup observations do not establish {p.id}"
    let ⟨rest⟩ ← admitObservations h ps
    return ⟨by
      intro q hq
      rcases List.mem_cons.mp hq with rfl | member
      · exact first w h
      · exact rest q member⟩

def ecmascript := HostPromise.observations "ecmascript" HostPremises.ecmascript

def ecmascriptGlobal := HostPromise.observations "ecmascript-global" HostPremises.ecmascriptGlobal

def windowStartup := HostPromise.observations "window-startup" HostPremises.windowStartup

/-- An effect-free `typeof` observation of the named ambient binding. -/
def typeofUndefined (binding : String) : HostPromise :=
  .observations s!"typeof-undefined:{binding}" { typeofBindings := [(binding, .undefined)] }

/-- A stable, effect-free property read on the isolated global object.
This gives no answer for an ambient binding or a presence check. -/
def globalPropertyUndefined (key : String) : HostPromise :=
  .observations s!"global-property-undefined:{key}" { refs := [(.property "globalThis" key, .undef)] }

/-- Prevent a stable read from hiding a write to the modeled prototype
that would introduce an inherited property during startup. -/
def globalAbsentRootKeys (ps : List HostPromise) : List (PropertyKey × String) :=
  ps.flatMap fun p => p.reads.filterMap fun
    | (.property "globalThis" key, .undef) => some (.str key, p.id)
    | _ => none

/-- An effect-free read of a Window property that evaluates to undefined. -/
def windowPropertyUndefined (key : String) : HostPromise :=
  .observations s!"window-property-undefined:{key}" { refs := [(.property "window" key, .undef)] }

/-- An effect-free ambient `typeof require` observation, as in an ES module
deployment without a loader-provided `require` binding. -/
def typeofRequireUndefined :=
  HostPromise.observations "typeof-require-undefined" { typeofBindings := [("require", .undefined)] }

/-- The CLI's fixed promise names. Key-specific promises are parsed by `ofId`. Those about `import.meta` are given
only in a `host` section. -/
def catalog : List HostPromise :=
  [ecmascript, ecmascriptGlobal, windowStartup, typeofRequireUndefined, .nativeArrayIteration,
    .intrinsic .objectFreeze, .intrinsic .mathMin]

def ofId (name : String) : Except String HostPromise :=
  let keyPrefix := "object-prototype-own-absent:"
  let typeofPrefix := "typeof-undefined:"
  let windowPrefix := "window-property-undefined:"
  let globalPrefix := "global-property-undefined:"
  if name.startsWith keyPrefix then
    pure (.objectPrototypeOwnAbsent (name.drop keyPrefix.length).toString)
  else if name.startsWith typeofPrefix then do
    let binding := (name.drop typeofPrefix.length).toString
    if binding.isEmpty then throw s!"host promise `{name}` requires an ambient binding name"
    pure (typeofUndefined binding)
  else if name.startsWith globalPrefix then do
    let key := (name.drop globalPrefix.length).toString
    if key.isEmpty then throw s!"host promise `{name}` requires a global property name"
    if ["NaN", "Infinity"].contains key then
      throw s!"host promise `{name}` contradicts an immutable global property"
    -- BigInt is present even without its typeof observation. The optional
    -- error snapshots can also supply constructors outside ecmascriptBindings.
    if key == "BigInt" || NativeErrorKind.all.any (·.name == key) then
      throw s!"host promise `{name}` conflicts with a reference constructor"
    if (objectPrototype.props.lookup (.str key)).isSome then
      throw s!"host promise `{name}` names an inherited Object.prototype property"
    pure (globalPropertyUndefined key)
  else if name.startsWith windowPrefix then do
    let key := (name.drop windowPrefix.length).toString
    if key.isEmpty then throw s!"host promise `{name}` requires a Window property name"
    pure (windowPropertyUndefined key)
  else
    match catalog.find? (·.id == name) with
    | some p => pure p
    | none => throw s!"unknown host promise `{name}` (known: {", ".intercalate (catalog.map (·.id))}, {keyPrefix}<key>, {typeofPrefix}<name>, {windowPrefix}<name>, {globalPrefix}<name>)"

end HostPromise

instance : Repr HostPromise where
  reprPrec p prec := reprPrec p.id prec

/-- The promises in force for a run: the given ones, then what they imply. Each
entry names the given promise that implies it, if any. -/
structure HostPromises where
  entries : List (HostPromise × Option String) := []
  deriving DecidableEq, Repr, Inhabited

namespace HostPromises

/-- The promises given directly. Their closure is everything in force. -/
def given (a : HostPromises) : List HostPromise :=
  a.entries.filterMap fun (p, by_) => if by_.isNone then some p else none

def source : Option String → String
  | none => "given"
  | some by_ => s!"implied by `{by_}`"

def insert (a : HostPromises) (p : HostPromise) (impliedBy : Option String) :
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
          if (v.typeof? (fun id => (identities.lookup id).map TypeofTag.text)).any (· != t.text) then
            throw s!"host promise `{p.id}` contradicts the type of the value read from {n}"
  return { entries }

/-- Give one more promise, with what it implies. A promise already in force, or
one fixing a host read that a promise in force fixes to another result, is refused. -/
def add (a : HostPromises) (p : HostPromise) : Except String HostPromises := do
  p.implies.foldlM (fun acc q => acc.insert q (some p.id)) (← a.insert p none)

end HostPromises

end CoreJS

end
