import EsmSplit.CoreJS.StableIntrinsic
import EsmSplit.CoreJS.ThrowEquivalent

/-!
# Composable host premises

A premise is one named assumption about the host; a profile is a named bundle of
premises. A run assumes its profile's premises plus any it names explicitly
(`--host-premise`). Every premise is a hypothesis of `HostPremise.Worlds`, never
an axiom.
-/

namespace CoreJS

inductive HostPremise where
  | intrinsic (d : StableIntrinsic)
  /-- Every module's `import.meta` lacks the own property `key` throughout the
  run. Its prototype is `null` (ECMA-262 `GetImportMeta`), so `import.meta.<key>`
  is `undefined` without effects in every module, and lowering it to one host
  read (`HostRef.importMeta`) is faithful. HTML's `HostGetImportMetaProperties`
  provides only `url` and `resolve`. -/
  | importMetaAbsent (key : String)
  deriving DecidableEq

namespace HostPremise

def id : HostPremise → String
  | .intrinsic d => d.id
  | .importMetaAbsent key => s!"import-meta-absent-{key}@1"

def Satisfied : HostPremise → World → Prop
  | .intrinsic d, w => d.Satisfied w
  | .importMetaAbsent key, w => w.StableRead (.importMeta key) .undef

abbrev Worlds (ps : List HostPremise) (w : World) : Prop :=
  ∀ p ∈ ps, p.Satisfied w

def text : HostPremise → String
  | .intrinsic d => d.assumption
  | .importMetaAbsent key =>
    s!"import-meta-absent-{key}@1: Throughout the run, no module's import.meta object has an own property {key}; its prototype is null (ECMA-262), so import.meta.{key} evaluates to undefined with no observable effects in every module. HTML hosts provide only url and resolve."

/-- The stable intrinsics among `ps`, for checks that use only those. -/
def intrinsics (ps : List HostPremise) : List StableIntrinsic :=
  ps.filterMap fun
    | .intrinsic d => some d
    | _ => none

theorem intrinsics_worlds {ps : List HostPremise} {w : World} (h : Worlds ps w) :
    StableIntrinsic.Worlds (intrinsics ps) w := by
  intro d hd
  simp only [intrinsics, List.mem_filterMap] at hd
  obtain ⟨p, hp, found⟩ := hd
  cases p with
  | intrinsic d' =>
    cases found
    exact h _ hp
  | importMetaAbsent _ => cases found

/-- The `import.meta` keys some premise in `ps` makes absent in every module. -/
def importMetaAbsentKeys (ps : List HostPremise) : List String :=
  ps.filterMap fun
    | .importMetaAbsent key => some key
    | _ => none

/-- The host reads a premise fixes, with the result it fixes for each. -/
def reads : HostPremise → List (HostRef × HostValue)
  | .intrinsic d =>
    (.binding d.binding, .identity d.owner) ::
      (if d.constant then [] else [(.property d.owner d.key, d.value)])
  | .importMetaAbsent key => [(.importMeta key, .undef)]

/-- Every premise the CLI accepts by name. -/
def catalog : List HostPremise :=
  [.intrinsic .standardMathPI, .importMetaAbsent "env"]

def ofId (name : String) : Except String HostPremise :=
  match catalog.find? (·.id == name) with
  | some p => pure p
  | none => throw s!"unknown host premise `{name}` (known: {", ".intercalate (catalog.map (·.id))})"

end HostPremise

/-- A named bundle of premises (`--host-profile`). -/
structure HostPremiseProfile where
  name : String
  premises : List HostPremise

namespace HostPremiseProfile

/-- In any ECMAScript host, the standard global bindings the descriptors name
still hold their intrinsics when the bundle initializes. -/
def standardGlobals : HostPremiseProfile :=
  { name := "standard-globals", premises := [.intrinsic .standardMathPI, .intrinsic .unreplacedSymbol] }

def catalog : List HostPremiseProfile :=
  [standardGlobals]

def ofName (name : String) : Except String HostPremiseProfile :=
  match catalog.find? (·.name == name) with
  | some p => pure p
  | none => throw s!"unknown host profile `{name}` (known: {", ".intercalate (catalog.map (·.name))})"

end HostPremiseProfile

/-- The premises in force for a run, each with where it came from. -/
structure HostAssumptions where
  profile : Option String := none
  premises : List (HostPremise × String) := []

namespace HostAssumptions

def list (a : HostAssumptions) : List HostPremise :=
  a.premises.map (·.1)

/-- Add one premise. A premise already in force, or one fixing a read that a
premise in force fixes to another result, is refused. -/
def add (a : HostAssumptions) (p : HostPremise) (source : String) : Except String HostAssumptions := do
  if let some (_, from_) := a.premises.find? (·.1.id == p.id) then
    throw s!"host premise `{p.id}` is given twice (already from {from_})"
  for (q, from_) in a.premises do
    for (ref, value) in p.reads do
      for (ref', value') in q.reads do
        if ref == ref' && value != value' then
          throw s!"host premise `{p.id}` contradicts `{q.id}` (from {from_}) on the same host read"
  return { a with premises := a.premises ++ [(p, source)] }

def withProfile (a : HostAssumptions) (profile : HostPremiseProfile) : Except String HostAssumptions := do
  if let some name := a.profile then
    throw s!"--host-profile is given twice (`{name}` and `{profile.name}`)"
  profile.premises.foldlM (fun acc p => acc.add p s!"profile:{profile.name}") { a with profile := profile.name }

end HostAssumptions

namespace LinkedBehavior

theorem Preserves.mono {worlds worlds' : World → Prop} {a b : Program}
    (h : Preserves worlds a b) (sub : ∀ w, worlds' w → worlds w) : Preserves worlds' a b :=
  ⟨fun w hw => h.1 w (sub w hw), fun w hw => h.2 w (sub w hw)⟩

end LinkedBehavior

end CoreJS
