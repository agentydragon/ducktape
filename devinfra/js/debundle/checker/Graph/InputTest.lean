module

import Checker.Graph.Input
import CoreJS.Modules.ProgramLink

open CoreJS Debundle.Checker

private def load (spec : String) (names : Array ESTree.ImportSpecifier) : ESTree.TopLevel :=
  ⟨none, .import_ ⟨names, { value := some (.string spec) }, #[]⟩⟩

private def named (pub cell : String) : ESTree.ImportSpecifier :=
  .named (.string { value := some (.string pub) }) { name := cell }

public def main : IO Unit := do
  let nodes := #[load "pkg" #[named "a-b" "one", .default { name := "main" }],
    load "pkg" #[.namespace { name := "ns" }], load "pkg" #[named "a-b" "two"], load "node:events" #[]]
  let entry : GraphModule :=
    { name := "entry.mjs", ast := { body := nodes, sourceType := .module }, source := "", nodes }
  let input ← IO.ofExcept (GraphInput.push {} entry)
  for name in ["local.mjs", "node:", "host:node:path"] do
    if (input.pushHostModule name).isOk then throw (IO.userError s!"accepted invalid host name {name}")
  let input ← IO.ofExcept (input.pushHostModule "host:pkg")
  let input ← IO.ofExcept (input.pushHostModule "node:events")
  let #[importerFile, hostFile, sideFile] := input.files
    | throw (IO.userError "wrong host graph")
  let importer := importerFile.original
  let file := hostFile.source
  let host := hostFile.original
  let other := sideFile.source
  let side := sideFile.original
  unless input.nextUnit.toNat == 8 && input.standIns.isEmpty do
    throw (IO.userError "host rows must reserve graph slots without a stand-in")
  unless file.ast.sourceText == some file.source && file.source != other.source do
    throw (IO.userError "missing or shared selector source identity")
  let [(4, .opaque 4 decls [] [] .world)] := host.body | throw (IO.userError "expected one host world operation")
  let [(6, .opaque 6 [(_, .var)] [] [] .world)] := side.body
    | throw (IO.userError "missing side-effect-only world operation")
  unless decls.map Prod.fst == host.exports.map (·.localName) && decls.all (·.2 == .var) &&
      host.exports.map (·.publicName) == ["a-b", "default", "*"] do
    throw (IO.userError "wrong order or mutability of the world's cells")
  let again ← IO.ofExcept (GraphInput.decode { profile := .standaloneECMAScript } (.ofNat 4) file)
  unless again.templateSites.isEmpty && again.original.exports == host.exports &&
      (again.original.body matches [(4, .opaque 4 _ [] [] .world)]) do
    throw (IO.userError "host decode depended on the JavaScript lowering profile")
  let program : Program := ⟨entry.name, [importer, host, side]⟩
  let .ok linked _ := link program (initialState World.probe program.regions [])
    | throw (IO.userError "host graph did not link")
  let some (_, env) := linked.find? (·.1.name == entry.name) | throw (IO.userError "missing entry")
  let some [one, two, main, ns] := ["one", "two", "main", "ns"].mapM (env.vars.lookup ·)
    | throw (IO.userError "missing host bindings")
  unless one == two && one != main && ns != one && ns != main do
    throw (IO.userError "wrong host cell identity")
  let original : LinkedInput.OriginalUnits :=
    { nodes := input.files.flatMap fun lowered => lowered.source.nodes
      paths := input.files.flatMap fun lowered => lowered.source.nodes.map fun _ => lowered.source.name }
  let read := fun name rows ids =>
    LinkedInput.parseLinkedModuleWithOrdinals name rows ids (sourceNodes := some original)
  let decoded ← IO.ofExcept (read file.name file.nodes [4])
  unless decoded.exports == host.exports && (decoded.body matches [(4, .opaque 4 _ [] [] .world)]) do
    throw (IO.userError "readback did not recover the host world operation")
  let changed := (HostModule.descriptor file.name
    [{ publicName := "a-b", localName := "export1" },
      { publicName := "default", localName := "export0" },
      { publicName := "*", localName := "namespace" }]).body
  if (HostModule.decode file.name 4 changed).isOk then
    throw (IO.userError "accepted a noncanonical host export table")
  if (read file.name changed [4]).isOk || (read file.name file.nodes [6]).isOk ||
      (read side.name file.nodes [4]).isOk || (read file.name file.nodes []).isOk then
    throw (IO.userError "readback accepted a retargeted host cell or graph identity")
