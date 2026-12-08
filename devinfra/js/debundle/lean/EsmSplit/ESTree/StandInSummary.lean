module

public import EsmSplit.ESTree.Decode
public import EsmSplit.ESTree.Node

@[expose] public section

/-! An opaque module's interface, collected from a resolved program without lowering its body. -/

namespace ESTree.StandInSummary

open Lean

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
  exports : List (String × String)
  decls : List (String × VariableKind)
  funs : List Hoist
  free : List String
  writtenImports : List String
  dependent : Bool
  dynamicImports : List String
  sourceText : String
  /-- Resolved declaration units for a possible esbuild field-helper provider. -/
  helperProgram : Option Program := none

private def declKind : String → Except String VariableKind
  | "var" => pure .var
  | "let" => pure .let_
  | "const" => pure .const
  | other => throw s!"unsupported stand-in declaration kind {other}"

private def hoistKind : String → Except String HoistKind
  | "ordinary" => pure .ordinary
  | "async" => pure .async
  | "generator" => pure .generator
  | "asyncGenerator" => pure .asyncGenerator
  | other => throw s!"unsupported stand-in function kind {other}"

private def pairs (j : Json) (key : String) : Except String (List (String × String)) := do
  (← j.getObjValAs? (List Json) key).mapM fun pair => do
    let #[a, b] ← pair.getArr? | throw s!"expected pairs in {key}"
    return (← a.getStr?, ← b.getStr?)

/-- Decode the Acorn wire format at the frontend boundary. -/
def Summary.fromAcorn (name : String) (j : Json) : Except String Summary := do
  let sourceText ← j.getObjValAs? String "sourceText"
  let imports ← (← j.getObjValAs? (List Json) "imports").mapM fun item => do
    let .import_ decl := (← Decode.topLevel item).item | throw s!"{name}: expected an import declaration"
    pure decl
  let decls ← (← pairs j "decls").mapM fun (x, kind) => return (x, ← declKind kind)
  let funs ← (← j.getObjValAs? (List Json) "funs").mapM fun f => do
    let name ← f.getObjValAs? String "name"
    let length ← f.getObjValAs? Nat "length"
    let kind ← hoistKind (← f.getObjValAs? String "kind")
    return ({ name, length, kind } : Hoist)
  let free ← j.getObjValAs? (List String) "free"
  let exports ← pairs j "exports"
  let writtenImports ← j.getObjValAs? (List String) "writtenImports"
  let dynamicImports ← j.getObjValAs? (List String) "dynamicImports"
  let dependent ← j.getObjValAs? Bool "dependent"
  let helperProgram ← (j.getObjVal? "helperProgram").toOption.mapM Decode.program
  return { imports, exports, decls, funs, free, writtenImports, dependent, dynamicImports, sourceText, helperProgram }

private partial def bindingNames (p : Pattern) : Array String :=
  match p with
  | .identifier id => if id.declares then #[id.name] else #[]
  | .rest p | .assign p _ => bindingNames p
  | .object ps => ps.flatMap fun
    | .property _ p _ | .rest p => bindingNames p
  | .array ps => ps.flatMap fun p => p.elim #[] bindingNames
  | .member _ => #[]

private def variableNames (d : VariableDeclaration) : Array String :=
  d.declarations.flatMap (bindingNames ∘ (·.id))

private def addName (names : Array String) (id : Option Identifier) : Array String :=
  if let some id := id then
    if id.declares then names.push id.name else names
  else names

private def declarationNames : Declaration → Array String
  | .variable d => variableNames d
  | .function_ f => addName #[] f.id
  | .class_ c => addName #[] c.id

private def exportName : ModuleExportName → Except String String
  | .identifier id => pure id.name
  | .string l => do
    let some name := l.string? | throw "expected a string literal"
    pure name

private def functionSummary (name : String) (f : Function) : Hoist :=
  let length := (f.params.findIdx? fun | .rest _ | .assign .. => true | _ => false).getD f.params.size
  let kind : HoistKind := if f.generator then
    if f.async then .asyncGenerator else .generator
  else if f.async then .async else .ordinary
  { name, length, kind }

private structure Scan where
  declared : Std.HashSet String := {}
  decls : Array (String × VariableKind) := #[]
  funs : Array Hoist := #[]
  usedImports : Std.HashSet String := {}
  dependent : Bool := false
  dynamicImports : Array (Nat × String) := #[]

private def Scan.addDecl (s : Scan) (kind : VariableKind) (name : String) : Scan :=
  if s.declared.contains name then s
  else { s with declared := s.declared.insert name, decls := s.decls.push (name, kind) }

/-- Visit module-scope declarations in source order, including variables hoisted through blocks. -/
private def children (n : Node) : Array Node :=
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

private partial def scan (s : Scan) (n : Node) : Except String Scan := do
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
        if request.startsWith "./" || request.startsWith "../" then
          let some span := lit.span | throw "missing dynamic import span"
          s := { s with dynamicImports := s.dynamicImports.push (span.start, request) }
      pure s
    | _ => pure s
  (children n).foldlM scan s

private def defaultExport : DefaultExport → Except String String
  | .function_ { id := some id, .. } | .class_ { id := some id, .. } => pure id.name
  | _ => throw "unsupported anonymous default export in a stand-in"

/-- Order names as JavaScript's string sort does, by UTF-16 code units. -/
private def utf16 (name : String) : List Nat :=
  name.toList.flatMap fun c =>
    let code := c.toNat
    if code < 0x10000 then [code]
    else [0xd800 + (code - 0x10000) / 0x400, 0xdc00 + (code - 0x10000) % 0x400]

/-- Only send declaration-only providers with a possible capture of `Object.defineProperty`
to the selective decoder. It checks binding resolution and the two actual helper bodies. -/
private def helperCandidate (program : Program) : Bool :=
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
  let mut exports : Array (String × String) := #[]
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
        exports := exports ++ (declarationNames decl).map fun name => (name, name)
      for spec in d.specifiers do
        exports := exports.push (← exportName spec.exported, ← exportName spec.local_)
    | .exportDefault decl => exports := exports.push ("default", ← defaultExport decl)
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
    sourceText := sourceText
    helperProgram := if helperCandidate program then some program else none
  }

end ESTree.StandInSummary

end
