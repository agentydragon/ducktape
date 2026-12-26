module

public import EsmSplit.CoreJS.Host.NodeGlobals
public import EsmSplit.CoreJS.Machine.Machine
public import EsmSplit.CoreJS.Runtime.ECMAScript.Function.Bind
public import EsmSplit.CoreJS.Modules.LinkedInput
public import EsmSplit.ESTree.Decode
public import EsmSplit.ESTreeUnits

public section

open CoreJS Lean

private inductive Pending where
  | bind (pending : BoundFunctions.Pending)
  | forward

private structure Page where
  functions : BoundFunctions.State := {}
  pending : List Pending := []

private def advance (page : Page) (next : BoundFunctions.Next) : Request × Page :=
  let (request, pending, functions) := next
  (request, {functions, pending := pending.toList.map .bind ++ page.pending})

private def world : World where
  σ := Page
  init := {}
  step := fun _ _ _ state => (.ret .undef, state)
  hostGetValue := fun owner key page => (BoundFunctions.read page.functions owner key).map (·, page)
  hostObject := fun name => if BoundFunctions.isIdentity name then some {identity := name} else none
  hostTypeof := fun name => if BoundFunctions.isIdentity name then some "function" else none
  talk := fun
    | .host "%Function.prototype.bind%" target args false, page =>
      advance page (BoundFunctions.start page.functions target args)
    | .host name _ args false, page =>
      match BoundFunctions.call? page.functions name args with
      | some request => (request, {page with pending := .forward :: page.pending})
      | none => (.unknown "unknown bound function identity", page)
    | .host _ _ _ true, page => (.unknown "unsupported bound function construction", page)
    | reply, page =>
      match page.pending, reply with
      | .bind pending :: rest, _ =>
        advance {page with pending := rest} (BoundFunctions.resume page.functions pending reply)
      | .forward :: rest, .value value => (.done value, {page with pending := rest})
      | .forward :: rest, .threw value => (.throw value, {page with pending := rest})
      | _, _ => (.unknown "unexpected bound function response", page)

private def run (input : Json) : Except String Json := do
  let source ← ESTree.Decode.program input
  let decoded ← LinkedInput.decodeSingletonSourceNodes (← ESTreeUnits.nodes source) "fixture.mjs"
    (profile := .openWorldReferences)
  match Machine.runProgram (NodeGlobals.extend world) [] 400 decoded.program with
  | .ok _ state =>
    unless state.world.state.1.pending.isEmpty do throw "unfinished bound function request"
    return Json.mkObj [("out", toJson state.out)]
  | .unknown reason _ => return Json.mkObj [("unknown", toJson reason.message)]
  | .throw _ _ => throw "unexpected throw in bound function fixture"
  | .fuel => throw "bound function fixture exhausted fuel"
  | .violated promise => throw s!"bound function fixture violated {promise}"

def main : IO Unit := do
  unless (BoundFunctions.call? {} "CoreJS.boundFunction.0" []).isNone &&
      (BoundFunctions.read {} "CoreJS.boundFunction.0" "name").isNone &&
      (BoundFunctions.identities {}).isEmpty &&
      !BoundFunctions.isIdentity "CoreJS.boundFunction.00" do
    throw (IO.userError "bound function lookup accepted an unallocated identity")
  let line ← (← IO.getStdin).getLine
  let result ← IO.ofExcept (Json.parse line >>= run)
  IO.println result.compress
