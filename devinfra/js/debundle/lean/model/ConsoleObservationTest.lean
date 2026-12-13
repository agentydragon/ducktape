module

import EsmSplit.CoreJS.ConsoleObservation

public section

open CoreJS

private def w := Console.window {}

private def log (args : List Val) : M w Val :=
  callFn 100 (.host WebName.consoleLog) (.host "console") args

private def data (v : Val) := Property.data v true true true

private def record : Obj := {proto := some objectProto, props := [("n", data (.num 1))]}

private def exercise (o : Obj) (key : String) : M w Val := do
  let x := Val.obj (← alloc o)
  let y := Val.obj (← alloc o)
  let _ ← log [x, x, y]
  let _ ← log [x, y, y]
  setProp (callFn 100) x (.str key) (.num 2)
  let _ ← log [x, y, y]
  setProp (callFn 100) x (.str key) (.num 3)
  log [.bool true, y, x]

private def check (o : Obj) (key : String) : IO Unit := do
  let .ok .undef s := exercise o key (initialState w 1 []) |
    throw (IO.userError "Window console did not complete")
  let #[[.reference 0 a one, .reference 0 _ one', .reference 1 _ other],
        [.reference 0 _ _, .reference 1 _ _, .reference 1 _ _],
        [.reference 0 _ two, .reference 1 _ _, .reference 1 _ _],
        [.scalar (.bool true), .reference 1 _ _, .reference 0 _ three]] := s.world.state.console |
    throw (IO.userError "lost event, argument order or alias")
  let some (x, liveX) := Console.live s 0 | throw (IO.userError "lost x")
  let some (y, liveY) := Console.live s 1 | throw (IO.userError "lost y")
  unless Console.retained s do throw (IO.userError "missing live slot coverage")
  let broken := {s with world := {s.world with handed := #[x]}}
  if Console.retained broken then throw (IO.userError "snapshot covered a lost live reference")
  unless x != y && a == o.array && one == [(key, .num 1)] && one' == one && other == one &&
      two == [(key, .num 2)] && three == [(key, .num 3)] &&
      Console.fields liveX == some three && Console.fields liveY == some one do
    throw (IO.userError "call-time data or live value mismatch")

private def refuseLog (run : M w Val) : IO Unit := do
  let .unknown (.model "unsupported Window console observation") s := run (initialState w 1 []) |
    throw (IO.userError "unsupported inspection was not stopped")
  unless s.world.state.console.isEmpty do throw (IO.userError "recorded partial event")

private def refuse (o : Obj) : IO Unit :=
  refuseLog do
    let a ← alloc o
    log [.bool true, .obj a]

private def rebranded : M w Val := do
  let key := Val.obj (← alloc record)
  let keys ← construct 100 (.host "%Array%") [key]
  let set ← construct 100 (.host "%WeakSet%") [keys]
  let _ ← prim (callFn 100) .setPrototypeOf [set, .obj objectProto]
  let .bool true ← weakSetHas set key | unknown "prototype change lost WeakSet membership"
  setProp (callFn 100) set (.str "n") (.num 1)
  log [.bool true, set]

def main : IO Unit := do
  check record "n"
  refuse {record with kind := .weakSet []}
  refuse {record with kind := .promise (.pending [])}
  refuse {record with kind := .generator ⟨objectProto, .undef, []⟩}
  refuseLog rebranded
  check (arrayObject [.num 1]) "0"
  refuse {record with props := [("n", .accessor (.host "getter") .undef true true)]}
  refuse {record with props := [("n", data (.obj objectProto))]}
  refuse {record with proto := none}
  refuse {record with kind := .proxy ⟨objectProto, objectProto, false⟩}
  refuse {record with props := [("n", data (.num 1)), ("n", data (.num 2))]}
  refuse {record with
    kind := .array
    proto := some arrayProto
    props := [("length", .data (.num 1) true false false)]}
  let .unknown _ _ := log [.str "%s", .num 1] (initialState w 1 []) |
    throw (IO.userError "format accepted")

end
