import EsmSplit.CoreJS.HostPremise

open CoreJS

private def require (ok : Bool) (why : String) : IO Unit :=
  unless ok do
    throw (IO.userError why)

private def refuses (r : Except String HostAssumptions) (needle : String) (why : String) : IO Unit :=
  match r with
  | .ok _ => throw (IO.userError s!"{why}: accepted")
  | .error msg => require ((msg.splitOn needle).length > 1) s!"{why}: {msg}"

def main : IO Unit := do
  let profile := HostPremiseProfile.standardGlobals
  let some base := (({} : HostAssumptions).withProfile profile).toOption | throw (IO.userError "profile refused")
  require (base.premises.map (·.2) == ["profile:standard-globals", "profile:standard-globals"])
    "profile premises carry their source"
  require (base.list.map (·.id) == ["unreplaced-Math", "unreplaced-Symbol"]) "standard-globals premises"
  refuses (base.withProfile profile) "--host-profile is given twice" "second profile"
  refuses (base.add (.intrinsic .standardMathPI) "flag") "is given twice" "duplicate premise"
  -- `Math.PI` reads the binding `Math` as `window.Math`; `unreplaced-Math` as the unreplaced `Math`.
  refuses (base.add (.intrinsic .mathPI) "flag") "contradicts `unreplaced-Math`" "contradicting premises"
  let some explicit := (({} : HostAssumptions).add (.intrinsic .standardMathPI) "flag").toOption
    | throw (IO.userError "explicit premise refused")
  require (explicit.profile.isNone && explicit.list.map (·.id) == ["unreplaced-Math"]) "explicit premise without profile"
  require ((HostPremise.ofId "Math.E").toOption.isNone) "unknown premise"
  -- An implied fact of `standard-globals` is not a promise a run names.
  require ((HostPremise.ofId "unreplaced-Symbol").toOption.isNone) "unreplaced-Symbol is not in the catalog"
  require ((HostPremiseProfile.ofName "node").toOption.isNone) "unknown profile"
  -- `Math.min` read through the unreplaced `Math` is the method's identity.
  let d := StableIntrinsic.standardMathPI
  require (d.evalValue? (d.memberExpr "min")).isSome "a Math method read is pure under unreplaced-Math"
  require (d.evalValue? (d.memberExpr "tau")).isNone "a non-method Math key is not"
  -- `Symbol.for` of a string literal through the unreplaced `Symbol` is the registered symbol, without effects.
  let symbol := StableIntrinsic.unreplacedSymbol
  require (symbol.evalValue? (symbol.registryExpr "react.element")).isSome
    "Symbol.for of a string literal is pure under unreplaced-Symbol"
  require (d.evalValue? (symbol.registryExpr "react.element")).isNone "unreplaced-Math premises no Symbol.for"
  -- A key that is not a string literal may need user code to convert.
  require (symbol.evalValue? (.callMethod (.prim (.globalRef "Symbol") []) (.str "for") [.var "key"])).isNone
    "Symbol.for of a variable key is not pure"
