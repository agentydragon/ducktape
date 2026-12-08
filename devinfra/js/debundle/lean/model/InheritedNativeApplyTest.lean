module

import EsmSplit.CoreJS.Eval

public section

open CoreJS

private def host (observedApply : Option HostValue) : World :=
  { World.probe with
    hostRef := fun
      | .binding "Object", state => some (.identity "%Object%", state)
      | .binding "String", state => some (.identity "String", state)
      | .property "String" "fromCharCode", state => some (.identity "%String.fromCharCode%", state)
      | .property "%Object%" "assign", state => some (.identity "%Object.assign%", state)
      | .property "%Object.assign%" "apply", state
      | .property "%String.fromCharCode%" "apply", state => observedApply.map (·, state)
      | _, _ => none }

private def read (binding member : String) : Expr :=
  .get (.get (.prim (.globalRef binding) []) (.str member)) (.str "apply")

private def eval {w : World} : Expr → M w Val := evalExpr 30 ⟨[], .undef, none⟩

private def callback : Expr := .func (.mk (.fixed "callback") .normal false [] [.ret .undef])

private def initial (w : World) : State w := { initialState w 1 [] with region := 1 }

private def afterUpdate (w : World) (update : Val → M w Unit) : IO (State w) := do
  let change : M w Unit := do
    let function ← eval callback
    let prototype ← prim (callFn 30) .getPrototypeOf [function]
    update prototype
  match change (initial w) with
  | .ok _ state => pure state
  | .unknown why _ => throw (IO.userError why.message)
  | _ => throw (IO.userError "could not update Function.prototype.apply")

private def checkReads {w : World} (state : State w) (expected : String → Except UnknownReason Val) : IO Unit := do
  let reads := [("%Object.assign%", read "Object" "assign"),
    ("%String.fromCharCode%", read "String" "fromCharCode")]
  for (owner, expr) in reads do
    match expected owner, eval expr state with
    | .ok value, .ok observed _ =>
      unless value == observed do throw (IO.userError s!"unexpected value for {owner}.apply")
    | .error reason, .unknown observed _ =>
      unless reason == observed do throw (IO.userError s!"unexpected refusal for {owner}.apply: {observed.message}")
    | _, _ => throw (IO.userError s!"unexpected read outcome for {owner}.apply")

private def remove {w : World} (prototype : Val) : M w Unit :=
  discard (deleteProp prototype (.str "apply"))

def main : IO Unit := do
  let native := host (some (.identity "Function.prototype.apply"))
  checkReads (initial native) (fun _ => .ok (.host "Function.prototype.apply"))
  let changed (owner : String) : Except UnknownReason Val :=
    .error (.model s!"cannot verify {owner}.apply after Function.prototype.apply changed")
  checkReads (← afterUpdate native remove) changed
  let replaced ← afterUpdate native fun prototype => do
    setProp (callFn 30) prototype (.str "apply") (← eval callback)
  checkReads replaced changed
  let own := host (some (.identity "own apply"))
  checkReads (← afterUpdate own remove) (fun _ => .ok (.host "own apply"))
  let missing := host none
  checkReads (← afterUpdate missing remove) (fun owner => .error (.unansweredHostRef (.property owner "apply")))

end
