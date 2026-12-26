module

public import EsmSplit.CoreJS.Modules.ModuleLocation

public section

/-! Which lines of the spec's `host` section would let a unit with `import()` or `import.meta` leave its module. This
only serves the explanation: the author has to confirm that the lines are true of the host. -/

namespace Debundle.Checker

open CoreJS

/-- Facts of the `host` section about loading modules. -/
private structure ModuleFacts where
  shared : List SharedMeta := []
  /-- `import_meta.resolve: by_path` -/
  resolve : Bool := false

private def ModuleFacts.text (facts : ModuleFacts) : String :=
  let keys := (if facts.resolve then ["resolve: by_path"] else []) ++ facts.shared.filterMap fun
    | .absentKey key => some s!"{key}: absent"
    | .absoluteRequire => some "require: same_in_every_module"
    | .hostImport _ => none
  let modules := facts.shared.filterMap fun
    | .hostImport request => some request.quote
    | _ => none
  " and ".intercalate <|
    (if keys.isEmpty then [] else [s!"`import_meta: \{ {", ".intercalate keys} }`"]) ++
    if modules.isEmpty then [] else [s!"`modules: [{", ".intercalate modules}]`"]

/-- The fact that covers each use in `n` that depends on its module, or `none` if one has no such fact. -/
private partial def factsFor (shared : List SharedMeta) (location : ModuleInput.Location) (n : ESTree.Node) :
    Option ModuleFacts := do
  let below := n.children.foldlM (init := ({} : ModuleFacts)) fun acc child => do
    let facts ← factsFor shared location child
    return { shared := (acc.shared ++ facts.shared).eraseDups, resolve := acc.resolve || facts.resolve }
  let .expr e := n | below
  if ModuleInput.isSharedMeta shared e || (ModuleInput.literalImportTarget location.path e).isSome then return {}
  if ModuleInput.isImportMetaUrl e then return { resolve := !location.staticResolve }
  if (ModuleInput.absoluteRequire? e).isSome then return { shared := [.absoluteRequire] }
  match e with
  | .importCall .. =>
    let request ← ModuleInput.literalImportSpecifier e
    guard (ModuleInput.hostModule? request).isSome
    return { shared := [.hostImport request] }
  | .member { object, property := .identifier key, optional := false } =>
    if ModuleInput.isImportMeta object then
      guard (!["resolve", "require"].contains key.name)
      return { shared := [.absentKey key.name] }
    else below
  | _ => if ModuleInput.isImportMeta e then none else below

/-- What to add to a refusal to move `row`, a statement of the module at `location` made of `nodes`. -/
def pinnedHint (shared : List SharedMeta) (location : ModuleInput.Location) (nodes : Array ESTree.TopLevel)
    (row : ESTree.TopLevel) : String := Id.run do
  let node := ESTree.Node.ofModuleItem row.item
  let some facts := factsFor shared location node | ""
  let shared := ModuleLocation.sealedMeta (shared ++ facts.shared) nodes
  let location := ModuleLocation.ofModule shared location.path (location.staticResolve || facts.resolve) nodes
  unless !facts.text.isEmpty &&
      (!ModuleLocation.dependent shared node || ModuleLocation.relocatable shared location node) do return ""
  return s!". It could move if the spec's `host` section had {facts.text}. Add that only if it is true of every host \
    that runs the program"

end Debundle.Checker

end
