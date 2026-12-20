module

public import Operations.Graph
public import Operations.NormalExport
public import NativeJs.Input

@[expose] public section

namespace EsmSplit.Approaches.Operations.RegistrationFixture

open CoreJS CoreJS.LinkedBehavior

abbrev host (fail : Bool) : World where
  σ := List String
  init := []
  step := fun _ _ _ s => (.unknown "unexpected primitive", s)
  hostRef := fun
    | .binding "register", s => some (.identity "register", s)
    | _, _ => none
  talk := fun
    | .host "register" (.prim .undef) [.handle k] false, s =>
      (.call (.handle k) (.prim .undef) [.prim (.bool true)], s ++ ["register"])
    | .value (.prim (.bool true)), s =>
      if fail then (.throw (.prim (.str "failed")), s ++ ["throw"])
      else (.done (.prim (.bool true)), s ++ ["return"])
    | .threw _, s => (.done (.prim (.bool false)), s ++ ["callback threw"])
    | _, s => (.unknown "unexpected reply", s)

-- Preserve decoder-assigned unit identities when exchanging the two declarations.
def splitWriter (source : String) : IO Program := do
  let parsed ← IO.ofExcept (NativeJs.resolveSource source)
  let file ← IO.ofExcept (GraphModule.fromAST "main.mjs" parsed.program (some parsed.writtenImports.toList))
  let input ← IO.ofExcept (({} : GraphInput).push file)
  let graph ← IO.ofExcept (GraphState.init [] file.name input)
  let move : MoveOperation := ⟨file.name, "writer.mjs", [0, 1], .declared []⟩
  let split ← IO.ofExcept ((graph.apply (.batch [move] [(file.name, ["writer.mjs"])]) []).mapError (·.reason))
  return split.layout.installed

def exampleSplit (decl rhs : String) : IO Program :=
  splitWriter (
    "export let live = false; export function write(next) { live = next; return live; } " ++
    "function reader(next) { return write(" ++ rhs ++ "); } " ++
    "const saved = register; " ++ decl ++ " export const result = saved(reader); " ++
    "export const seen = live; export {live as alias};")

def exchange (decl rhs : String) : IO (Program × Program) := do
  let p ← exampleSplit decl rhs
  let some m := p.modules.find? (·.name == p.entry) | throw (IO.userError "missing callback module")
  let [reader, saved, pivot, call, seen] := m.body | throw (IO.userError "unexpected decoder units")
  let exchanged := { m with body := [reader, saved, call, pivot, seen] }
  return (p, { p with modules := p.modules.map fun part => if part.name == m.name then exchanged else part })

def observe (p : Program) (fail : Bool) : IO Unit := do
  let some names := exports (host fail) p | throw (IO.userError "link failed")
  let some live := names.lookup "live" | throw (IO.userError "missing live")
  let some result := names.lookup "result" | throw (IO.userError "missing result")
  let some seen := names.lookup "seen" | throw (IO.userError "missing seen")
  let final ← match Machine.runProgram (host fail) [] 100 p with
    | .ok () t => do
      unless !fail && t.world.state == ["register", "return"] &&
          NormalExport.value t result == some (.bool true) && NormalExport.value t seen == some (.bool true) do
        throw (IO.userError "normal registration did not resume its suffix")
      pure t
    | .throw (.str "failed") t => do
      unless fail && t.world.state == ["register", "throw"] &&
          t.cellAt result == some ⟨none, false⟩ && t.cellAt seen == some ⟨none, false⟩ do
        throw (IO.userError "abrupt registration ran its suffix")
      pure t
    | _ => throw (IO.userError "registration did not reach a supported reply")
  unless NormalExport.value final live == some (.bool true) do
    throw (IO.userError "lost the callback write")
  match fromW (.handle 0) final with
  | .ok (.obj address) resolved =>
    match Machine.call 100 (.obj address) .undef [.bool false] resolved with
    | .ok (.bool false) t =>
      unless NormalExport.value t live == some (.bool false) do
        throw (IO.userError "the retained callback did not write live again")
      unless t.cellAt seen == final.cellAt seen && t.cellAt result == final.cellAt result &&
          t.world.state == final.world.state && t.world.handed[0]? == some address do
        throw (IO.userError "retained write changed the snapshot, result, history or handle")
    | _ => throw (IO.userError "retained call failed")
  | _ => throw (IO.userError "callback not retained")

theorem admitted (w : World) : HostPromise.Worlds [] w := by simp [HostPromise.Worlds]

end EsmSplit.Approaches.Operations.RegistrationFixture

end
