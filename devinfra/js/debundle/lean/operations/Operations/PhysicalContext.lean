module

public import Operations.CallableReadback
public import EsmSplit.CoreJS.EntryExports
public import EsmSplit.CoreJS.HoistedFunctionLink

public section

namespace EsmSplit.Approaches.Operations.PhysicalContext

open ESTree CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink

abbrev Sources := Std.TreeMap String String

/-- Parse and resolve both physical trees, including any untouched files. -/
def parse (sources : Sources) : Except String Files :=
  sources.foldlM (init := {}) fun files name text => do
    let p ← (NativeJs.resolveSource text).mapError fun why => s!"{name}: {why}"
    unless p.writtenImports.isEmpty do throw s!"{name}: assignment to an imported binding"
    return files.insert name p.program

def parsed (sources : Sources) : Except String { files // parse sources = .ok files } :=
  match parse sources with
  | .ok files => .ok ⟨files, rfl⟩
  | .error why => .error why

/-- Flatten the native original parses in the graph's original module order. -/
def sourceUnits (sources : Sources) (files : Files) (order : List String) : Except String CallableReadback.Input := do
  unless files.keys == order.mergeSort (· ≤ ·) do throw "incomplete original module roster"
  let mut nodes := #[]
  let mut paths := #[]
  for name in order do
    let some file := files.get? name | throw s!"missing original file {name}"
    let items ← ESTreeUnits.nodes file
    nodes := nodes ++ items
    paths := paths ++ items.map fun _ => name
  return ⟨sources, paths, nodes⟩

/-- Each resolved identifier occurrence contributes its actual linked cell,
its nested binder number within the unit, its global spelling, or its syntax
role (property key, label, etc.). -/
inductive Binding where
  | cell (a : Addr) | local_ (n : Nat) | global (name : String) | syntax_
  deriving DecidableEq

private structure Scan where
  binders : Std.HashMap Nat Nat := {}
  occurrences : Array Binding := #[]
  locationDependent : Bool := false

private partial def scan (cells : Std.HashMap CoreJS.Name Addr) (s : Scan) (node : Node) : Except String Scan := do
  match node with
  | .expr (.unknown kind ..) | .stmt (.unknown kind ..) =>
    throw s!"unsupported syntax {kind} has no complete lexical context"
  | .expr (.call (.identifier {name := "eval", ..}) ..) =>
    throw "direct eval can inspect bindings outside the resolved syntax"
  | .identifier id =>
    match id.binding with
    | some .module | some .imported =>
      let some cell := cells[id.name]? | throw s!"no linked cell for {id.name}"
      return {s with occurrences := s.occurrences.push (.cell cell)}
    | some .nested =>
      let some binder := id.binder | throw s!"missing binder for {id.name}"
      let index := s.binders.getD binder s.binders.size
      return {s with binders := s.binders.insert binder index, occurrences := s.occurrences.push (.local_ index)}
    | some .global => return {s with occurrences := s.occurrences.push (.global id.name)}
    | none => return {s with occurrences := s.occurrences.push .syntax_}
  | _ =>
    let s := match node with
      | .expr (.importCall ..) | .expr (.metaProperty {name := "import", ..} _) =>
        {s with locationDependent := true}
      | _ => s
    node.children.foldlM (scan cells) s

structure Context where
  bindings : Array Binding
  this : Val
  home : Option Addr
  location : Option String
  deriving DecidableEq

structure Site where
  id : Nat
  moduleName : String
  item : ModuleItem
  cells : Std.HashMap CoreJS.Name Addr
  originalText : Option OutputCheck.Original
  context : Context

def Site.syntaxTree (site : Site) : ModuleItem := OutputCheck.physicalUnitSyntax site.item

def sites (files : Files) (p : CoreJS.Program) (linked : List (CoreJS.Module × Env)) : Except String (List Site) := do
  unless files.keys == (p.modules.map (·.name)).mergeSort (· ≤ ·) do throw "physical module roster differs"
  let scopes := Std.HashMap.ofList (linked.map fun (m,e) => (m.name,e))
  let mut result := #[]
  for m in p.modules do
    let some file := files.get? m.name | throw s!"missing physical file {m.name}"
    let some env := scopes[m.name]? | throw s!"{m.name}: original execution scope is unavailable"
    let cells := bindingMap env.vars
    let text := file.sourceText.map OutputCheck.unedited
    let units ← ESTreeUnits.nodes file
    let slots := ESTreeUnits.executableSlots units
    unless slots.size == m.body.length do throw s!"{m.name}: physical executable count differs"
    for (slot, (id, _)) in slots.toList.zip m.body do
      let item := units[slot]!.item
      let s ← (scan cells {} (Node.ofModuleItem item)).mapError fun why => s!"{m.name} (unit {id}): {why}"
      let ctx := ⟨s.occurrences, env.this, env.home, if s.locationDependent then some m.name else none⟩
      result := result.push ⟨id, m.name, item, cells, text, ctx⟩
  return result.toList.mergeSort fun a b => decide (a.id ≤ b.id)

def Same : List Site → List Site → Prop
  | [], [] => True
  | a :: as, b :: bs => a.id = b.id ∧ a.context = b.context ∧
      (a.syntaxTree == b.syntaxTree) = true ∧ Same as bs
  | _, _ => False

private def compare : (a b : List Site) → Except String (PLift (Same a b))
  | [], [] => .ok ⟨trivial⟩
  | [], b :: _ => .error s!"{b.moduleName}: added physical unit {b.id}"
  | a :: _, [] => .error s!"{a.moduleName}: missing physical unit {a.id}"
  | a :: as, b :: bs => do
    if id : a.id = b.id then
      if ctx : a.context = b.context then
        if tree : (a.syntaxTree == b.syntaxTree) = true then
          let ⟨rest⟩ ← compare as bs
          return ⟨id, ctx, tree, rest⟩
        throw s!"{a.moduleName} (unit {a.id} in {b.moduleName}): original executable syntax differs"
      throw s!"{a.moduleName} (unit {a.id} in {b.moduleName}): physical lexical or location context differs"
    throw s!"{a.moduleName}: expected physical unit {a.id}, got {b.id}"

/-- The original and physical occurrence binders, receivers and home objects
are independent of source spelling and of module-relative observations. -/
structure BindingSite where
  id : Nat
  occurrences : Array Binding
  this : Val
  home : Option Addr
  deriving DecidableEq

def Site.bindingSite (s : Site) : BindingSite :=
  ⟨s.id, s.context.bindings, s.context.this, s.context.home⟩

structure CheckedSites (before after : Files) (sourceRaw candidateRaw source printed : CoreJS.Program) where
  left : CheckedLink source World.probe []
  right : CheckedLink printed World.probe []
  original : List Site
  emitted : List Site
  originalRead : sites before sourceRaw left.linked = .ok original
  emittedRead : sites after candidateRaw right.linked = .ok emitted

def checkedSites (before after : Files) (sourceRaw candidateRaw source printed : CoreJS.Program) :
    Except String (CheckedSites before after sourceRaw candidateRaw source printed) := do
  let left ← checkLink source
  let right ← checkLink printed
  match ha : sites before sourceRaw left.linked, hb : sites after candidateRaw right.linked with
  | .ok a, .ok b => return ⟨left, right, a, b, ha, hb⟩
  | .error why, _ | _, .error why => throw why

def publicCells (originals : List CoreJS.Module) (linked : List (CoreJS.Module × Env)) :
    Except String (List (String × EntryExports.Bindings)) :=
  originals.mapM fun m => do
    let cells ← (EntryExports.resolve m.name linked).mapError fun why => s!"{m.name}: {why}"
    return (m.name, cells.mergeSort fun a b => decide (a.1 ≤ b.1))

/-- Select the original and emitted environments from their own successful links.
The printed link is independently decoded from the physical emitted spelling. -/
def Bindings (before after : Files) (sourceRaw candidateRaw source printed : CoreJS.Program) : Prop :=
  ∃ rows : CheckedSites before after sourceRaw candidateRaw source printed,
    rows.original.map Site.bindingSite = rows.emitted.map Site.bindingSite ∧ ∃ cells,
      publicCells sourceRaw.modules rows.left.linked = .ok cells ∧
      publicCells sourceRaw.modules rows.right.linked = .ok cells

/-- Read the authenticated binding rows for any original unit, together with
the public cell table resolved under both sets of physical module names. -/
theorem Bindings.retained {before after sourceRaw candidateRaw source printed}
    (proof : Bindings before after sourceRaw candidateRaw source printed) :
    ∃ (rows : CheckedSites before after sourceRaw candidateRaw source printed) (cells : List (String × EntryExports.Bindings)),
      publicCells sourceRaw.modules rows.left.linked = .ok cells ∧
      publicCells sourceRaw.modules rows.right.linked = .ok cells ∧
      ∀ original ∈ rows.original, ∃ emitted ∈ rows.emitted, emitted.bindingSite = original.bindingSite := by
  obtain ⟨rows, all, cells, left, right⟩ := proof
  refine ⟨rows, cells, left, right, ?_⟩
  intro site member
  have h := List.mem_map.mpr (⟨site, member, rfl⟩ : ∃ x ∈ rows.original, x.bindingSite = site.bindingSite)
  rw [all] at h
  exact List.mem_map.mp h

def CheckedSites.checkBindingRows {before after sourceRaw candidateRaw source printed}
    (rows : CheckedSites before after sourceRaw candidateRaw source printed) :
    Except String (PLift (rows.original.map Site.bindingSite = rows.emitted.map Site.bindingSite ∧ ∃ cells,
      publicCells sourceRaw.modules rows.left.linked = .ok cells ∧ publicCells sourceRaw.modules rows.right.linked = .ok cells)) := do
  let lhs := rows.original.map Site.bindingSite
  let rhs := rows.emitted.map Site.bindingSite
  if exactCells : lhs = rhs then
    match ha : publicCells sourceRaw.modules rows.left.linked, hb : publicCells sourceRaw.modules rows.right.linked with
    | .ok before, .ok after =>
      if same : before = after then return ⟨exactCells, before, ha, same ▸ hb⟩
      throw "physical public exports resolve to different linked cells"
    | .error why, _ | _, .error why => throw why
  for (a,b) in rows.original.zip rows.emitted do
    unless a.bindingSite = b.bindingSite do
      throw s!"{a.moduleName} (unit {a.id} in {b.moduleName}): resolved binding, receiver or home differs"
  throw "physical binding site counts differ"

def CheckedSites.checkBindings {before after sourceRaw candidateRaw source printed}
    (rows : CheckedSites before after sourceRaw candidateRaw source printed) :
    Except String (PLift (Bindings before after sourceRaw candidateRaw source printed)) := do
  let ⟨proof⟩ ← rows.checkBindingRows
  return ⟨rows, proof⟩

/-- Ordered links for the authenticated original and canonical candidate are
separate from occurrence comparison under the newly linked physical spelling. -/
def Corresponds (before after : Files) (sourceRaw candidateRaw source candidate printed : CoreJS.Program) : Prop :=
  OrderedLinks source candidate ∧ ∃ rows : CheckedSites before after sourceRaw candidateRaw source printed,
    Same rows.original rows.emitted

theorem Corresponds.ordered {before after sourceRaw candidateRaw source candidate printed}
    (same : Corresponds before after sourceRaw candidateRaw source candidate printed) : OrderedLinks source candidate :=
  same.1

def check {before after sourceRaw candidateRaw source printed} (candidate : CoreJS.Program)
    (rows : CheckedSites before after sourceRaw candidateRaw source printed)
    (ordered : OrderedLinks source candidate) :
    Except String (PLift (Corresponds before after sourceRaw candidateRaw source candidate printed)) := do
  let ⟨same⟩ ← compare rows.original rows.emitted
  return ⟨ordered, rows, same⟩

/-- Both source trees are independently parsed, both installed programs are
the ones obtained by decoding those parses, and both the reflection and full
physical-context witnesses apply to those trees. -/
structure Published (original emitted : Sources) (decode : Files → CoreJS.Program → Except String CoreJS.Program)
    (install : CoreJS.Program → Except String CoreJS.Program) (decodeNames : Files → Except String CoreJS.Program) (sourceRaw candidateRaw : CoreJS.Program)
    (order : List String) (input : CallableReadback.Input) (placement : CallableReadback.Placement) : Prop where
  realized : ∃ before after source candidate printed,
    parse original = .ok before ∧ parse emitted = .ok after ∧ sourceUnits original before order = .ok input ∧
    decode before sourceRaw = .ok sourceRaw ∧ decode after candidateRaw = .ok candidateRaw ∧
    install sourceRaw = .ok source ∧ install candidateRaw = .ok candidate ∧
    decodeNames after = .ok printed ∧ Bindings before after sourceRaw candidateRaw source printed ∧
    CallableReadback.Corresponds input after placement [] ∧ Corresponds before after sourceRaw candidateRaw source candidate printed

/-- A published physical source pair gives the original and emitted schedules
and post-link state in each common world and display. -/
theorem Published.links {original emitted decode install decodeNames sourceRaw candidateRaw order input placement}
    (cert : Published original emitted decode install decodeNames sourceRaw candidateRaw order input placement) :
    ∃ source candidate, install sourceRaw = .ok source ∧ install candidateRaw = .ok candidate ∧
      ∀ {w display} (a : CheckedLink source w display) (b : CheckedLink candidate w display),
        a.ready = b.ready ∧ (unitsOf a.linked).isEmpty = (unitsOf b.linked).isEmpty ∧
        executableSchedule a.linked = executableSchedule b.linked := by
  obtain ⟨_, _, source, candidate, _, _, _, _, _, _, hs, ht, _, _, _, ordered, _⟩ := cert.realized
  exact ⟨source, candidate, hs, ht, fun a b => ordered.linked a b⟩

end EsmSplit.Approaches.Operations.PhysicalContext

end
