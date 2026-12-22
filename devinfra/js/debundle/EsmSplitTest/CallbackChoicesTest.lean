module

import EsmSplit.CoreJS.Callback.CallbackChoices
import EsmSplit.CoreJS.Modules.LinkWorld

public section

open CoreJS CoreJS.LinkedBehavior CoreJS.CallbackChoices

/-- A call with an argument writes and returns or throws. The next call
reads the shared binding. Only the write target differs between slots. -/
private def writer (name target : String) (raised : Bool) : Func :=
  let finish := if raised then Stmt.throw (.str "after write") else .ret (.num 7)
  .mk (.fixed name) .normal false ["update"]
    [.ite (.var "update") (.block [.expr (.assign (.var target) (.bool true)), finish]) (.ret (.var "live"))]

private def check (raised propagate swapped : Bool) : IO Unit := do
  let p := Program.single [
    .decl .let_ "live" (.bool false), .decl .let_ "other" (.bool false),
    .funDecl (writer "first" "live" raised), .funDecl (writer "second" "other" raised),
    .decl .const "saved" (.call (.host "save") [.var "first"]),
    .decl .const "backup" (.call (.host "save") [.var "second"]),
    .decl .const "alias" (.var "first"),
    .decl .const "result" (.call (.host "register") [.var (if swapped then "second" else "alias")]),
    .decl .const "seen" (.var "live")]
  let linked ← IO.ofExcept (checkLink p)
  let [(_, env)] := linked.linked | throw (IO.userError "expected one linked module")
  let some result := env.vars.lookup "result" | throw (IO.userError "missing result cell")
  let some seen := env.vars.lookup "seen" | throw (IO.userError "missing suffix cell")
  let world := host propagate
  let value (u : State world) (name : Name) : Option Val :=
    match readVar env name u with
    | .ok v _ => some v
    | _ => none
  let t : State world ← match Machine.runProgram world [] 64 p with
    | .throw (.str "after write") t =>
      unless raised && propagate && t.cellAt result == some ⟨none, false⟩ &&
          t.cellAt seen == some ⟨none, false⟩ do
        throw (IO.userError "propagation initialized the result or ran the suffix")
      pure t
    | .ok () t =>
      let expected := if raised then Val.str "after write" else .num 7
      unless !(raised && propagate) && t.cellAt result == some ⟨some expected, false⟩ &&
          t.cellAt seen == some ⟨some (.bool (!swapped)), false⟩ do
        throw (IO.userError "lost the original reply or the shared write")
      pure t
    | _ => throw (IO.userError "unexpected registration outcome")
  let ⟨[a, b], .observed slot observed⟩ := t.world.state
    | throw (IO.userError "expected two saved slots and a second delivery")
  let some (.obj first) := value t "first" | throw (IO.userError "missing first writer")
  let some (.obj second) := value t "second" | throw (IO.userError "missing second writer")
  unless first != second && value t "alias" == some (.obj first) &&
      t.world.handed.size == 2 && t.world.handed[a]? == some first && t.world.handed[b]? == some second &&
      slot == (if swapped then b else a) do
    throw (IO.userError "registration lost the selected callback identity")
  unless observed == !swapped && value t "live" == some (.bool (!swapped)) &&
      value t "other" == some (.bool swapped) do
    throw (IO.userError "the second delivery missed the first call's write")

def main : IO Unit := do
  for swapped in [false, true] do
    check false false swapped
    check true false swapped
    check true true swapped

end
