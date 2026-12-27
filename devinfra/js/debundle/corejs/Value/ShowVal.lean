module

public import CoreJS.Value.ObjectModel

public section

namespace CoreJS

private def showSymbol (a : Addr) : String :=
  s!"symbol@{a.region}.{a.index}"

/-- A value as text, an object or a fresh symbol by its address. -/
def showVal : Val → String
  | .undef => "undefined"
  | .null => "null"
  | .bool b => toString b
  | .bigint n => s!"bigint:{n}"
  | .num n => s!"#{n.toBits}"
  | .str x => x.quote
  | .symbol (.wellKnown sym) => sym.description
  | .symbol (.fresh a) => showSymbol a
  | .symbol (.registered key) => s!"Symbol.for({key.quote})"
  | .obj a => s!"@{a.region}.{a.index}"
  | .error kind msg => s!"error {reprStr kind} {msg}"
  | .checkerSymbol step a => s!"checker-symbol@{step}.{a.region}.{a.index}"
  | .host (.intrinsic id) => s!"intrinsic {id.handle}"
  | .host name => s!"host {name}"

end CoreJS

end
