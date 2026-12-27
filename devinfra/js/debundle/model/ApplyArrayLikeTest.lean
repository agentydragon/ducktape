module

public import CoreJS.HostContract.NodeGlobals
public import CoreJS.Machine.Basic
public import CoreJS.Runtime.ECMAScript.Function.Apply
public import CoreJS.Modules.LinkedInput
public import CoreJS.Runtime.ECMAScript.Object.Assign
public import ESTree.Decode
public import ESTree.Units

public section

open CoreJS Lean

private inductive Pending where
  | apply (pending : ApplyArrayLike.Pending)
  | assign (pending : ObjectAssign.Pending)

private def applyStep (rest : List Pending) (next : ApplyArrayLike.Next) : Request × List Pending :=
  (next.1, next.2.toList.map .apply ++ rest)

private def assignStep (rest : List Pending) (next : ObjectAssign.Next) : Request × List Pending :=
  (next.1, next.2.toList.map .assign ++ rest)

private def hostCallable (name : HostIdentity) : Bool :=
  [(HostIdentity.intrinsic .«%Object.assign%»), (HostIdentity.intrinsic .«%String.fromCharCode%»)].contains name

private def codeUnit : Primitive → Option UInt16
  | .num n => some (Num.toUint32 n).toUInt16
  | _ => none

private def world : World where
  σ := List Pending
  init := []
  step := fun
    | (.intrinsic .«%String.fromCharCode%»), _, args, pending =>
      match args.mapM codeUnit with
      | some units => (.ret (.str (JSString.ofUnits units)), pending)
      | none => (.unknown "fromCharCode fixture requires numeric arguments", pending)
    | name, _, _, pending => (.unknown s!"unexpected fixture host call {name}", pending)
  talk := fun
    | .host (.intrinsic .«%Function.prototype.apply%») target [thisArg, arrayLike] false, pending =>
      applyStep pending (ApplyArrayLike.start hostCallable target thisArg arrayLike)
    | .host (.intrinsic .«%Object.assign%») _ args false, pending =>
      match ObjectAssign.start args with
      | some next => assignStep pending next
      | none => (.unknown "Object.assign needs a modeled target object", pending)
    | result, .apply pending :: rest => applyStep rest (ApplyArrayLike.resume pending result)
    | result, .assign pending :: rest => assignStep rest (ObjectAssign.resume pending result)
    | _, [] => (.unknown "unexpected apply fixture observation", [])

private def run (input : Json) : Except String Json := do
  let source ← ESTree.Decode.program input
  let decoded ← LinkedInput.decodeSingletonSourceNodes (← ESTree.Units.nodes source) "fixture.mjs"
    (profile := .openWorldReferences)
  match Machine.runProgram (NodeGlobals.extend world) [] 400 decoded.program with
  | .ok _ state =>
    unless state.world.state.base.1.isEmpty do throw "unfinished apply request"
    return Json.mkObj [("out", toJson state.out)]
  | .unknown reason state => return Json.mkObj [("out", toJson state.out), ("unknown", toJson reason.message)]
  | .throw _ _ => throw "unexpected throw in apply fixture"
  | .fuel => return Json.mkObj [("fuelExhausted", .bool true)]
  | .violated promise => throw s!"apply fixture violated {promise}"

def main : IO Unit := do
  let line ← (← IO.getStdin).getLine
  let result ← IO.ofExcept (Json.parse line >>= run)
  IO.println result.compress
