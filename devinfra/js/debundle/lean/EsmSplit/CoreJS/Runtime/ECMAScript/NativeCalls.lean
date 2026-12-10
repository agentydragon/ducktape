module

public import EsmSplit.CoreJS.World

public section

namespace CoreJS.NativeCalls

/-- Dispatch resolved native function identities to the existing CoreJS operations.
The embedding supplies the continuation for the returned request. -/
def request? (fn : String) (receiver : WVal) (args : List WVal) : Option Request :=
  match fn with
  | "%Object.create%" => some (.prim .create args)
  | "%Object.defineProperty%" => some (.prim .defineProperty args)
  | "%Object.getOwnPropertyDescriptor%" => some (.prim .getOwnPropertyDescriptor args)
  | "%Object.getPrototypeOf%" => some (.prim .getPrototypeOf args)
  | "%Object.setPrototypeOf%" => some (.prim .setPrototypeOf args)
  | "Object.prototype.hasOwnProperty" => some (.prim .hasOwnProperty [receiver, args.headD (.prim .undef)])
  -- The initial String.prototype has no own Symbol.split. The primitive still
  -- checks for an inherited hook on the modeled Object.prototype.
  | "String.prototype.split" =>
    some (.prim .stringSplit [receiver, args.headD (.prim .undef), args[1]?.getD (.prim .undef)])
  | "Function.prototype.call" => some (.call receiver (args.headD (.prim .undef)) (args.drop 1))
  | _ => none

end CoreJS.NativeCalls

end
