module

import NativeJS.RegExp

public section

open NativeJS.RegExp

private def check (condition : Bool) (message : String) : IO Unit := do
  unless condition do throw (IO.userError message)

def main : IO Unit := do
  check (modeFromFlags "" == .legacy) "legacy flags selected the wrong regular-expression mode"
  check (modeFromFlags "u" == .unicode) "u flags selected the wrong regular-expression mode"
  check (modeFromFlags "v" == .unicodeSets) "v flags selected the wrong regular-expression mode"
  check ((validate "(?=a)*" "").isOk) "legacy lookahead quantifier was rejected"
  check (!(validate "(?=a)*" "u").isOk) "Unicode lookahead quantifier was accepted"
  check (!(validate "(?=a)*" "v").isOk) "Unicode-set lookahead quantifier was accepted"
  let (names, hasModifiers) ← IO.ofExcept (validateGroups "(?<capture>a)" "u")
  check (names == ["capture"] && !hasModifiers)
    "named capture group result changed"

end
