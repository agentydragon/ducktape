module

public import OperationLog.Operation
public import CoreJS.Modules.ModuleInput
public import ESTree.ClassSelf
public import ESTree.Map
public import ESTree.Node
public import ESTree.StandInSummary
public import SplitPlan.Emit
public import Std.Data.HashMap
public import Std.Data.HashSet

open Debundle.Request SplitPlan

@[expose] public section

/-!
# Renaming module-scope bindings

A rename changes how a binding is spelled in the published files, never the
checked CoreJS program. A binding's identity is its spelling in the original
module, which every split of that module shares as its lexical scope. Each
original module has a display table (`Renames`) from identity to printed name.

The printer spells each identity through the table (`SplitPlan.Emit.corePrograms`), and the
output check maps each spelling back to its identity (`restoreProgram`)
before it compares the reparsed files with the constructed program. The check
therefore accepts only output whose scope analysis resolves every printed
name to the binding the constructed program means.

JavaScript exposes a spelling only through `Function.prototype.name` (of a
function or class named by its binding), `Function.prototype.toString` and
error message text. CoreJS reads the `name` of a function or class named by a
module-scope binding from the state's display table (`State.display`), and
every certificate holds under every table, so a rename changes no proof. The
names that opaque code gives keep their spelling (`.fixed`), so `check`
refuses a binding that opaque code may name.
-/

namespace Debundle.Checker

open ESTree

/-- Identity (original spelling) ↦ printed name, for the renamed module-scope
bindings of one original module. -/
abbrev Renames :=
  List (String × String)

def Renames.display (r : Renames) (x : String) : String :=
  (r.lookup x).getD x

/-- The identity printed as `shown`, if any binding is. -/
def Renames.identity? (r : Renames) (shown : String) : Option String :=
  match r.find? (·.2 == shown) with
  | some (x, _) => some x
  | none => if r.any (·.1 == shown) then none else some shown

/-- The identity a renamed spelling stands for. Unrenamed spellings stand for themselves. -/
def Renames.restore (r : Renames) (shown : String) : String :=
  ((r.find? (·.2 == shown)).map (·.1)).getD shown

def Renames.set (r : Renames) (x shown : String) : Renames :=
  let rest := r.filter (·.1 != x)
  if x == shown then rest else (x, shown) :: rest

/-- The printer sees the requested spelling at precisely the selected identity,
including when a rename restores its original spelling. -/
theorem Renames.display_set (r : Renames) (x shown y : String) :
    (r.set x shown).display y = if y = x then shown else r.display y := by
  have rest : (r.filter (·.1 != x)).lookup y = if y = x then none else r.lookup y := by
    induction r with
    | nil => simp
    | cons p r ih =>
      obtain ⟨z, v⟩ := p
      rw [List.filter_cons]
      split <;> simp only [List.lookup_cons, ih] <;> grind
  unfold Renames.set Renames.display
  split <;> simp only [List.lookup_cons, rest] <;> grind

/-- A new spelling selects the original identity for the next request.
Replacing that spelling has the same effect as setting the final name
directly, even for reverse lookup and restoration, not just display. -/
theorem Renames.intermediate (r : Renames) (x tmp final : String) (fresh : x ≠ tmp) :
    (r.set x tmp).identity? tmp = some x ∧
    (r.set x tmp).set x final = r.set x final := by
  simp [Renames.set, Renames.identity?, beq_eq_false_iff_ne.mpr fresh, List.filter_filter]

/-- Restore one binding, then give its temporary spelling to another.
Both the printer and the output reader must follow the final owner. -/
theorem Renames.restore_reuse (x y tmp : String) (distinct : x ≠ y)
    (freshX : x ≠ tmp) (freshY : y ≠ tmp) :
    let r := ((Renames.set [] x tmp).set x x).set y tmp
    r.display x = x ∧ r.display y = tmp ∧ r.restore x = x ∧ r.restore tmp = y := by
  dsimp only
  rw [(intermediate [] x tmp x freshX).2, display_set, display_set]
  simp [distinct, Renames.set, Renames.display, Renames.restore,
    beq_eq_false_iff_ne.mpr freshY, beq_eq_false_iff_ne.mpr (Ne.symm freshX)]

/-- What a rename needs to know about the original module's syntax. -/
structure RenameFacts where
  /-- Module and import identities and globals, reserved across all split files. -/
  resolved : Std.HashSet String := {}
  /-- Units with capture-sensitive occurrences, including class self references.
  The outer name of a top-level function declaration is outside its own
  parameters and body. References there still count. -/
  occurrences : Std.HashMap String (List Nat) := {}
  /-- Nested spellings are local to one original top-level unit. -/
  nested : Std.HashMap String (Std.HashSet Nat) := {}
  /-- The units that declare each module-scope binding (not an import). -/
  declaring : Std.HashMap String (List Nat) := {}
  /-- Bindings whose spelling becomes a function's or class's `name` at module level, outside any function or
  class body. -/
  named : Std.HashSet String := {}
  /-- Module-scope bindings that code inside a function or class body assigns an anonymous function or class to.
  That body may be opaque, and opaque code names the function itself. -/
  namedInBody : Std.HashSet String := {}
  /-- A module `var` whose declaration also writes a simple catch parameter. -/
  catchWrites : Std.HashSet String := {}
  /-- Spellings that are also a property key in a shorthand property or pattern. -/
  shorthand : Std.HashSet String := {}
  /-- Spellings under syntax the model and printer do not represent. -/
  unknown : Std.HashSet String := {}
  /-- Bindings an inline `export` declaration publishes under their own spelling. -/
  inlineExported : Std.HashSet String := {}

def anonymousDefinition : Expr → Bool
  | .arrow _ => true
  | .function_ f => f.id.isNone
  | .class_ c => c.id.isNone
  | _ => false

def patternName : Pattern → Option String
  | .identifier id => some id.name
  | _ => none

/-- A function or class: its children are inside its body. -/
def opensBody : Node → Bool
  | .expr (.function_ _) | .expr (.arrow _) | .expr (.class_ _)
  | .stmt (.declaration (.function_ _)) | .stmt (.declaration (.class_ _)) => true
  | _ => false

/-- The inner binding of a class declaration is nested too, but the emitter
respells references to it. -/
def RenameFacts.recordShorthand (facts : RenameFacts) (self : Option ClassSelf.Binding)
    (id : Identifier) : RenameFacts :=
  if id.binding == some .nested && id.binder.isSome && !ClassSelf.references self id then facts
  else { facts with shorthand := facts.shorthand.insert id.name }

/-- Every shorthand omitted from the refusal set keeps its exact identifier
under any display table, so the implicit property key cannot change. -/
theorem RenameFacts.omitted_shorthand_preserved {facts : RenameFacts} {self : Option ClassSelf.Binding}
    {id : Identifier} (omitted : (facts.recordShorthand self id).shorthand.contains id.name = false)
    (display : String → String) : SplitPlan.Emit.displayIdentifier display self id = id := by
  unfold recordShorthand at omitted
  split at omitted
  · rename_i localId
    simp only [Bool.and_eq_true] at localId
    have notSelf : ClassSelf.references self id = false := by simpa using localId.2
    have distinct : (id.binding == some .nested) = true → (id.binding == some .module) = false := by
      cases id.binding with
      | none => decide
      | some b => cases b <;> decide
    simp [SplitPlan.Emit.displayIdentifier, distinct localId.1.1, notSelf]
  · simp at omitted

/-- A nested scope never spans two module items. Within one item, err
on the side of refusal even for sibling scopes. Track the original identity
so moving an item or changing an intermediate display cannot hide a use. -/
def RenameFacts.capture (facts : RenameFacts) (x shown : String) : Bool :=
  let sites := facts.nested.getD shown {}
  (facts.occurrences.getD x []).any sites.contains

def scanNode (self : Option ClassSelf.Binding) (unit : Nat) (exported inBody : Bool)
    (facts : RenameFacts) (node : Node) (outerFunction : Option String := none) : RenameFacts :=
  let name (facts : RenameFacts) (x : String) : RenameFacts :=
    if inBody then facts else { facts with named := facts.named.insert x }
  let assigned (facts : RenameFacts) (left : Pattern) : RenameFacts :=
    match left with
    | .identifier id =>
      if !inBody then { facts with named := facts.named.insert id.name }
      else if id.binding == some .module then { facts with namedInBody := facts.namedInBody.insert id.name }
      else facts
    | _ => facts
  let facts :=
    match node with
    | .identifier id =>
      let facts :=
        match id.binding with
        | none => facts
        | some .nested =>
          { facts with nested := facts.nested.insert id.name ((facts.nested.getD id.name {}).insert unit) }
        | some _ => { facts with resolved := facts.resolved.insert id.name }
      let facts :=
        if (id.binding == some .module && !(id.declares && outerFunction == some id.name)) ||
            ClassSelf.references self id then
          let seen := facts.occurrences.getD id.name []
          if seen.head? == some unit then facts
          else { facts with occurrences := facts.occurrences.insert id.name (unit :: seen) }
        else facts
      if id.declares then
        { facts with
          declaring := facts.declaring.insert id.name (unit :: (facts.declaring.getD id.name []))
          inlineExported := if exported then facts.inlineExported.insert id.name else facts.inlineExported }
      else facts
    | .declarator d =>
      match patternName d.id, d.init with
      | some x, some init => if anonymousDefinition init then name facts x else facts
      | _, _ => facts
    | .expr (.assign _ left right) | .pattern (.assign left right) =>
      if anonymousDefinition right then assigned facts left else facts
    | .stmt (.declaration (.function_ f)) =>
      match f.id with
      | some id => name facts id.name
      | none => facts
    | .stmt (.declaration (.class_ c)) =>
      match c.id with
      | some id => name facts id.name
      | none => facts
    | .property p =>
      match p.shorthand, p.value with
      | true, .identifier id => facts.recordShorthand self id
      | _, _ => facts
    | .patternProperty _ (.identifier id) true
    | .patternProperty _ (.assign (.identifier id) _) true => facts.recordShorthand self id
    | .expr (.unknown _ _ ids) | .stmt (.unknown _ _ ids) =>
      { facts with unknown := ids.foldl (fun s id => s.insert id.name) facts.unknown }
    | _ => facts
  facts

/-- In a body, a destructuring default such as `{ run: task = () => 7 }`
names the arrow after the target, not the property key. The child enumerated
by the scanner records the target regardless of the preceding key's facts. -/
theorem scan_default_arrow (self : Option ClassSelf.Binding) (unit : Nat) (exported : Bool)
    (key : PropertyKey) (target : Identifier) (arrow : ESTree.Function)
    (resolved : target.binding = some .module) :
    let property := Node.patternProperty key (.assign (.identifier target) (.arrow arrow)) false
    ∃ child ∈ property.children, ∀ facts : RenameFacts,
      (scanNode self unit exported true facts child).namedInBody.contains target.name := by
  refine ⟨.pattern (.assign (.identifier target) (.arrow arrow)), ?_, ?_⟩
  · simp [Node.children, Node.ofPattern]
  · intro facts
    simp [scanNode, anonymousDefinition, resolved, show (Resolution.module == Resolution.module) = true from rfl]

/-- Even in the declaring function's own unit, a module use in a
parameter default or closure must still participate in capture checking. -/
theorem scan_module_use (self : Option ClassSelf.Binding) (unit : Nat) (exported inBody : Bool)
    (facts : RenameFacts) (id : Identifier) (outer : Option String)
    (resolved : id.binding = some .module) (use : id.declares = false) :
    unit ∈ (scanNode self unit exported inBody facts (.identifier id) outer).occurrences.getD id.name [] := by
  simp [scanNode, resolved, use, show (Resolution.module == Resolution.module) = true from rfl]
  split
  · cases h : facts.occurrences.getD id.name [] <;> simp_all
  · simp

/-- A `var` declares in the variable environment but ResolveBinding for its
write starts in the lexical environment. ForIn/OfBodyEvaluation writes even
without an initializer. Only module declarations survive `bindingNames`, so a
function or static block inside the catch cannot contribute its own `var`. -/
def RenameFacts.recordCatchWrites (facts : RenameFacts) (params : List String)
    (d : VariableDeclaration) (iteration : Bool) : RenameFacts :=
  if params.isEmpty || d.kind != .var then facts else
  d.declarations.foldl (init := facts) fun facts v =>
    if !iteration && v.init.isNone then facts else
    (StandInSummary.bindingNames v.id).foldl (init := facts) fun facts x =>
      if params.contains x then { facts with catchWrites := facts.catchWrites.insert x } else facts

partial def scan (self : Option ClassSelf.Binding) (outer : Option String) (unit : Nat) (exported inBody : Bool)
    (catchParams : List String)
    (facts : RenameFacts) (node : Node) : RenameFacts :=
  let catchParams := match node with
    | .catchClause { param := some (.identifier id), .. } => id.name :: catchParams
    | _ => catchParams
  let facts := match node with
    | .stmt (.declaration (.variable d)) => facts.recordCatchWrites catchParams d false
    | .stmt (.forIn (.variable d) ..) | .stmt (.forOf _ (.variable d) ..) =>
      facts.recordCatchWrites catchParams d true
    | _ => facts
  node.children.foldl (scan self outer unit exported (inBody || opensBody node) catchParams)
    (scanNode self unit exported inBody facts node outer)

def RenameFacts.ofNodes (nodes : Array TopLevel) : RenameFacts :=
  nodes.zipIdx.foldl (init := {}) fun facts (node, i) =>
    let exported := node.item matches .exportNamed { declaration := some _, .. }
    -- Only declaration names resolved in the enclosing module are eligible.
    -- A named function expression or class can introduce its own scope.
    let outer := match node.item with
      | .statement (.declaration (.function_ f)) => f.id.map (·.name)
      | _ => none
    scan (ClassSelf.ofItem node.item) outer i exported false [] facts (Node.ofModuleItem node.item)

/-- Once renamed, a binding no longer answers to its original name.
No other identity may already own that spelling in the incoming table. -/
theorem Renames.stale (r : Renames) (x shown : String) (changed : x ≠ shown)
    (reserved : ∀ p ∈ r, p.2 ≠ x) : (r.set x shown).identity? x = none := by
  have absent : (r.filter (·.1 != x)).find? (·.2 == x) = none := by
    apply List.find?_eq_none.mpr
    simp only [List.mem_filter, beq_iff_eq]
    grind
  simp [Renames.set, Renames.identity?, beq_eq_false_iff_ne.mpr changed,
    beq_eq_false_iff_ne.mpr (Ne.symm changed), absent]

/-- Why a rename was refused, for reports that count refusals by kind. -/
inductive RenameRefusal.Category where
  /-- The named module is not a current module, or is an opaque stand-in. -/
  | module
  /-- The binding is not a module-scope declaration held by the module. -/
  | notDeclared
  | invalidName
  | unchanged
  /-- Opaque code may give a function or class the binding's spelling as its `name`. -/
  | opaqueName
  | catchWrite
  | inlineExport
  | shorthandProperty
  | unknownSyntax
  /-- `to` already names a binding, reference or global of the module. -/
  | collision
  /-- Several requested renames of one original module claim the same `to`. -/
  | duplicateName
  deriving Repr, DecidableEq

def RenameRefusal.Category.toString : RenameRefusal.Category → String
  | .module => "module"
  | .notDeclared => "not_declared"
  | .invalidName => "invalid_name"
  | .unchanged => "unchanged"
  | .opaqueName => "opaque_name"
  | .catchWrite => "catch_write"
  | .inlineExport => "inline_export"
  | .shorthandProperty => "shorthand_property"
  | .unknownSyntax => "unknown_syntax"
  | .collision => "collision"
  | .duplicateName => "duplicate_name"

structure RenameRefusal where
  category : RenameRefusal.Category
  reason : String

/-- Whether an opaque statement of `modules` can mean the binding spelled `x`. Such a statement names the
functions it declares by their spelling (`initOpaque`), and its world request may define one named after `x`. -/
def opaqueMeans (modules : List CoreJS.Module) (x : String) : Bool :=
  modules.any fun m => m.body.any fun
    | (_, .opaque _ decls funs free _) => (CoreJS.opaqueNames decls funs free).contains x
    | _ => false

/-- Even a return to the original spelling can displace a later claimant.
A new chain link may take a resolved spelling only after its owner moved
away. Do not close a cycle through an intermediate name. -/
def RenameFacts.collision (facts : RenameFacts) (r : Renames) (x dest : String) : Bool :=
  let reserved := facts.resolved.contains dest && (!r.any (·.1 == dest) || r.any (·.1 == x))
  r.any (·.2 == dest) || (dest != x && (reserved || facts.capture x dest))

/-- The identity a rename gives the new spelling `to`, after the checks.
`holds unit` says whether the named module currently holds the source unit.
`opaqueCode x` says whether opaque code of the original module can mean `x` (`opaqueMeans`). -/
def _root_.Debundle.Request.RenameOperation.check (op : RenameOperation) (facts : RenameFacts) (renames : Renames)
    (holds : Nat → Bool) (opaqueCode : String → Bool) : Except RenameRefusal String := do
  let refuse {α : Type} (category : RenameRefusal.Category) (reason : String) : Except RenameRefusal α :=
    throw { category, reason }
  let some x := renames.identity? op.binding
    | refuse .notDeclared s!"`{op.binding}` names no binding of `{op.module}`"
  let units := facts.declaring.getD x []
  if units.isEmpty then
    refuse .notDeclared s!"`{op.binding}` is not a module-scope declaration of `{op.module}`"
  unless units.any holds do
    refuse .notDeclared s!"the declaration of `{op.binding}` is not in `{op.module}`"
  unless SplitPlan.Emit.printableBinding op.to do
    refuse .invalidName s!"`{op.to}` is not a valid binding name"
  if op.to == op.binding then
    refuse .unchanged s!"`{op.binding}` already has that name"
  if facts.named.contains x && opaqueCode x then
    refuse .opaqueName
      s!"`{op.binding}` names a function or class that opaque code makes, whose `name` keeps the old spelling"
  if facts.namedInBody.contains x then
    refuse .opaqueName
      s!"a function body assigns a function or class to `{op.binding}`; opaque code names it by the old spelling"
  if facts.inlineExported.contains x then
    refuse .inlineExport s!"`{op.binding}` is published by an inline export, whose public name would change"
  if facts.shorthand.contains x then
    refuse .shorthandProperty s!"`{op.binding}` appears in a shorthand property, whose key would change"
  if facts.unknown.contains x || facts.unknown.contains op.to then
    refuse .unknownSyntax s!"`{op.binding}` or `{op.to}` appears in syntax the printer cannot rename"
  if facts.catchWrites.contains x then
    refuse .catchWrite s!"renaming `{op.binding}` would redirect a `var` write from a catch parameter to the module binding"
  if facts.collision renames x op.to then
    refuse .collision s!"`{op.to}` already names a binding or global in `{op.module}`"
  return x

/-- A displayed spelling can coincide with a resolved name only if the
original owner has moved away. It avoids nested names at every use and
has a unique owner. -/
def Renames.Separated (r : Renames) (facts : RenameFacts) : Prop :=
  (∀ p ∈ r, (facts.resolved.contains p.2 → ∃ q ∈ r, q.1 = p.2) ∧
    facts.capture p.1 p.2 = false) ∧
  ∀ p ∈ r, ∀ q ∈ r, p.2 = q.2 → p.1 = q.1

theorem Renames.separated_empty (facts : RenameFacts) : Separated [] facts := by
  simp [Separated]

private theorem lookup_mem {r : Renames} {x shown : String} (h : r.lookup x = some shown) :
    (x, shown) ∈ r := by
  induction r with
  | nil => contradiction
  | cons p tail ih =>
    obtain ⟨key, value⟩ := p
    simp only [List.lookup_cons] at h
    split at h <;> simp only [List.mem_cons] <;> grind

/-- Renamed identifiers read back through the unique owner of their
spelling. Unchanged identifiers cannot be mistaken for any chosen alias. -/
theorem Renames.Separated.restore_display {r : Renames} {facts : RenameFacts}
    (separated : r.Separated facts) {x : String} (resolved : facts.resolved.contains x) :
    r.restore (r.display x) = x := by
  unfold Renames.display Renames.restore
  cases entry : r.lookup x with
  | none =>
    have absent : r.find? (·.2 == x) = none := by
      apply List.find?_eq_none.mpr
      intro p mem
      intro heq
      have same : p.2 = x := by simpa using heq
      obtain ⟨q, hq, eq⟩ := (separated.1 p mem).1 (same ▸ resolved)
      have := List.lookup_eq_none_iff.mp entry q hq
      grind
    simp [absent]
  | some shown =>
    have owner := lookup_mem entry
    cases found : r.find? (·.2 == shown) with
    | none => exact False.elim (List.find?_eq_none.mp found _ owner (by simp))
    | some p =>
      have matchName : p.2 = shown := by simpa using List.find?_some found
      have same := separated.2 p (List.mem_of_find?_eq_some found) _ owner matchName
      simpa [found] using same

/-- Even after a sequence of display changes, every unit with a capture-sensitive
occurrence of a respelled identity is clear of nested bindings of its final spelling. -/
theorem Renames.Separated.no_capture {r : Renames} {facts : RenameFacts} (safe : r.Separated facts)
    {x : String} {unit : Nat} (changed : r.display x ≠ x) (site : unit ∈ facts.occurrences.getD x []) :
    (facts.nested.getD (r.display x) {}).contains unit = false := by
  unfold Renames.display at *
  cases h : r.lookup x with
  | none => simp [h] at changed
  | some shown =>
    have clear := (safe.1 _ (lookup_mem h)).2
    simp [RenameFacts.capture] at clear
    simpa using clear unit site

theorem _root_.Debundle.Request.RenameOperation.check_separated {op : RenameOperation} {facts : RenameFacts}
    {r : Renames} {holds : Nat → Bool} {opaqueCode : String → Bool} {x : String}
    (before : r.Separated facts) (accepted : op.check facts r holds opaqueCode = .ok x) :
    (r.set x op.to).Separated facts := by
  have fresh : (∀ p ∈ r, p.2 ≠ op.to) ∧ (op.to = x ∨
      ((facts.resolved.contains op.to → ∃ q ∈ r, q.1 = op.to) ∧ facts.capture x op.to = false)) := by
    cases found : r.identity? op.binding with
    | none => simp only [RenameOperation.check, found] at accepted; contradiction
    | some original =>
      have refusal (reason : RenameRefusal) :
          (throw reason : Except RenameRefusal Unit) = .error reason := rfl
      simp only [RenameOperation.check, found, refusal, bind, Except.bind, pure, Except.pure] at accepted
      have passed : facts.collision r x op.to = false := by grind
      simp [RenameFacts.collision] at passed
      grind
  unfold Renames.Separated at *
  unfold Renames.set
  split <;> simp only [List.mem_cons, List.mem_filter] <;> grind

/-- In a body, assigning an anonymous function or class to a module binding
can give it the target's spelling as its observable name. An accepted rename
preserves the display of every such target recorded by the scan. -/
theorem _root_.Debundle.Request.RenameOperation.check_preserves_body_name {op : RenameOperation} {facts : RenameFacts}
    {r : Renames} {holds : Nat → Bool} {opaqueCode : String → Bool} {x target : String}
    (accepted : op.check facts r holds opaqueCode = .ok x)
    (named : facts.namedInBody.contains target) :
    (r.set x op.to).display target = r.display target := by
  rw [Renames.display_set]
  split
  · subst target
    cases found : r.identity? op.binding with
    | none => simp only [RenameOperation.check, found] at accepted; contradiction
    | some original =>
      have refusal (reason : RenameRefusal) :
          (throw reason : Except RenameRefusal Unit) = .error reason := rfl
      simp only [RenameOperation.check, found, refusal, bind, Except.bind, pure, Except.pure] at accepted
      grind
  · rfl

/-- At a body assignment `task = () => ...`, the resolved module target
supplies the inferred name. The scan step provides the guard's premise. -/
theorem _root_.Debundle.Request.RenameOperation.check_preserves_arrow_assignment {op : RenameOperation}
    {self : Option ClassSelf.Binding}
    {unit : Nat} {exported : Bool} {facts : RenameFacts} {target : Identifier} {arrow : ESTree.Function}
    {r : Renames} {holds : Nat → Bool} {opaqueCode : String → Bool} {x : String}
    (resolved : target.binding = some .module)
    (accepted : op.check (scanNode self unit exported true facts
      (.expr (.assign .assign (.identifier target) (.arrow arrow)))) r holds opaqueCode = .ok x) :
    (r.set x op.to).display target.name = r.display target.name := by
  refine RenameOperation.check_preserves_body_name accepted ?_
  simp [scanNode, anonymousDefinition, resolved, show (Resolution.module == Resolution.module) = true from rfl]

/-! ## Printing and reading back -/

/-- The identifier callback in `corePrograms` gives both the declaration and
each resolved module use the requested spelling, even if the request used
an intermediate name. All other identifier metadata stays intact. -/
theorem _root_.Debundle.Request.RenameOperation.emits_target {op : RenameOperation} {facts : RenameFacts}
    {r : Renames} {holds : Nat → Bool} {opaqueCode : String → Bool} {x : String}
    (accepted : op.check facts r holds opaqueCode = .ok x)
    (self : Option ClassSelf.Binding) (id : Identifier) (resolved : id.binding = some .module)
    (selected : r.identity? op.binding = some id.name) :
    SplitPlan.Emit.displayIdentifier (r.set x op.to).display self id = { id with name := op.to } := by
  have same : id.name = x := by
    have refusal (reason : RenameRefusal) :
        (throw reason : Except RenameRefusal Unit) = .error reason := rfl
    simp only [RenameOperation.check, selected, refusal, bind, Except.bind, pure, Except.pure] at accepted
    grind
  simp [SplitPlan.Emit.displayIdentifier, resolved, Renames.display_set, same,
    show (Resolution.module == Resolution.module) = true from rfl]

def restoreName (restore : String → String) : ModuleExportName → ModuleExportName
  | .identifier id => .identifier { id with name := restore id.name }
  | name => name

def restoreIdentifier (restore : String → String) (classSelf : Option ClassSelf.Binding)
    (id : Identifier) : Identifier :=
  if id.binding == some .module || id.binding == some .imported || ClassSelf.references classSelf id then
    { id with name := restore id.name }
  else id

/-- For a chain checked against one part's original facts, even identifiers
other than the last selected binding read back through the final table.
This compares the two identifier callbacks, assuming module resolution. -/
theorem Renames.checked_emission {facts : RenameFacts} {before after : Renames}
    {holds : Nat → Bool} {opaqueCode : String → Bool} {ops : List RenameOperation}
    (initial : before.Separated facts)
    (accepted : ops.foldlM (fun (r : Renames) op => do
      let x ← op.check facts r holds opaqueCode
      pure (r.set x op.to)) before = .ok after) :
    after.Separated facts ∧
    ∀ (id : Identifier) (source output : Option ClassSelf.Binding),
      id.binding = some .module → facts.resolved.contains id.name →
      restoreIdentifier after.restore output (SplitPlan.Emit.displayIdentifier after.display source id) = id := by
  induction ops generalizing before with
  | nil =>
    cases accepted
    refine ⟨initial, ?_⟩
    intro id source output resolved known
    simp [SplitPlan.Emit.displayIdentifier, restoreIdentifier, resolved, initial.restore_display known,
      show (Resolution.module == Resolution.module) = true from rfl]
    rw [← resolved]
  | cons op ops ih =>
    rw [List.foldlM_cons] at accepted
    cases step : op.check facts before holds opaqueCode with
    | error why => rw [step] at accepted; contradiction
    | ok x =>
      rw [step] at accepted
      exact ih (RenameOperation.check_separated initial step) accepted

def restoreExportSpecifier (restore : String → String) (ownExports : Bool) (s : ExportSpecifier) :
    ExportSpecifier :=
  { local_ := restoreName restore s.local_
    exported := if ownExports then restoreName restore s.exported else s.exported }

/-- A public export keeps its external name. After a checked chain, reading
back a local reference to a different resolved binding cannot reproduce the
expected export, even when the two cells contain the same value. -/
theorem Renames.checked_export_target {facts : RenameFacts} {after : Renames}
    {holds : Nat → Bool} {opaqueCode : String → Bool} {ops : List RenameOperation}
    (accepted : ops.foldlM (fun (r : Renames) op => do
      let x ← op.check facts r holds opaqueCode
      pure (r.set x op.to)) [] = .ok after)
    (id : Identifier) (known : facts.resolved.contains id.name)
    (published : ModuleExportName) (expected : String) :
    restoreExportSpecifier after.restore false
        ⟨.identifier { id with name := after.display id.name }, published⟩ =
      ⟨.identifier { id with name := expected }, published⟩ ↔ id.name = expected := by
  have separated := (checked_emission (separated_empty facts) accepted).1
  simp [restoreExportSpecifier, restoreName, separated.restore_display known]

/-- Map each printed spelling of a module's bindings back to its identity.
`worker target` says whether an import target is a module split from the
same original module, whose generated export names follow the table; other
targets keep their public names. `ownExports` says the same for this module. -/
def restoreItem (restore : String → String) (worker : String → Bool) (importer : String) (ownExports : Bool)
    (item : ModuleItem) : ModuleItem :=
  match item with
  | .import_ d =>
    let generated :=
      match d.source.value with
      | some (.string request) =>
        match CoreJS.ModuleInput.resolve importer request with
        | .ok target => worker target
        | .error _ => false
      | _ => false
    .import_ { d with specifiers := d.specifiers.map fun
      | .named imported l =>
        .named (if generated then restoreName restore imported else imported) { l with name := restore l.name }
      | .default l => .default { l with name := restore l.name }
      | .namespace l => .namespace { l with name := restore l.name } }
  | .exportNamed e@{ declaration := none, source := none, .. } =>
    .exportNamed { e with specifiers := e.specifiers.map (restoreExportSpecifier restore ownExports) }
  | _ =>
    SplitPlan.Emit.mapBindings restore (restoreIdentifier restore (ClassSelf.ofItem item)) item

def restoreProgram (restore : String → String) (worker : String → Bool) (name : String) (p : Program) : Program :=
  { p with body := p.body.map fun node =>
      { node with item := restoreItem restore worker name (worker name) node.item } }

end Debundle.Checker

end
