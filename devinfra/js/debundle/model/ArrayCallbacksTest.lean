module

import CoreJS.Runtime.ECMAScript.Startup.Basic
import ModelMachineExpr

public section

open CoreJS

private def world : World := ECMAScriptStartup.world

private def invoke (array : Val) (name : String) (args : List Val) : M world Val := do
  let call := Machine.call 500
  call (← getProp call array (.str name)) array args

private def predicates : M world (List Bool) := do
  let eval := ModelTest.runValue 500 ⟨[], .undef, none⟩
  let call := Machine.call 500
  let item := Expr.var "item"
  let i := Expr.var "i"
  let source := Expr.var "source"
  let predicate := fun (body : List Stmt) =>
    eval (.func (.mk (.fixed "predicate") .method false ["item", "i", "source"] body))
  let fail ← predicate [.throw (.str "unexpected visit")]
  let empty ← eval (.arr [])
  let sparse ← eval (.arr [.num 0, .num 10, .num 20])
  discard (deleteProp sparse (.str "1"))
  -- An inherited element counts as present; the same hole without it must be skipped.
  let middle ← predicate [
    .ite (.binary .strictEq i (.num 1))
      (.ite (.binary .strictEq item (.num 10)) (.ret (.bool true)) (.throw (.str "missing inherited value")))
      (.ret (.bool false))]
  let hole ← invoke sparse "some" [middle]
  defineOwn arrayProto (.str "1") { kind := .data (.value (.num 10) none), configurable := some true }
  let inherited ← invoke sparse "some" [middle]
  discard (deleteProp (.obj arrayProto) (.str "1"))
  let receiver ← eval (.obj [])
  setProp call receiver (.str "array") sparse
  let checked ← predicate [
    .ite (.binary .strictEq (.get .this (.str "array")) source) (.block []) (.throw (.str "wrong receiver")),
    .ite (.binary .strictEq item (.get source i)) (.ret item) (.throw (.str "wrong arguments"))]
  let found ← invoke sparse "some" [checked, receiver]
  let early ← eval (.arr [.obj [], .num 0, .num 1])
  setProp call early (.str "constructor") .null
  let stopBefore := fun (limit : Nat) => predicate [
    .ite (.binary .strictEq i (.num (Float.ofNat limit))) (.throw (.str "too far")) (.ret item)]
  let anyTrue ← invoke early "some" [← stopBefore 1]
  let allTrue ← invoke early "every" [← stopBefore 2]
  let changed ← eval (.arr [.num 1, .num 0, .num 0])
  let mutate ← predicate [
    .ite (.binary .strictEq i (.num 0)) (.block [
      .expr (.assign (.member source (.str "1")) (.num 7)),
      .expr (.delete source (.str "2")),
      .expr (.assign (.member source (.str "3")) (.num 0))]) (.block []),
    .expr (.assign (.member source (.str "last")) i),
    .ret item]
  let afterMutation ← invoke changed "every" [mutate]
  let replacement ← predicate [.ret (.str "replaced")]
  setProp call sparse (.str "some") replacement
  pure [(← invoke empty "some" [fail]) == .bool false, (← invoke empty "every" [fail]) == .bool true,
    hole == .bool false, inherited == .bool true, found == .bool true,
    anyTrue == .bool true, allTrue == .bool false, afterMutation == .bool true,
    (← getProp call changed (.str "last")) == .num 1,
    (← invoke sparse "some" [fail]) == .str "replaced"]

private def scenario : M world (List Bool) := do
  let eval := ModelTest.runValue 500 ⟨[], .undef, none⟩
  let call := Machine.call 500
  let array ← eval (.arr [.num 10, .num 20, .num 30])
  discard (deleteProp array (.str "1"))
  let index ← eval (.func (.mk (.fixed "index") .method false ["item", "i"] [.ret (.var "i")]))
  let self ← eval (.func (.mk (.fixed "self") .method false [] [.ret .this]))
  let sum ← eval (.func (.mk (.fixed "sum") .method false ["acc", "item"]
    [.ret (.binary .add (.var "acc") (.var "item"))]))
  let receiver ← eval (.obj [])
  let mapped ← invoke array "map" [self, receiver]
  let filtered ← invoke array "filter" [index]
  let reduced ← invoke array "reduce" [sum, .num 2]
  let visited ← invoke array "forEach" [index]
  return [(← getProp call mapped (.str "length")) == .num 3, (← hasProp (.str "1") mapped) == .bool false,
    (← getProp call mapped (.str "2")) == receiver, (← getProp call filtered (.str "length")) == .num 1,
    (← getProp call filtered (.str "0")) == .num 30, reduced == .num 42, visited == .undef] ++ (← predicates)

private def borrowed (name : String) (abrupt : Bool) : M world String := do
  let eval := ModelTest.runValue 500 ⟨[], .undef, none⟩
  let call := Machine.call 500
  let method ← getProp call (← eval (.arr [])) (.str name)
  let index := Func.mk (.fixed "") .method false [] [.throw (.str "index")]
  let receiver ← eval (.obj [.getter (.str "0") index])
  let convert := Expr.func (.mk (.fixed "valueOf") .method false [] [
    .expr (.assign (.member .this (.str "seen")) (.bool true)),
    if abrupt then .throw .this else .ret (.num 4294967296)])
  let length ← eval (.obj [.init (.str "valueOf") convert])
  setProp call receiver (.str "length") length
  let result ← attempt (call method receiver [.null])
  unless (← getProp call length (.str "seen")) == .bool true do return "skipped conversion"
  match result with
  | .error (.error .type _) => return "TypeError"
  | .error value => return if value == length then "length" else "unexpected throw"
  | .ok _ => return "unexpected return"

def main : IO Unit := do
  let initial := initialState world 1 []
  match scenario initial with
  | .ok results _ => for result in results do IO.println (toString result)
  | .unknown reason _ => throw (IO.userError reason.message)
  | _ => throw (IO.userError "array callback traversal did not return")
  let eval := ModelTest.runValue 500 ⟨[], .undef, none⟩
  for name in ["some", "every"] do
    let fail := Expr.func (.mk (.fixed "fail") .method false ["item"] [.throw (.var "item")])
    match eval (.callMethod (.arr [.str "sentinel"]) (.str name) [fail]) initial with
    | .throw (.str "sentinel") _ => IO.println "sentinel"
    | _ => throw (IO.userError s!"{name} lost the callback exception")
  for name in ["some", "every", "map", "filter", "forEach", "reduce"] do
    for args in [[], [Expr.null], [.obj []]] do
      match eval (.callMethod (.arr []) (.str name) args) initial with
      | .throw (.error .type _) _ => IO.println "TypeError"
      | _ => throw (IO.userError s!"{name} did not throw for a non-callable callback")

    for abrupt in [true, false] do
      match borrowed name abrupt initial with
      | .ok result _ => IO.println result
      | .unknown reason _ => throw (IO.userError reason.message)
      | _ => throw (IO.userError s!"{name} failed during length conversion")

end
