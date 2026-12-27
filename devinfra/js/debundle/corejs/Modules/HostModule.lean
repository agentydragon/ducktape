module

public import CoreJS.Modules.ModuleInput
public import ESTree.SourceOffsets

@[expose] public section

namespace CoreJS.HostModule

/-- Every importer of a public name sees one mutable cell. Keep first request
order for the world's argument slots, followed by the namespace even for a
side-effect-only request. The opaque code is the graph unit's identity. -/
def build (name : String) (id : Nat) (requested : List Name) : Except String Module := do
  unless (ModuleInput.hostSpecifier? name).bind ModuleInput.hostModule? == some name do
    throw s!"{name} does not name a host module"
  let names := (requested.filter (· != ModuleInput.namespaceExport)).eraseDups
  let exports := names.zipIdx.map (fun (pub, i) =>
    { publicName := pub, localName := s!"export{i}" : ESTree.ExportBinding }) ++
    [{ publicName := ModuleInput.namespaceExport, localName := "namespace" }]
  let decls := exports.map fun binding => (binding.localName, DeclKind.var)
  return { name, imports := [], body := [(id, .opaque id decls [] [] .world)], exports }

/-- Model-only rows for the graph's site and export checks. A block holds the
declarations in a single executable slot regardless of the number of cells;
the export table occupies the next, non-executable ordinal. Neither row is
printed or lowered to determine the world operation.

Selector receipts identify their input by text, and readback verifies the
rows' source ranges. Use a two-line description of these rows, not JS. -/
def descriptor (name : String) (exports : List ESTree.ExportBinding) : ESTree.Program :=
  let header := "host module " ++ name
  let text := header ++ "\n" ++
    (Lean.toJson (exports.map fun binding => (binding.publicName, binding.localName))).compress
  let boundary := (ESTree.SourceOffsets.ranges header).utf16Length
  let stop := (ESTree.SourceOffsets.ranges text).utf16Length
  let vars := exports.toArray.map fun binding =>
    { span := none, id := .identifier { name := binding.localName, binding := some .module, declares := true },
      init := none : ESTree.VariableDeclarator }
  let specs := exports.toArray.map fun binding =>
    { local_ := .identifier { name := binding.localName, binding := some .module },
      exported := .string { value := some (.string binding.publicName) } : ESTree.ExportSpecifier }
  { sourceType := .module, sourceText := some text
    body := #[
      ⟨some ⟨0, boundary⟩, .statement (.block #[.declaration (.variable ⟨.var, vars⟩)])⟩,
      ⟨some ⟨boundary + 1, stop⟩, .exportNamed ⟨none, specs, none, #[]⟩⟩] }

/-- Reconstruct a host module from its public names. Exact comparison with
the canonical rows also checks the declaration order and each local target. -/
def decode (name : String) (id : Nat) (nodes : Array ESTree.TopLevel) : Except String Module := do
  let some (ESTree.TopLevel.mk _ (.exportNamed table)) := nodes[1]? | throw s!"{name}: missing host export table"
  let names ← table.specifiers.toList.mapM fun spec => ESTreeName.moduleExportName spec.exported
  let m ← build name id names
  unless nodes == (descriptor name m.exports).body do throw s!"{name}: invalid host module cells or exports"
  return m

end CoreJS.HostModule

end
