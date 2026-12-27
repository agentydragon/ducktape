module

public import CoreJS.Runtime.ECMAScript.Array.Prototype
public import CoreJS.Runtime.ECMAScript.Function.Prototypes
public import CoreJS.Runtime.ECMAScript.Object.Prototype
public import CoreJS.Runtime.ECMAScript.RegExp.Prototype
public import CoreJS.Runtime.HostCall.Interaction

open CoreJS
open Lean (Json)

private def strings (names : List String) : Json :=
  Json.arr (names.toArray.map Json.str)

/-- Tell the differential harness which prototype keys to check and which host calls to record. -/
public def main : IO Unit := do
  let ownStringNames (o : Obj) := strings (o.props.filterMap fun (k, _) => k.string?)
  let paths := qualifiedMembers fun owner key => s!"{owner}.{key}"
  IO.println
      (Json.mkObj
          [("prototypes",
              Json.mkObj
                [("Object.prototype", ownStringNames objectPrototype),
                  ("Function.prototype", ownStringNames functionPrototype),
                  ("Array.prototype", ownStringNames arrayPrototype),
                  ("ArrayIterator.prototype", ownStringNames arrayIteratorPrototype),
                  ("Iterator.prototype", ownStringNames iteratorPrototype),
                  ("Generator.prototype", ownStringNames generatorPrototype),
                  ("AsyncIterator.prototype", ownStringNames asyncIteratorPrototype),
                  ("AsyncGenerator.prototype", ownStringNames asyncGeneratorPrototype),
                  ("AsyncGeneratorFunction.prototype",
                    ownStringNames asyncGeneratorFunctionPrototype),
                  ("GeneratorFunction.prototype", ownStringNames generatorFunctionPrototype),
                  ("RegExp.prototype", ownStringNames regexpPrototype),
                  ("AsyncFunction.prototype", ownStringNames asyncFunctionPrototype),
                  ("String.prototype", ownStringNames (SpecRealm.materialize "%String.prototype%")),
                  ("Number.prototype", strings (SpecRealm.memberNames "%Number.prototype%")),
                  ("Boolean.prototype", strings (SpecRealm.memberNames "%Boolean.prototype%"))]),
            ("wellKnownSymbols", strings (WellKnownSymbol.all.map (·.member))),
            ("methods", strings (paths worldMethodNames)),
            ("functions", strings (hostFunctions ++ paths hostNamespaces))]).compress
