module

import EsmSplit.CoreJS.InterleavedCallbacks
import EsmSplit.CoreJS.Modules.LinkWorld
import EsmSplit.CoreJS.Equivalence.SyntaxMatch

public section

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink CoreJS.InterleavedCallbacks

private structure Log where
  saved : List Nat
  reports : List Bool

private def call (k : Nat) := Request.call (.handle k) (.prim .undef) []

/-- The host reuses its first saved slot after the second writer, unless
it propagates an exception or the probe ends at the second delivery. -/
private def host (cut propagate : Bool) : World where
  σ := Log
  init := ⟨[], []⟩
  step := fun _ _ _ st => (.unknown "unexpected primitive call", st)
  talk := fun
    | .host "save" _ [.handle k] false, st => (.done (.prim .undef), { st with saved := st.saved ++ [k] })
    | .host "register" _ [.handle k] false, st => (call k, st)
    | .value (.prim (.str "written")), ⟨[a, b], []⟩ => (call b, ⟨[a, b], [false]⟩)
    | .value (.prim (.str "written")), ⟨[a, b], [false]⟩ =>
      (if cut then .done (.prim (.str "written")) else call a, ⟨[a, b], [false, false]⟩)
    | .threw e, ⟨[a, b], [false]⟩ =>
      (if propagate then .throw e else if cut then .done e else call a, ⟨[a, b], [false, true]⟩)
    | .value v, ⟨saved, [false, raised]⟩ => (.done v, ⟨saved, [false, raised, false]⟩)
    | _, st => (.unknown "unexpected callback step", st)

private def saved? {w : World} (s : State w) (cell : Addr) (f : Writer) : Option (PLift (Saved s cell f)) := do
  match found : s.objAt f.addr with
  | some o =>
    match ordinary : o.proxy, code : o.code with
    | none, some (.closure fn closed []) =>
      let some ⟨same⟩ := SyntaxMatch.funcEq fn (writer f.name f.bit f.raised) | none
      if canonical : s.world.handed.findIdx? (· == f.addr) = some f.slot then
        if capture : closed.vars.lookup "live" = some cell then
          return ⟨⟨o, closed, ⟨canonical, found⟩, ordinary, same ▸ code, capture⟩⟩
        else none
      else none
    | _, _ => none
  | none => none

private def check (cut raised propagate swapped : Bool) : IO Unit := do
  let setup : List Stmt := [
    .decl .let_ "live" (.bool false),
    .funDecl (writer "first" true false), .funDecl (writer "second" false raised),
    .decl .const "alias" (.var "first"),
    .decl .const "a" (.call (.host "save") [.var "first"]),
    .decl .const "b" (.call (.host "save") [.var (if swapped then "alias" else "second")])]
  let p := Program.single (setup ++ [
    .decl .const "result" (.call (.host "register") [.var "alias"]),
    .decl .const "after" (.var "live")])
  let w := host cut propagate
  let linked := (← IO.ofExcept (checkLink p)).forWorld w []
  let [(_, env)] := linked.linked | throw (IO.userError "missing module")
  let units := unitsOf linked.linked
  let [(id, .decl .const "result" (.call (.host "register") [.var "alias"]), scope), _] := units.drop setup.length
    | throw (IO.userError "expected registration and suffix after two saves")
  let .ok () before := Machine.runUnits 64 (units.take setup.length) linked.ready
    | throw (IO.userError "registration was not reached")
  let s := { before with region := id + 1 }
  let .ok (.obj first) _ := readVar scope "alias" s | throw (IO.userError "missing registration alias")
  let value (u : State w) (name : Name) : Option Val := do
    let addr ← env.vars.lookup name
    (← u.cellAt addr).value
  let some (.obj second) := value s "second" | throw (IO.userError "missing second writer")
  let some cell := env.vars.lookup "live" | throw (IO.userError "missing shared cell")
  let some result := env.vars.lookup "result" | throw (IO.userError "missing result cell")
  let some after := env.vars.lookup "after" | throw (IO.userError "missing suffix cell")
  let ⟨i, j, saved⟩ ← (show IO (Σ i j : Nat, PLift (s.world.state = (⟨[i, j], []⟩ : Log))) from do
    match h : s.world.state with
    | ⟨[i, j], []⟩ => pure ⟨i, j, ⟨h⟩⟩
    | _ => throw (IO.userError "missing saved pair"))
  let a : Writer := ⟨i, first, "first", true, false⟩
  let b : Writer := ⟨j, if swapped then first else second, if swapped then "first" else "second",
    swapped, !swapped && raised⟩
  let some ⟨left⟩ := saved? s cell a | throw (IO.userError "wrong first closure")
  let some ⟨right⟩ := saved? s cell b | throw (IO.userError "wrong second closure")
  if (saved? s cell { b with bit := !b.bit }).isSome then
    throw (IO.userError "accepted a writer with the same reply but a different write")
  match live : s.cellAt cell with
  | some ⟨some (.bool false), true⟩ =>
    have asked : Requests w a b (.host "register" (.prim .undef) [.handle i] false) s.world.state [a, b] := by
      rw [saved.down]
      exact .call (.inl rfl) rfl (.call (.inr rfl) rfl .stop)
    if route : hostFallback s "register" first then
      have _history := call_residual (a := a) (b := b) route left right live asked 0
      pure ()
    else throw (IO.userError "registration bypassed the host")
  | _ => throw (IO.userError "writer cell is not live")
  unless first != second && value s "first" == some (.obj first) && (i == j) == swapped do
    throw (IO.userError "alias or canonical slot changed")
  let abrupt := b.raised && propagate
  let last := if cut || abrupt then swapped else true
  let t ← match Machine.runProgram w [] 64 p with
    | .throw (.str "written") t =>
      unless abrupt && t.cellAt result == some ⟨none, false⟩ && t.cellAt after == some ⟨none, false⟩ do
        throw (IO.userError "propagation resumed the initializer or suffix")
      pure t
    | .ok () t =>
      unless !abrupt && value t "result" == some (.str "written") &&
          value t "after" == some (.bool last) do
        throw (IO.userError "wrong completion or suffix observation")
      pure t
    | _ => throw (IO.userError "unexpected registration outcome")
  let log : Log := t.world.state
  let expected := if cut || abrupt then [false, b.raised] else [false, b.raised, false]
  unless log.saved == [i, j] && log.reports == expected && t.world.handed.size == (if swapped then 1 else 2) &&
      t.world.handed[i]? == some first && t.world.handed[j]? == some b.addr &&
      value t "live" == some (.bool last) do
    throw (IO.userError "lost the delivery history, identity or shared write")

def main : IO Unit := do
  for cut in [false, true] do
    check cut false false false
    check cut true false false
    check cut true true false
    -- Same final reply and cell as the normal run. Only the middle write differs.
    check cut false false true

end
