module

public import Std
public import Selector.Source

@[expose] public section

/-!
# Selector candidate decisions

The shape matcher supplies candidate rows, one row per complete template match.
Rows carry all the places of a grouped selector and the bindings of its free
names. References narrow rows to a fixed point; claims never eliminate each
other's candidates. See `docs/selector_resolution.md`.
-/

namespace Selector.Resolution

structure Place where
  unit : Selector.Source.SourceUnitOrdinal
  binding : Option String := none
  deriving Repr, BEq, Hashable, Inhabited

structure Row where
  places : Array Place
  free : List (String × String) := []
  deriving Repr, BEq, Hashable, Inhabited

/-- A referenced name can constrain a row to a fixed name or another projected
entity's exported binding. Unprojected targets intentionally do not constrain
referencing rows. -/
inductive Referent where
  | fixed (binding : String)
  | projected (entity : Nat) (position : Nat)
  | unprojected
  deriving Repr, BEq, Inhabited

structure Reference where
  name : String
  referent : Referent
  deriving Repr, BEq, Inhabited

/-- A claim occupies one place in every row, but has no exported name.
Its selector position identifies the authored claim; its ordinal counts
only anonymous statements in that module for diagnostics. -/
inductive Column where
  | named (name : String)
  | anonymous (chunk owner : String) (selectorIndex ordinal : Nat)
  deriving Repr, DecidableEq, BEq, Inhabited

structure Entity where
  /-- One column per place, in row order. -/
  columns : Array Column
  rows : Array Row
  references : Array Reference := #[]
  /-- Globals must retain their literal spelling. -/
  globals : Array String := #[]
  /-- Name pins may share units with other claims. -/
  distinct : Bool := true
  deriving Repr, BEq, Inhabited

inductive Rejection where
  | noMatch
  | tooBroad (count : Nat)
  | conflict (names : Array String)
  | invalid (reason : String)
  deriving Repr, BEq, Inhabited

structure Narrowed where
  rows : Array Row
  /-- Distinct places after global filtering, before reference filtering. -/
  unreferencedRows : Nat
  deriving Repr, BEq, Inhabited

abbrev Result := Except Rejection Narrowed

def unique [BEq α] [Hashable α] (items : Array α) : Array α := Id.run do
  let mut seen : Std.HashSet α := {}
  let mut result := #[]
  for item in items do
    if !seen.contains item then
      seen := seen.insert item
      result := result.push item
  return result

def freeBinding (row : Row) (name : String) : Option String :=
  row.free.lookup name

def initialAgrees (row : Row) (reference : Reference) : Bool :=
  match reference.referent with
  | .fixed binding => freeBinding row reference.name == some binding
  | .projected .. => (freeBinding row reference.name).isSome
  | .unprojected => true

structure Export where
  name : String
  module : String
  referent : Referent
  deriving Repr, BEq, Inhabited

/-- Name index used when classifying many references against one export set. -/
structure ExportIndex where
  byName : Std.HashMap String (Array Export) := {}
  deriving Inhabited

def ExportIndex.of (exports : Array Export) : ExportIndex := Id.run do
  let mut byName : Std.HashMap String (Array Export) := {}
  for entry in exports do
    byName := byName.insert entry.name ((byName.getD entry.name #[]).push entry)
  return { byName }

inductive Meaning where
  | reference (entry : Export)
  | ambiguous (modules : Array String)
  | global
  | wildcard
  deriving Repr, BEq, Inhabited

/-- An export in the current module takes precedence; otherwise an export
must be unique across modules. A shadowed global becomes a wildcard. -/
def classify (name module : String) (exports : Array Export)
    (globals shadowed : Array String) : Meaning := Id.run do
  let named := exports.filter (fun entry => entry.name == name)
  if let some localExport := named.find? (fun entry => entry.module == module) then
    return .reference localExport
  match named.toList with
  | [entry] => return .reference entry
  | [] => return if globals.contains name && !shadowed.contains name then .global else .wildcard
  | _ => return .ambiguous (named.map (·.module))

/-- Indexed counterpart to `classify`. The supplied arrays preserve
export order within each name; global and shadowed names use set membership. -/
def classifyIndexed (name module : String) (exports : ExportIndex)
    (globals shadowed : Std.HashSet String) : Meaning := Id.run do
  let named := exports.byName.getD name #[]
  if let some localExport := named.find? (fun entry => entry.module == module) then
    return .reference localExport
  match named.toList with
  | [entry] => return .reference entry
  | [] => return if globals.contains name && !shadowed.contains name then .global else .wildcard
  | _ => return .ambiguous (named.map (·.module))

/-- The caller has already classified references (including local-export
preference and global shadowing) and projected every matcher result to places. -/
def narrow (entity : Entity) : Result := do
  if entity.rows.isEmpty then throw .noMatch
  if entity.rows.any (fun row => row.places.size != entity.columns.size) then
    throw (.invalid "candidate row and column counts differ")
  let candidates := entity.rows.filter fun row =>
    entity.globals.all fun name => freeBinding row name == some name
  let before := (unique (candidates.map (·.places))).size
  let rows := candidates.filter fun row => entity.references.all (initialAgrees row)
  if rows.isEmpty then
    let conflicts := entity.references.filterMap fun reference =>
      match reference.referent with
      | .fixed _ => if candidates.all (fun row => !initialAgrees row reference) then some reference.name else none
      | _ => none
    if !conflicts.isEmpty then throw (.conflict conflicts)
    throw .noMatch
  let count := (unique (rows.map (·.places))).size
  if count > 100 then throw (.tooBroad count)
  return { rows, unreferencedRows := before }

/-- An export is settled when every remaining row gives it the same binding. -/
def settled (results : Array Result) (entity position : Nat) : Option String := do
  let .ok result ← results[entity]? | none
  let first ← result.rows[0]?
  let binding ← (← first.places[position]?).binding
  if result.rows.all (fun row => (row.places[position]?.bind (·.binding)) == some binding) then
    some binding
  else none

def agrees (stable : Array (Array (Option String))) (row : Row) (reference : Reference) : Bool :=
  match reference.referent with
  | .projected entity position =>
    match stable[entity]?.bind (fun entries => (entries[position]?).bind id) with
    | some binding => freeBinding row reference.name == some binding
    | none => true
  | _ => true

/-- One simultaneous round. Reading the previous round ensures entity order
cannot affect the outcome. Each changing round removes at least one row. -/
def round (entities : Array Entity) (results : Array Result) : Array Result :=
  let stable := entities.mapIdx fun index entity =>
    entity.columns.mapIdx fun position _ => settled results index position
  results.mapIdx fun index result => do
    let narrowed ← result
    let some entity := entities[index]? | throw (.invalid "missing entity")
    let rows := narrowed.rows.filter fun row => entity.references.all (agrees stable row)
    if rows.isEmpty && !narrowed.rows.isEmpty then
      let conflicts := entity.references.filterMap fun reference =>
        if narrowed.rows.all (fun row => !agrees stable row reference) then some reference.name else none
      if conflicts.isEmpty then throw .noMatch else throw (.conflict conflicts)
    return { narrowed with rows }

def sameResult (a b : Result) : Bool :=
  match a, b with
  | .ok x, .ok y => x == y
  | .error x, .error y => x == y
  | _, _ => false

/-- Reference narrowing terminates because each changing round drops a row.
The finite fuel is a defensive bound even for malformed inputs. -/
def settle (entities : Array Entity) : Array Result := Id.run do
  let mut results := entities.map fun entity =>
    if entity.references.any (fun reference =>
      match reference.referent with
      | .projected index position =>
        match entities[index]?.bind (fun target => target.columns[position]?) with
        | some (.named _) => false
        | _ => true
      | _ => false) then
      .error (.invalid "reference does not identify a named target")
    else narrow entity
  let fuel := 1 + entities.foldl (fun count entity => count + entity.rows.size) 0
  for _ in [0:fuel] do
    let next := round entities results
    if next.size == results.size && (next.toList.zip results.toList).all (fun (a, b) => sameResult a b) then
      return results
    results := next
  return results

structure PropagationStep where
  entity : Nat
  reference : String
  targetEntity : Nat
  binding : String
  eliminatedRows : Nat
  deriving Repr, BEq, Inhabited

abbrev StableBindings := Array (Array (Option String))

def stableBindings (entities : Array Entity) (results : Array Result) : StableBindings :=
  entities.mapIdx fun index entity =>
    entity.columns.mapIdx fun position _ => settled results index position

/-- Return a bounded explanation from a rejected entity through the settled
projected references that selected its targets. Each step records the binding
that removed rows from that entity. The visited set prevents cycles. Callers
inspecting several roots can share one stable-binding snapshot. -/
def propagationExplanationWithStable (entities : Array Entity) (results : Array Result)
    (stable : StableBindings) (root : Nat) (limit := 8) : Array PropagationStep := Id.run do
  let rec walk (index fuel : Nat) (visited : List Nat) : Array PropagationStep := Id.run do
    if fuel == 0 || visited.contains index then return #[]
    let some entity := entities[index]? | return #[]
    let some result := results[index]? | return #[]
    let candidates := entity.rows.filter fun row =>
      entity.globals.all (fun name => freeBinding row name == some name) &&
      entity.references.all (initialAgrees row)
    let names : Array String := match result with
      | .error (.conflict names) => names
      | .ok narrowed =>
        if narrowed.rows.size < entity.rows.size then
          entity.references.map (·.name)
        else #[]
      | .error _ => #[]
    let mut steps := #[]
    for reference in entity.references do
      unless names.contains reference.name do continue
      let .projected target position := reference.referent | continue
      let some binding := (stable[target]?.bind (·[position]?)).join | continue
      let removed := candidates.filter fun row =>
        !agrees stable row reference && entity.references.all fun other =>
          other.name == reference.name || agrees stable row other
      if removed.isEmpty then continue
      steps := steps.push {
        entity := index, reference := reference.name, targetEntity := target,
        binding, eliminatedRows := removed.size
      }
      if steps.size < fuel then
        steps := steps ++ walk target (fuel - steps.size) (index :: visited)
      if steps.size >= fuel then break
    return steps
  return walk root limit []

def propagationExplanation (entities : Array Entity) (results : Array Result)
    (root : Nat) (limit := 8) : Array PropagationStep :=
  propagationExplanationWithStable entities results (stableBindings entities results) root limit

inductive Decision where
  | resolved (place : Place) (byReferences : Bool)
  | ambiguous (places : Array Place)
  | rejected (reason : Rejection)
  deriving Repr, BEq, Inhabited

/-- Each member in a grouped template is decided from its own distinct places. -/
def decisions (entity : Entity) (result : Result) : Array Decision :=
  match result with
  | .error reason => entity.columns.map (fun _ => .rejected reason)
  | .ok narrowed =>
    let places := entity.columns.mapIdx fun position _ =>
      unique (narrowed.rows.filterMap fun row => row.places[position]?)
    let byReferences := narrowed.unreferencedRows > 1 && !entity.references.isEmpty &&
      places.all (fun candidates => candidates.size == 1)
    places.map fun candidates =>
      match candidates.toList with
      | [place] => .resolved place byReferences
      | _ => .ambiguous candidates

def firstResolved (outcomes : Array (Array Decision)) (index : Nat) : Option Place := do
  let group ← outcomes[index]?
  match (group[0]? : Option Decision) with
  | some (Decision.resolved place _) => some place
  | _ => none

structure Collision where
  first : Nat
  peer : Nat
  deriving BEq

/-- Only distinct groups claim a unit, via their first target. The first
claimant represents the whole group, but its diagnostic needs a different
peer. Keep source order independent of hash table traversal. -/
def collisions (entities : Array Entity) (outcomes : Array (Array Decision)) :
    Std.HashMap Nat Collision := Id.run do
  let mut first : Std.HashMap Selector.Source.SourceUnitOrdinal Nat := {}
  let mut found : Std.HashMap Nat Collision := {}
  for i in [:entities.size] do
    if entities[i]!.distinct then
      if let some place := firstResolved outcomes i then
        match first[place.unit]? with
        | none => first := first.insert place.unit i
        | some prior =>
          if !found.contains prior then found := found.insert prior ⟨prior, i⟩
          found := found.insert i ⟨prior, prior⟩
  return found

structure DecisionTable where
  entities : Array Entity
  choices : Array (Array Decision)
  conflicts : Std.HashMap Nat Collision

def indexDecisions (entities : Array Entity) (choices : Array (Array Decision)) :
    Except String DecisionTable := do
  unless entities.size == choices.size do
    throw "selector entity and decision counts differ"
  return ⟨entities, choices, collisions entities choices⟩

def decide (entities : Array Entity) (results : Array Result) : Except String DecisionTable := do
  unless entities.size == results.size do
    throw "selector entity and result counts differ"
  indexDecisions entities (entities.mapIdx fun i entity => decisions entity results[i]!)

end Selector.Resolution

end
