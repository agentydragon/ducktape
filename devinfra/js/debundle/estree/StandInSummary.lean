module

public import ESTree.ModuleRequest
public import ESTree.Node
public import ESTree.PatternBindings

@[expose] public section

/-! An opaque module's interface, collected from a resolved program without lowering its body. -/

namespace ESTree.StandInSummary

inductive HoistKind where
  | ordinary
  | async
  | generator
  | asyncGenerator

structure Hoist where
  name : String
  length : Nat
  kind : HoistKind

structure Summary where
  imports : List ImportDeclaration
  exports : List ExportBinding
  decls : List (String × VariableKind)
  funs : List Hoist
  free : List String
  writtenImports : List String
  dependent : Bool
  /-- Keep every literal request. The graph resolves local paths against its root URL. -/
  dynamicImports : List String
  absoluteRequires : List String
  sourceText : String
  /-- Resolved declaration units for a possible esbuild field-helper provider. -/
  helperProgram : Option Program := none

def variableNames (d : VariableDeclaration) : Array String :=
  d.declarations.flatMap fun v =>
    v.id.bindingIds.filterMap fun id => if id.declares then some id.name else none

def addName (names : Array String) (id : Option Identifier) : Array String :=
  if let some id := id then
    if id.declares then names.push id.name else names
  else names

def declarationNames : Declaration → Array String
  | .variable d => variableNames d
  | .function_ f => addName #[] f.id
  | .class_ c => addName #[] c.id

def exportName : ModuleExportName → Except String String
  | .identifier id => pure id.name
  | .string l => do
    let some name := l.string? | throw "expected a string literal"
    pure name

def functionSummary (name : String) (f : Function) : Hoist :=
  let length := (f.params.findIdx? fun | .rest _ | .assign .. => true | _ => false).getD f.params.size
  let kind : HoistKind := if f.generator then
    if f.async then .asyncGenerator else .generator
  else if f.async then .async else .ordinary
  { name, length, kind }

structure Scan where
  declared : Std.HashSet String := {}
  decls : Array (String × VariableKind) := #[]
  funs : Array Hoist := #[]
  usedImports : Std.HashSet String := {}
  dependent : Bool := false
  dynamicImports : Array (Nat × String) := #[]
  absoluteRequires : Array String := #[]

def Scan.addDecl (s : Scan) (kind : VariableKind) (name : String) : Scan :=
  if s.declared.contains name then s
  else { s with declared := s.declared.insert name, decls := s.decls.push (name, kind) }

/-- Visit module-scope declarations in source order, including variables hoisted through blocks. -/
def children (n : Node) : Array Node :=
  match n with
  | .stmt (.if_ test consequent alternate) =>
    #[.ofExpr test, .stmt consequent] ++ alternate.toArray.map .stmt
  | .stmt (.switch discriminant cases) => #[.ofExpr discriminant] ++ cases.map .switchCase
  | .stmt (.try_ block handler finalizer) =>
    #[.stmt (.block block)] ++ handler.toArray.map .catchClause ++ finalizer.toArray.map (.stmt ∘ .block)
  | .stmt (.for_ init test update body) =>
    (init.toArray.map fun | .variable d => .ofDeclaration (.variable d) | .expr e => .ofExpr e) ++
      test.toArray.map .ofExpr ++ update.toArray.map .ofExpr ++ #[.stmt body]
  | .stmt (.forIn (.variable d) right body) | .stmt (.forOf _ (.variable d) right body) =>
    #[.ofDeclaration (.variable d), .ofExpr right, .stmt body]
  | _ => n.children

partial def scan (s : Scan) (n : Node) : Except String Scan := do
  let s ← match n with
    | .identifier { name, binding := some .imported, .. } =>
      pure { s with usedImports := s.usedImports.insert name }
    | .stmt (.declaration (.variable d)) =>
      pure ((variableNames d).foldl (fun s name => s.addDecl d.kind name) s)
    | .stmt (.declaration (.class_ { id := some id, .. })) =>
      pure (if id.declares then s.addDecl .let_ id.name else s)
    | .stmt (.declaration (.function_ f)) =>
      if let some id := f.id then
        if id.declares then do
          if s.declared.contains id.name then throw s!"redeclared function {id.name} in a stand-in"
          pure { s with declared := s.declared.insert id.name, funs := s.funs.push (functionSummary id.name f) }
        else pure s
      else pure s
    | .expr (.metaProperty { name := "import", .. } _) => pure { s with dependent := true }
    | .expr (.importCall source _) => do
      let mut s := { s with dependent := true }
      if let .literal lit := source then
        let some request := lit.string? | throw "expected a string literal"
        let some span := lit.span | throw "missing dynamic import span"
        s := { s with dynamicImports := s.dynamicImports.push (span.start, request) }
      pure s
    | .expr e => do
      let some path := e.absoluteRequire? | pure s
      pure { s with dependent := true, absoluteRequires := s.absoluteRequires.push path }
    | _ => pure s
  (children n).foldlM scan s

def defaultExport : DefaultExport → Except String String
  | .function_ { id := some id, .. } | .class_ { id := some id, .. } => pure id.name
  | _ => throw "unsupported anonymous default export in a stand-in"

/-- Order names as JavaScript's string sort does, by UTF-16 code units. -/
def utf16 (name : String) : List Nat :=
  name.toList.flatMap fun c =>
    let code := c.toNat
    if code < 0x10000 then [code]
    else [0xd800 + (code - 0x10000) / 0x400, 0xdc00 + (code - 0x10000) % 0x400]

/-- Only send declaration-only providers with a possible capture of `Object.defineProperty`
to the selective decoder. It checks binding resolution and the two actual helper bodies. -/
def helperCandidate (program : Program) : Bool :=
  program.body.all (fun node => node.item matches .import_ _ | .statement (.declaration (.variable _)) |
    .exportNamed { declaration := none, .. }) && program.body.any fun node =>
      match node.item with
      | .statement (.declaration (.variable d)) => d.declarations.any fun v => (v.init matches
        some (.member ⟨.identifier { name := "Object", .. }, .identifier { name := "defineProperty", .. }, false⟩))
      | _ => false

/-- Collect the module interface from the resolved JavaScript AST. -/
def summarize (program : Program) (writtenImports : List String) : Except String Summary := do
  let some sourceText := program.sourceText | throw "missing source text"
  let mut imports := #[]
  let mut exports : Array ExportBinding := #[]
  let mut scanned : Scan := {}
  for top in program.body do
    match top.item with
    | .import_ decl =>
      imports := imports.push decl
      continue
    | .exportAll _ => throw "unsupported re-export from another module"
    | .exportNamed d =>
      if d.source.isSome then throw "unsupported re-export from another module"
      if let some decl := d.declaration then
        exports := exports ++ (declarationNames decl).map fun name =>
          { publicName := name, localName := name }
      for spec in d.specifiers do
        exports := exports.push {
          publicName := ← exportName spec.exported
          localName := ← exportName spec.local_ }
    | .exportDefault decl => exports := exports.push {
        publicName := "default"
        localName := ← defaultExport decl }
    | .statement _ => pure ()
    scanned ← scan scanned (.ofModuleItem top.item)
  let free := scanned.usedImports.toList.mergeSort fun a b => !(List.lex (utf16 b) (utf16 a))
  let dynamicImports := (scanned.dynamicImports.toList.mergeSort (fun a b => a.1 ≤ b.1)).map Prod.snd
  return {
    imports := imports.toList
    exports := exports.toList
    decls := scanned.decls.toList
    funs := scanned.funs.toList
    free := free
    writtenImports := writtenImports
    dependent := scanned.dependent
    dynamicImports := dynamicImports
    absoluteRequires := scanned.absoluteRequires.toList
    sourceText := sourceText
    helperProgram := if helperCandidate program then some program else none
  }

end ESTree.StandInSummary

end
