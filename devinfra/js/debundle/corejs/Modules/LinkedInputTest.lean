module

import CoreJS.Modules.LinkedInput
import NativeJS.Input

public section

open CoreJS

private def require (ok : Bool) (why : String) : IO Unit :=
  unless ok do throw (IO.userError why)

def main : IO Unit := do
  let parsed ← IO.ofExcept (NativeJS.resolveSource
    "const tag = x => x; if (true) { tag`site`; } while (false) { break; } const value = 1; const read = () => tag`kept`;")
  let nodes ← IO.ofExcept (ESTree.Units.nodes parsed.program)
  let (withDecisions, sites, decisions) ← IO.ofExcept
    (LinkedInput.decodeOperationsModuleWithDecisions "entry.mjs" nodes 0 [] )
  let (ordinary, ordinarySites) ← IO.ofExcept
    (LinkedInput.decodeOperationsModule "entry.mjs" nodes 0 [])
  require (withDecisions.name == ordinary.name && withDecisions.imports == ordinary.imports &&
      withDecisions.body.map Prod.fst == ordinary.body.map Prod.fst &&
      withDecisions.exports == ordinary.exports &&
      sites.map (fun site => (site.unit, site.part)) ==
        ordinarySites.map (fun site => (site.unit, site.part)))
    "decision reporting changed the decoded module or template output"
  require (decisions.size == 5 && decisions[4]?.map Prod.fst == some 4)
    "lowering decisions lost executable source ordinals"
  require (decisions[1]?.map Prod.snd == some (.unsupportedSyntax "template sites"))
    "unsupported syntax did not retain its concrete lowering reason"
  require (decisions[2]?.map Prod.snd == some
    (.deliberatelyRetained "opaque retention selected by the lowering policy"))
    "policy retention was reported as a lowering failure"
  require (decisions[0]?.map Prod.snd == some .concrete && decisions[3]?.map Prod.snd == some .concrete &&
      decisions[4]?.map Prod.snd == some .concrete)
    s!"concrete lowering was not reported: {reprStr decisions}"
  let some (.opaque _ _ _ free _) := (withDecisions.body.find? (·.1 == 1)).map Prod.snd
    | throw (IO.userError "unsupported syntax did not retain an opaque unit")
  require (free == ["tag"]) s!"opaque fallback changed captures: {reprStr free}"
  require (sites.map (fun site => (site.unit, site.part)) == [(4, 0)])
    "opaque fallback shifted the following template site's identity"
  let refused ← IO.ofExcept (NativeJS.resolveSource "export * from \"provider.mjs\";")
  let refusalNodes ← IO.ofExcept (ESTree.Units.nodes refused.program)
  match LinkedInput.decodeOperationsModuleWithDecisions "entry.mjs" refusalNodes 0 [] with
  | .error _ => pure ()
  | .ok _ => throw (IO.userError "hard refusal was reported as a successful retention")

end
