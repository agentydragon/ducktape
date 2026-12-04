import EsmSplit.CoreJS.ModuleInput
import EsmSplit.ESTree.Decode

/-! An unchanged graph module as one opaque unit.

A move that does not touch a module needs from it only what other modules and
the linker can observe: its imports, its export table and its top-level
bindings. The stand-in declares those bindings and hoists the module's
function declarations as opaque functions. The world interprets the whole
module body when the unit runs, and every call of its functions. The premise
that this covers the module's JavaScript behavior is stated in the operations
README's guarantee section.

The frontend's `--summarize-modules` mode supplies the summary; it never
lowers the module body. -/

namespace CoreJS.StandIn

open Lean (Json)

private def declKind : String → Except String DeclKind
  | "var" => pure .var
  | "let" => pure .let_
  | "const" => pure .const
  | other => throw s!"unsupported stand-in declaration kind {other}"

private def hoistKind : String → Except String OpaqueHoistKind
  | "ordinary" => pure (.ordinary true)
  | "async" => pure .asyncFn
  | "generator" => pure (.generator false)
  | "asyncGenerator" => pure (.generator true)
  | other => throw s!"unsupported stand-in function kind {other}"

private def pairs (j : Json) (key : String) : Except String (List (String × String)) := do
  (← j.getObjValAs? (List Json) key).mapM fun pair => do
    let #[a, b] ← pair.getArr? | throw s!"expected pairs in {key}"
    return (← a.getStr?, ← b.getStr?)

/-- The set of `names`, if no name occurs twice. -/
private def distinct (names : List String) : Option (Std.HashSet String) :=
  names.foldlM (init := {}) fun seen x => if seen.contains x then none else some (seen.insert x)

/-- Build the stand-in for module `name` from its frontend summary. `id` is
the unit's graph-wide identity, which is also its opaque code. -/
def decode (name : String) (summary : Json) (id : Nat) : Except String Module := do
  let imports ← (← summary.getObjValAs? (List Json) "imports").mapM fun j => do
    let .import_ d := (← ESTree.Decode.topLevel j).item | throw s!"{name}: expected an import declaration"
    ModuleInput.importDecl name d
  let decls ← (← pairs summary "decls").mapM fun (x, kind) => return (x, ← declKind kind)
  let funs ← (← summary.getObjValAs? (List Json) "funs").mapM fun f => do
    let x ← f.getObjValAs? String "name"
    return ((x, ← f.getObjValAs? Nat "length", ← hoistKind (← f.getObjValAs? String "kind")) : OpaqueHoist)
  let free ← summary.getObjValAs? (List String) "free"
  let exports ← pairs summary "exports"
  let written ← summary.getObjValAs? (List String) "writtenImports"
  if let x :: _ := written then
    throw s!"{name}: assignment to imported binding {x}"
  let imported := imports.flatMap fun i => i.names.map Prod.snd
  let declared := decls.map Prod.fst ++ funs.map (·.1)
  -- A large chunk declares tens of thousands of names, so check with sets.
  let some bindings := distinct (declared ++ imported) |
    throw s!"{name}: a stand-in binding is declared twice"
  let importSet := Std.HashSet.ofList imported
  unless (distinct free).isSome && free.all importSet.contains do
    throw s!"{name}: stand-in captures must be imported bindings"
  unless (distinct (exports.map Prod.fst)).isSome do
    throw s!"{name}: duplicate export"
  for (pub, loc) in exports do
    unless bindings.contains loc do
      throw s!"{name}: export {pub} names no module binding"
  return { name, imports, exports, body := [(id, .opaque id decls funs free .world)] }

end CoreJS.StandIn
