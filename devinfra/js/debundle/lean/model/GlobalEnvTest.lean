module

import EsmSplit.CoreJS.Eval
import EsmSplit.CoreJS.Runtime.Web.Window.Bindings

public section

open CoreJS

private def global : GlobalEnv :=
  ⟨[("lexical", ⟨1, 0⟩), ("tdz", ⟨1, 1⟩), ("constant", ⟨1, 2⟩)], globalObject, .obj globalObject⟩

private def env : Env :=
  ⟨[], .undef, none⟩

private def call : Call World.probe :=
  callFn 30

private def showVal : Val → String
  | .str s => toString s
  | .bool true => "true"
  | .bool false => "false"
  | .undef => "undefined"
  | .obj a => if a == globalObject then "global" else "object"
  | .error .reference _ => "ReferenceError"
  | .error .type _ => "TypeError"
  | _ => "other"

private def outcome (m : M World.probe Val) : M World.probe String := do
  match ← attempt m with
  | .ok v =>
    pure (showVal v)
  | .error e =>
    pure (showVal e)

private def read (name : Name) : M World.probe Val :=
  (Startup.Bindings.complete global).read call env name

private def write (name : Name) (v : Val) : M World.probe Val := do
  let ref ← resolveGlobal env global name
  writeGlobal call name ref v
  pure v

private def scenario : M World.probe (List String) := do
  let _ ← newCell ⟨some (.str "declarative"), true⟩
  let _ ← newCell ⟨none, true⟩
  let _ ← newCell ⟨some (.str "fixed"), false⟩
  createData globalObject (.str "lexical") (.str "property")
  createData globalObject (.str "mutable") (.str "before")
  createData globalObject (.str "presentUndefined") .undef
  createData globalObject (.str "trace") (.str "")
  let trace := Expr.get .this (.str "trace")
  let append (marker : JSString) := Expr.assign (.member .this (.str "trace")) (.binary .add trace (.str marker))
  let getterObj : Obj :=
    { proto := some functionProto, props := [],
      code :=
        some (.closure (.mk (.fixed "get") .method false [] [.ret (append "G")]) ⟨[], .undef, none⟩ []) }
  let getter ← alloc getterObj
  defineOwn globalObject (.str "accessor") { get := some (.obj getter), configurable := some true }
  let a ← outcome (read "lexical")
  let b ← outcome (getProp call (.obj globalObject) (.str "lexical"))
  let c ← outcome (write "mutable" (.str "after"))
  let d ← outcome (getProp call (.obj globalObject) (.str "mutable"))
  let ref ← resolveGlobal env global "accessor"
  -- Resolving a reference must not run the getter. Mark the gap between the two reads.
  let before ← outcome (read "trace")
  let first ← outcome (readGlobal call "accessor" ref)
  let _ ← evalExpr 10 ⟨[], .obj globalObject, none⟩ (append "T")
  let tag ← outcome (typeofGlobal call "accessor" (← resolveGlobal env global "accessor"))
  let after ← outcome (read "trace")
  let e := String.intercalate "|" [before, first, tag, after]
  let f ← outcome (typeofGlobal call "missing" (← resolveGlobal env global "missing"))
  let g ← outcome (typeofGlobal call "tdz" (← resolveGlobal env global "tdz"))
  let h ← outcome (write "constant" (.str "new"))
  let i ← outcome (read "missing")
  let present ← outcome (read "presentUndefined")
  let j ←
    outcome (typeofGlobal call "presentUndefined" (← resolveGlobal env global "presentUndefined"))
  let del ← deleteGlobal "mutable" (← resolveGlobal env global "mutable")
  let k ← outcome (read "mutable")
  let stale ← resolveGlobal env global "accessor"
  let _ ← deleteGlobal "accessor" stale
  let l ← outcome (writeGlobal call "accessor" stale (.str "late") *> pure .undef)
  let original ← evalExpr 10 env (.obj [])
  createData globalObject (.str "service") original
  let saved ← read "service"
  let replace ← makeFunc env (.mk (.fixed "replace") .normal false []
    [.ret (.assign (.member .this (.str "service")) (.obj []))])
  let replacement ← call replace (.obj globalObject) []
  let fresh ← read "service"
  -- A setter can replace the binding even though the assignment throws.
  let setter ← makeFunc env (.mk (.fixed "set") .method false ["value"]
    [.expr (.assign (.member .this (.str "service")) (.var "value")), .throw (.str "changed")])
  defineOwn globalObject (.str "install") { set := some setter, configurable := some true }
  let next ← evalExpr 10 env (.obj [])
  let completion ← attempt (write "install" next)
  let after ← read "service"
  -- Assignment shadows an inherited property on the global object. Deleting
  -- the shadow must expose the prototype's current value.
  let parent ← alloc { proto := none, props := [] }
  createData parent (.str "inherited") (.str "parent")
  writeObj globalObject fun o => { o with proto := some parent }
  let inherited ← read "inherited"
  let _ ← write "inherited" (.str "own")
  let untouched ← getProp call (.obj parent) (.str "inherited")
  setProp call (.obj parent) (.str "inherited") (.str "changed")
  let shadow ← read "inherited"
  let _ ← deleteGlobal "inherited" (← resolveGlobal env global "inherited")
  let revealed ← read "inherited"
  pure [a, b, c, d, e, f, g, h, i, present, j, toString del, k, l,
    toString (saved == original), toString (saved == fresh), toString (fresh == replacement),
    showVal inherited, showVal untouched, showVal shadow, showVal revealed,
    (match completion with | .error v => showVal v | .ok _ => "returned"),
    toString (fresh == after), toString (after == next)]

def main : IO Unit := do
  let s := { initialState World.probe 1 [] with region := 1 }
  let .unknown (.unansweredHostRef (.binding "missing")) _ :=
      (Startup.Bindings.ambient []).read call env "missing" s
    | throw (IO.userError "a missing host answer must not become a ReferenceError")
  match scenario s with
  | .ok values _ =>
    IO.println (String.intercalate "\n" values)
  | .throw _ _ =>
    throw (IO.userError "scenario unexpectedly threw")
  | .unknown why _ =>
    throw (IO.userError why.message)
  | .fuel =>
    throw (IO.userError "scenario exhausted fuel")
  | .violated promise =>
    throw (IO.userError s!"scenario violated {promise}")

end
