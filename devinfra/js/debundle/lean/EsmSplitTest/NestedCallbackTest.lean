module

import EsmSplit.CoreJS.Modules.LinkWorld
import EsmSplit.CoreJS.NestedCallback
import EsmSplit.CoreJS.Equivalence.SyntaxMatch

public section

open CoreJS CoreJS.LinkedBehavior CoreJS.NestedCallback

/-- Use the actual object code, capture and save result at the linked cut.
No post-call canonical lookup is supplied to the proof. -/
private def certify {propagate : Bool} {s t : State (host propagate)} {a : Addr}
    (b result : Addr) (id : Nat) (early : Bool)
    (ran : Machine.call 29 (.host "save") .undef [.obj a] s = .ok .undef t) : IO Unit := do
  match atReader : s.objAt a, atWrapper : t.objAt b with
  | some o, some p =>
    match ordinary : o.proxy, plain : p.proxy, code : o.code, body : p.code with
    | none, none, some (.closure f closed []), some (.closure g _env []) =>
      let some ⟨read⟩ := SyntaxMatch.funcEq f RetainedCallback.reader | throw (IO.userError "wrong reader code")
      let some ⟨outer⟩ := SyntaxMatch.funcEq g wrapper | throw (IO.userError "wrong wrapper code")
      if opaqueCall : worldFunction "recall" = none then
        match capture : closed.vars.lookup "value" with
        | some cell =>
          match binding : (atRegistration t result id).cellAt cell with
          | some ⟨none, true⟩ =>
            have _nested := registration (n := 10) (value := none) opaqueCall atReader ordinary
              (read ▸ code) capture ran atWrapper plain (outer ▸ body) binding
            unless early do throw (IO.userError "missed value initialization")
          | some ⟨some (.bool false), true⟩ =>
            have _nested := registration (n := 10) (value := some false) opaqueCall atReader ordinary
              (read ▸ code) capture ran atWrapper plain (outer ▸ body) binding
            if early then throw (IO.userError "value initialized too soon")
          | _ => throw (IO.userError "unexpected captured cell")
        | none => throw (IO.userError "missing capture")
      else throw (IO.userError "recall is a primitive call")
    | _, _, _, _ => throw (IO.userError "expected two ordinary closures")
  | _, _ => throw (IO.userError "missing callback object")

private def check (early propagate : Bool) : IO Unit := do
  let value := CallbackInitialization.declaration
  let p := Program.single ([.funDecl RetainedCallback.reader, .funDecl wrapper] ++
    (if early then [] else [value]) ++ [
      .decl .const "saved" (.call (.host "save") [.var "read"]),
      .decl .const "result" (.call (.host "register") [.var "outer"])] ++
    (if early then [value] else []))
  let w := host propagate
  let linked := (← IO.ofExcept (checkLink p)).forWorld w []
  let [(_, env)] := linked.linked | throw (IO.userError "expected one linked module")
  let units := unitsOf linked.linked
  let count := if early then 2 else 3
  let (id, .decl .const x (.call (.host "save") [.var "read"]), scope) ::
      (next, .decl .const "result" (.call (.host "register") [.var "outer"]), _) :: _ := units.drop count
    | throw (IO.userError "expected adjacent save and registration")
  let .ok () before := Machine.runUnits 64 (units.take count) linked.ready
    | throw (IO.userError "did not reach save")
  let s := { before with region := id + 1 }
  let .ok (.obj a) _ := readVar scope "read" s | throw (IO.userError "missing reader")
  let .ok (.obj b) _ := readVar env "outer" s | throw (IO.userError "missing wrapper")
  let some target := env.vars.lookup x | throw (IO.userError "missing save result")
  let some result := env.vars.lookup "result" | throw (IO.userError "missing registration result")
  let some cell := env.vars.lookup "value" | throw (IO.userError "missing value")
  match ran : Machine.call 29 (.host "save") .undef [.obj a] s with
  | .ok .undef _t => certify b target next early ran
  | _ => throw (IO.userError "save failed")
  let linkedValue (u : State w) (name : Name) : Option Val := do
    let addr ← env.vars.lookup name
    (← u.cellAt addr).value
  let final ← match Machine.runProgram w [] 64 p with
    | .ok () u =>
      unless !(early && propagate) && linkedValue u "result" == some (.bool false) &&
          linkedValue u "value" == some (.bool false) do
        throw (IO.userError "wrong wrapper reply or suffix")
      pure u
    | .throw (.error .reference message) u =>
      unless early && propagate && message == CallbackInitialization.message &&
          u.cellAt result == some ⟨none, false⟩ && u.cellAt cell == some ⟨none, true⟩ do
        throw (IO.userError "wrong nested error or resumed initializer")
      pure u
    | _ => throw (IO.userError "unexpected nested outcome")
  unless a != b && final.world.handed == #[a, b] && (show Option Nat from final.world.state) == some 0 &&
      linkedValue final "saved" == some .undef do
    throw (IO.userError "lost the original reader or changed the canonical slots")

def main : IO Unit := do
  check false false
  check true false
  check true true

end
