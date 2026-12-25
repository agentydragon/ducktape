module

public import EsmSplit.CoreJS.Runtime.ECMAScript.Object.Prototype
public import EsmSplit.CoreJS.World

public section

namespace CoreJS.NativeCalls

inductive Operation where
  | create | defineProperties | defineProperty | getOwnPropertyDescriptor | getPrototypeOf | setPrototypeOf
  | hasOwnProperty | stringSplit | call

def operation? : String → Option Operation
  | IntrinsicName.objectCreate => some .create
  | Object.definePropertiesHandle => some .defineProperties
  | IntrinsicName.objectDefineProperty => some .defineProperty
  | IntrinsicName.objectGetOwnPropertyDescriptor => some .getOwnPropertyDescriptor
  | IntrinsicName.objectGetPrototypeOf => some .getPrototypeOf
  | IntrinsicName.objectSetPrototypeOf => some .setPrototypeOf
  | IntrinsicName.objectHasOwnProperty => some .hasOwnProperty
  | IntrinsicName.stringSplit => some .stringSplit
  | IntrinsicName.functionCall => some .call
  | _ => none

/-- Dispatch resolved native function identities to existing CoreJS operations. -/
def request? (fn : String) (receiver : WVal) (args : List WVal) : Option Request := do
  match ← operation? fn with
  | .create => some (.prim .create args)
  -- A saved heap method must collect descriptors with the evaluator's
  -- reentrant call operation, just like the direct intrinsic.
  | .defineProperties => some (.prim .defineProperties args)
  | .defineProperty => some (.prim .defineProperty args)
  | .getOwnPropertyDescriptor => some (.prim .getOwnPropertyDescriptor args)
  | .getPrototypeOf => some (.prim .getPrototypeOf args)
  | .setPrototypeOf => some (.prim .setPrototypeOf args)
  | .hasOwnProperty => some (.prim .hasOwnProperty [receiver, args.headD (.prim .undef)])
  | .stringSplit => some (.prim .stringSplit [receiver, args.headD (.prim .undef), args[1]?.getD (.prim .undef)])
  | .call => some (.call receiver (args.headD (.prim .undef)) (args.drop 1))

end CoreJS.NativeCalls

end
