module

public import EsmSplit.CoreJS.Machine.Machine
public import EsmSplit.CoreJS.Runtime.ECMAScript.Function.Apply
public import EsmSplit.CoreJS.Modules.LinkedInput
public import EsmSplit.CoreJS.Runtime.ECMAScript.Object.Assign
public import EsmSplit.ESTree.Decode
public import EsmSplit.ESTreeUnits

public section

open CoreJS Lean

private inductive Pending where
  | apply (pending : ApplyArrayLike.Pending)
  | assign (pending : ObjectAssign.Pending)

private def applyStep (rest : List Pending) (next : ApplyArrayLike.Next) : Request × List Pending :=
  (next.1, next.2.toList.map .apply ++ rest)

private def assignStep (rest : List Pending) (next : ObjectAssign.Next) : Request × List Pending :=
  (next.1, next.2.toList.map .assign ++ rest)

private def hostCallable (name : String) : Bool :=
  ["%Object.assign%", "%String.fromCharCode%"].contains name

private def codeUnit : Primitive → Option UInt16
  | .num n => some (Num.toUint32 n).toUInt16
  | _ => none

private def world : World where
  σ := List Pending
  init := []
  step := fun
    | "%String.fromCharCode%", _, args, pending =>
      match args.mapM codeUnit with
      | some units => (.ret (.str (JSString.ofUnits units)), pending)
      | none => (.unknown "fromCharCode fixture requires numeric arguments", pending)
    | name, _, _, pending => (.unknown s!"unexpected fixture host call {name}", pending)
  hostRef := fun
    | .property "String" "fromCharCode", pending => some (.identity "%String.fromCharCode%", pending)
    | .property "Object" "assign", pending => some (.identity "%Object.assign%", pending)
    | .property "%Object.assign%" "apply", pending
    | .property "%String.fromCharCode%" "apply", pending => some (.identity "Function.prototype.apply", pending)
    | _, _ => none
  talk := fun
    | .host "Function.prototype.apply" target [thisArg, arrayLike] false, pending =>
      applyStep pending (ApplyArrayLike.start hostCallable target thisArg arrayLike)
    | .host "%Object.assign%" _ args false, pending =>
      match ObjectAssign.start args with
      | some next => assignStep pending next
      | none => (.unknown "Object.assign needs a modeled target object", pending)
    | result, .apply pending :: rest => applyStep rest (ApplyArrayLike.resume pending result)
    | result, .assign pending :: rest => assignStep rest (ObjectAssign.resume pending result)
    | _, [] => (.unknown "unexpected apply fixture observation", [])

private def run (input : Json) : Except String Json := do
  let source ← ESTree.Decode.program input
  let decoded ← LinkedInput.decodeSingletonSourceNodes (← ESTreeUnits.nodes source) "fixture.mjs"
    (profile := .nodeRecording)
  match Machine.runProgram world [] 400 decoded.program with
  | .ok _ state =>
    unless state.world.state.isEmpty do throw "unfinished apply request"
    return Json.mkObj [("out", toJson state.out)]
  | .unknown reason state => return Json.mkObj [("out", toJson state.out), ("unknown", toJson reason.message)]
  | .throw _ _ => throw "unexpected throw in apply fixture"
  | .fuel => return Json.mkObj [("fuelExhausted", .bool true)]
  | .violated promise => throw s!"apply fixture violated {promise}"

def main : IO Unit := do
  let line ← (← IO.getStdin).getLine
  let result ← IO.ofExcept (Json.parse line >>= run)
  IO.println result.compress
