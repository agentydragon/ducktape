module

public import CoreJS.Modules.ModuleInput
public import ESTree.StandInSummary

@[expose] public section

/-! An unchanged graph module as one opaque unit.

A move that does not touch a module needs from it only what other modules and
the linker can observe: its imports, its export table and its top-level
bindings. The stand-in declares those bindings and hoists the module's
function declarations as opaque functions. The world interprets the whole
module body when the unit runs, and every call of its functions. The premise
that this covers the module's JavaScript behavior is stated in the operations
README's guarantee section.

The frontend supplies the summary without lowering the module body. -/

namespace CoreJS.StandIn

open ESTree.StandInSummary (HoistKind Summary)

def declKind : ESTree.VariableKind → Except String DeclKind
  | .var => pure .var
  | .let_ => pure .let_
  | .const => pure .const
  | other => throw s!"unsupported stand-in declaration kind {other.toString}"

def hoistKind : HoistKind → OpaqueHoistKind
  | .ordinary => .ordinary true
  | .async => .asyncFn
  | .generator => .generator false
  | .asyncGenerator => .generator true

/-- The set of `names`, if no name occurs twice. -/
def distinct (names : List String) : Option (Std.HashSet String) :=
  names.foldlM (init := {}) fun seen x => if seen.contains x then none else some (seen.insert x)

/-- Build the stand-in for module `name` from its frontend summary. `id` is
the unit's graph-wide identity, which is also its opaque code. -/
def ofSummary (name : String) (summary : Summary) (id : Nat) : Except String Module := do
  let imports ← summary.imports.mapM (ModuleInput.importDecl name)
  let decls ← summary.decls.mapM fun (x, kind) => return (x, ← declKind kind)
  let funs := summary.funs.map fun f => ((f.name, f.length, hoistKind f.kind) : OpaqueHoist)
  let free := summary.free
  let exports := summary.exports
  if let x :: _ := summary.writtenImports then
    throw s!"{name}: assignment to imported binding {x}"
  let imported := imports.flatMap fun i => i.names.map (·.localName)
  let declared := decls.map Prod.fst ++ funs.map (·.1)
  -- A large chunk declares tens of thousands of names, so check with sets.
  let some bindings := distinct (declared ++ imported) |
    throw s!"{name}: a stand-in binding is declared twice"
  let importSet := Std.HashSet.ofList imported
  unless (distinct free).isSome && free.all importSet.contains do
    throw s!"{name}: stand-in captures must be imported bindings"
  unless (distinct (exports.map (·.publicName))).isSome do
    throw s!"{name}: duplicate export"
  for binding in exports do
    unless bindings.contains binding.localName do
      throw s!"{name}: export {binding.publicName} names no module binding"
  return { name, imports, exports, body := [(id, .opaque id decls funs free .world)] }

end CoreJS.StandIn

end
