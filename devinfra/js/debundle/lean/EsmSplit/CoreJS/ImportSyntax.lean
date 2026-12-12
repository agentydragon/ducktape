module

public import EsmSplit.CoreJS.ImportSurface

public section

namespace CoreJS.ImportSyntax

open ESTree

/-- Child indices below the normalized executable unit identify an AST position independently of
native source spans. The token itself is read at the original span from this physical module. -/
structure Use where
  position : List Nat
  token : ImportSurface.Token

private partial def uses (path : String) (text : Option OutputCheck.Original) (node : Node)
    (reversePath : List Nat) (acc : Array Use) : Except String (Array Use) := do
  if let .expr (.importCall (.literal l) none) := node then
    if let .ok request := ESTreeName.stringLiteral l then
      if let .dynamicImport target := (ModuleInput.Location.mk path false).importInstruction request then
        let some original := text | throw "missing native module source"
        let some span := l.span | throw "missing native import token span"
        let some raw := l.raw | throw "missing native import token spelling"
        unless (← original.slice span.start span.stop) == raw do throw "the parsed import token differs from its source"
        return acc.push ⟨reversePath.reverse, ⟨"", raw, request, target⟩⟩
  let mut result := acc
  let children := node.children
  for h : index in [:children.size] do
    result ← uses path text children[index] (index :: reversePath) result
  return result

/-- All relative, resolved literal requests without options, including requests in top-level
initializers, branches and operands outside callables. -/
def read (path : String) (text : Option OutputCheck.Original) (item : ModuleItem) : Except String (List Use) := do
  return (← uses path text (Node.ofModuleItem (OutputCheck.executableItem item)) [] #[]).toList

/-- The source is rewritten only at the actual argument of a literal import without options. -/
def rebase (origin destination : String) (item : ModuleItem) : ModuleItem :=
  if origin == destination then item else
    Id.run <| ESTree.Map.moduleItem {
      function := pure, taggedQuasi := pure
      importSpecifier := ModuleInput.rebaseImportSpecifier origin destination } item

def targets (rows : List Use) := rows.map fun row => (row.position, row.token.target)

def Permitted (sourcePath outputPath : String) (sourceText outputText : Option OutputCheck.Original)
    (sourceItem outputItem : ModuleItem) : Prop :=
  ∃ old new, read sourcePath sourceText sourceItem = .ok old ∧ read outputPath outputText outputItem = .ok new ∧
    targets old = targets new ∧
    (old.zip new).all (fun (a,b) => ImportSurface.permitted outputPath a.token b.token) = true

/-- Select the role by AST position. An absent request does not denote an instruction. -/
def instructionAt (path : String) (text : Option OutputCheck.Original) (item : ModuleItem) (position : List Nat) :
    Except String (Option Prim) :=
  (read path text item).map fun rows => ((targets rows).lookup position).map Prim.dynamicImport

theorem Permitted.sameInstruction {sourcePath outputPath sourceText outputText sourceItem outputItem}
    (proof : Permitted sourcePath outputPath sourceText outputText sourceItem outputItem) (position : List Nat) :
    instructionAt sourcePath sourceText sourceItem position = instructionAt outputPath outputText outputItem position := by
  obtain ⟨old, new, ha, hb, eq, _⟩ := proof
  unfold instructionAt
  rw [ha, hb]
  change .ok (((targets old).lookup position).map Prim.dynamicImport) =
    (Except.ok (((targets new).lookup position).map Prim.dynamicImport) : Except String (Option Prim))
  rw [eq]

def check (sourcePath outputPath : String) (sourceText outputText : Option OutputCheck.Original)
    (sourceItem outputItem : ModuleItem) : Except String (PLift (Permitted sourcePath outputPath sourceText outputText sourceItem outputItem)) := do
  match ha : read sourcePath sourceText sourceItem, hb : read outputPath outputText outputItem with
  | .error why, _ | _, .error why => throw why
  | .ok old, .ok new =>
    if places : targets old = targets new then
      if spellings : (old.zip new).all (fun (a,b) => ImportSurface.permitted outputPath a.token b.token) then
        return ⟨old, new, ha, hb, places, spellings⟩
      throw "unnecessary or noncanonical edit of a dynamic import request"
    throw "dynamic import positions or resolved targets differ"

end CoreJS.ImportSyntax

end
