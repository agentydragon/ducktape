module

import EsmSplit.CoreJS.Machine.Machine
import EsmSplit.CoreJS.Runtime.ECMAScript.Startup

public section

open CoreJS

private def check : IO Unit := do
  let ctor : Val := .obj (integerViewConstructor .uint8)
  let .ok (.obj view) allocated :=
      Machine.construct 100 ctor ctor [.num 1] (initialState ECMAScriptStartup.world 0 [])
    | throw (IO.userError "could not allocate Uint8Array(1)")
  let set (key : String) (value : Val) (state : State ECMAScriptStartup.world) :=
    setProp (Machine.call 100) (.obj view) (.str key) value state
  let read (key : String) (state : State ECMAScriptStartup.world) :=
    getProp (Machine.call 100) (.obj view) (.str key) state

  let .ok () written := set "0" (.num 258.9) allocated
    | throw (IO.userError "valid indexed write did not complete")
  let .ok (.num valid) _ := read "0" written
    | throw (IO.userError "valid indexed write was not observable")
  unless valid == 2 do throw (IO.userError "Uint8Array did not convert 258.9 to 2")

  let .ok () outOfBounds := set "1" (.num 9) written
    | throw (IO.userError "out-of-bounds Set did not complete")
  let .ok (.num afterSet) _ := read "0" outOfBounds
    | throw (IO.userError "could not read the element after out-of-bounds Set")
  unless afterSet == 2 do throw (IO.userError "out-of-bounds Set changed a valid element")

  let .unknown (.model "an object is converted to a primitive") objectBlocked :=
      set "1" (.obj view) outOfBounds
    | throw (IO.userError "out-of-bounds object conversion did not remain blocked")
  let .ok (.num afterBlockedObject) _ := read "0" objectBlocked
    | throw (IO.userError "could not read the element after blocked object conversion")
  unless afterBlockedObject == 2 do throw (IO.userError "blocked object conversion changed an element")
  let .throw (.error .type _) outOfBoundsSymbol :=
      set "1" (.symbol (.wellKnown .iterator)) outOfBounds
    | throw (IO.userError "out-of-bounds Symbol Set did not convert before checking bounds")
  let .ok (.num afterOutOfBoundsSymbol) _ := read "0" outOfBoundsSymbol
    | throw (IO.userError "could not read the element after out-of-bounds Symbol conversion")
  unless afterOutOfBoundsSymbol == 2 do
    throw (IO.userError "out-of-bounds Symbol conversion changed an element")
  let .throw (.error .type _) symbolError :=
      set "0" (.symbol (.wellKnown .iterator)) outOfBounds
    | throw (IO.userError "in-bounds Symbol Set did not throw TypeError")
  let .ok (.num afterSymbolError) _ := read "0" symbolError
    | throw (IO.userError "could not read the element after Symbol conversion")
  unless afterSymbolError == 2 do throw (IO.userError "throwing Symbol conversion changed an element")

  let descriptor : Desc := { value := some (.num 7) }
  let .unknown (.model "unsupported array or typed-array property definition") inBoundsDefine :=
      defineOwn view (.str "0") descriptor outOfBounds
    | throw (IO.userError "typed-array Define unexpectedly used Set semantics")
  let .ok (.num afterInBoundsDefine) _ := read "0" inBoundsDefine
    | throw (IO.userError "could not read the element after in-bounds Define refusal")
  unless afterInBoundsDefine == 2 do
    throw (IO.userError "in-bounds Define refusal changed a valid element")
  let .unknown (.model "unsupported array or typed-array property definition") outOfBoundsDefine :=
      defineOwn view (.str "1") descriptor outOfBounds
    | throw (IO.userError "typed-array out-of-bounds Define was not kept distinct")
  let .ok (.num afterOutOfBoundsDefine) _ := read "0" outOfBoundsDefine
    | throw (IO.userError "could not read the element after out-of-bounds Define refusal")
  unless afterOutOfBoundsDefine == 2 do
    throw (IO.userError "out-of-bounds Define refusal changed a valid element")

  IO.println "set-valid:2"
  IO.println "set-oob-number:completed:2"
  IO.println "set-oob-object:blocked"
  IO.println "set-oob-symbol:type-error:2"
  IO.println "set-inbounds-symbol:type-error:2"
  IO.println "define-inbounds:unsupported"
  IO.println "define-oob:unsupported"

def main : IO Unit := check

end
