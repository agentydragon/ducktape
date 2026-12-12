module

public import Operations.PhysicalContext
public import EsmSplit.CoreJS.ImportSyntax
public import EsmSplit.ESTree.ClassSelf
public import EsmSplit.ESTree.Encode
public import EsmSplit.ESTree.Map

public section

namespace EsmSplit.Approaches.Operations.PhysicalPresentation

open CoreJS ESTree PhysicalContext

/-- One original-module table for the supplied presentation. Original import aliases may name the
same live cell, and each keeps its own local spelling. An absent row preserves the original name. -/
abbrev Display := List (String × List (String × String))
abbrev Scoped := Std.HashMap String (Addr × String)
abbrev Resolved := Std.HashMap String Scoped

/-- Resolve the supplied display before consulting any candidate syntax. Duplicate rows, unknown
bindings and unknown original modules have no interpretation. -/
def resolve (display : Display) (linked : List (CoreJS.Module × Env)) : Except String Resolved := do
  let scopes := Std.HashMap.ofList (linked.map fun (m,e) => (m.name, bindingMap e.vars))
  let mut result : Resolved := {}
  for (moduleName, pairs) in display do
    let some cells := scopes[moduleName]? | throw s!"unknown display module {moduleName}"
    if result.contains moduleName then throw s!"duplicate display module {moduleName}"
    let mut table : Scoped := {}
    for (name, shown) in pairs do
      let some cell := cells[name]? | throw s!"{moduleName}: no original cell for display name {name}"
      if table.contains name then throw s!"{moduleName}: duplicate display name {name}"
      table := table.insert name (cell, shown)
    result := result.insert moduleName table
  return result

/-- Only resolved references to the original module's bindings and a top-level class's linked
self-name may adopt a display spelling. Property keys, globals, parameters and unrelated inner
binders retain their actual spelling. -/
def shownItem (scope : Scoped) (cells : Std.HashMap CoreJS.Name Addr) (item : ModuleItem) : ModuleItem := Id.run do
  if scope.isEmpty then return OutputCheck.physicalUnitSyntax item
  let self := ClassSelf.ofItem item
  let mapped ← ESTree.Map.moduleItem {
    function := pure, taggedQuasi := pure
    identifier := fun id =>
      if id.binding == some .module || id.binding == some .imported || ClassSelf.references self id then
        match scope[id.name]?, cells[id.name]? with
        | some (expected, shown), some found => if expected == found then {id with name := shown} else id
        | _, _ => id
      else id } item
  return OutputCheck.physicalUnitSyntax mapped

/-- Both the derived typed-tree comparison and the canonical serialization must agree. -/
abbrev SameTree (left right : ModuleItem) : Prop :=
  (left == right) = true ∧ (Encode.moduleItem left).compress = (Encode.moduleItem right).compress

/-- The AST comparison can preserve every request value or authenticate required relative URL edits.
`unmoved` also keeps each unit containing `import()` or `import.meta` in its original module, for a
loader whose answers may depend on the requesting module. -/
inductive ImportPolicy where
  | exact | resolvedTargets | unmoved

def sourceItem (policy : ImportPolicy) (a b : Site) : ModuleItem :=
  match policy with
  | .exact | .unmoved => a.item
  | .resolvedTargets => ImportSyntax.rebase a.moduleName b.moduleName a.item

def Requests (policy : ImportPolicy) (a b : Site) : Prop :=
  match policy with
  | .exact => True
  | .resolvedTargets => ImportSyntax.Permitted a.moduleName b.moduleName a.originalText b.originalText a.item b.item
  | .unmoved => a.context.location = b.context.location

private def checkRequests (policy : ImportPolicy) (a b : Site) : Except String (PLift (Requests policy a b)) :=
  match policy with
  | .exact => .ok ⟨trivial⟩
  | .resolvedTargets => ImportSyntax.check a.moduleName b.moduleName a.originalText b.originalText a.item b.item
  | .unmoved =>
    if same : a.context.location = b.context.location then .ok ⟨same⟩
    else .error "physical location context differs"

/-- The exact policy retains the original structural comparison. The URL policy also records both
physical parses' relative imports and their matching instruction at each address. -/
def Matches (table : Resolved) (a b : Site) (policy : ImportPolicy := .exact) : Prop :=
  let syntaxEq := SameTree (shownItem (table.getD a.moduleName {}) a.cells (sourceItem policy a b)) b.syntaxTree
  a.id = b.id ∧ match policy with
    | .exact => syntaxEq
    | .resolvedTargets | .unmoved => syntaxEq ∧ Requests policy a b

def MatchRows (table : Resolved) (left right : List Site) (policy : ImportPolicy := .exact) : Prop :=
  match left, right with
  | [], [] => True
  | a :: as, b :: bs => Matches table a b policy ∧ MatchRows table as bs policy
  | _, _ => False

def checkSite (table : Resolved) (a b : Site) (policy : ImportPolicy) : Except String (PLift (Matches table a b policy)) := do
  let whereAt := s!"{a.moduleName} (unit {a.id} in {b.moduleName})"
  if unitId : a.id = b.id then
    let ⟨imports⟩ ← (checkRequests policy a b).mapError fun why => s!"{whereAt}: {why}"
    if syntaxEq : SameTree (shownItem (table.getD a.moduleName {}) a.cells (sourceItem policy a b)) b.syntaxTree then
      return ⟨unitId, by
        cases policy with
        | exact => exact syntaxEq
        | resolvedTargets | unmoved => exact ⟨syntaxEq, imports⟩⟩
    throw s!"{whereAt}: executable syntax differs under the supplied display"
  throw s!"{whereAt}: expected unit {a.id}, got {b.id}"

private def compare (table : Resolved) (policy : ImportPolicy) : (a b : List Site) → Except String (PLift (MatchRows table a b policy))
  | [], [] => .ok ⟨trivial⟩
  | a :: as, b :: bs => do
    let ⟨site⟩ ← checkSite table a b policy
    let ⟨rest⟩ ← compare table policy as bs
    return ⟨site, rest⟩
  | _, _ => .error "displayed executable site counts differ"

/-- The same resolved source table interprets every executable unit. Its rendered syntax matches the
actual candidate parse, which also independently resolves each occurrence and public export. -/
def Corresponds (display : Display) (before after : Files) (sourceRaw candidateRaw source printed : CoreJS.Program) (policy : ImportPolicy := .exact) : Prop :=
  ∃ (rows : CheckedSites before after sourceRaw candidateRaw source printed) (table : Resolved),
    resolve display rows.left.linked = .ok table ∧
    rows.original.map Site.bindingSite = rows.emitted.map Site.bindingSite ∧
    (∃ cells, publicCells sourceRaw.modules rows.left.linked = .ok cells ∧
              publicCells sourceRaw.modules rows.right.linked = .ok cells) ∧
    MatchRows table rows.original rows.emitted policy

def check {before after sourceRaw candidateRaw source printed} (display : Display)
    (rows : CheckedSites before after sourceRaw candidateRaw source printed) (policy : ImportPolicy := .exact) :
    Except String (PLift (Corresponds display before after sourceRaw candidateRaw source printed policy)) := do
  let ⟨bindingProof⟩ ← rows.checkBindingRows
  match resolved : resolve display rows.left.linked with
  | .error why => throw why
  | .ok table =>
    let ⟨same⟩ ← compare table policy rows.original rows.emitted
    return ⟨rows, table, resolved, bindingProof.1, bindingProof.2, same⟩

/-- Recover the emitted tree comparison for any authenticated source occurrence. -/
theorem MatchRows.retained {table : Resolved} {left right : List Site} {policy : ImportPolicy} (proof : MatchRows table left right policy)
    {a : Site} (member : a ∈ left) : ∃ b ∈ right, Matches table a b policy := by
  induction left generalizing right with
  | nil => simp at member
  | cons first rest ih =>
    cases right with
    | nil => exact False.elim proof
    | cons next tail =>
      rcases List.mem_cons.mp member with head | restMem
      · subst a
        exact ⟨next, List.mem_cons_self .., proof.1⟩
      · obtain ⟨b, mem, eq⟩ := ih proof.2 restMem
        exact ⟨b, List.mem_cons_of_mem next mem, eq⟩

/-- A decoder returns the executable placement program and the installed, linked physical program.
The supplied decoders and source bytes are parameters of the resulting proposition. -/
abbrev Decoder := Files → Except String (CoreJS.Program × CoreJS.Program)

def Readback (original emitted : Sources) (originalDecode emittedDecode : Decoder) (display : Display) (policy : ImportPolicy := .exact) : Prop :=
  ∃ before after a b, parse original = .ok before ∧ parse emitted = .ok after ∧
    originalDecode before = .ok a ∧ emittedDecode after = .ok b ∧ Corresponds display before after a.1 b.1 a.2 b.2 policy

def checkReadback (original emitted : Sources) (originalDecode emittedDecode : Decoder) (display : Display) (policy : ImportPolicy := .exact) :
    Except String (PLift (Readback original emitted originalDecode emittedDecode display policy)) := do
  let ⟨before, ha⟩ ← parsed original
  let ⟨after, hb⟩ ← parsed emitted
  match hl : originalDecode before, hr : emittedDecode after with
  | .error why, _ | _, .error why => throw why
  | .ok a, .ok b =>
    let rows ← checkedSites before after a.1 b.1 a.2 b.2
    let ⟨matched⟩ ← check display rows policy
    return ⟨before, after, a, b, ha, hb, hl, hr, matched⟩

end EsmSplit.Approaches.Operations.PhysicalPresentation

end
