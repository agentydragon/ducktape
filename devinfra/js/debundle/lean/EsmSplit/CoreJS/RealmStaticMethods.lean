module

public import EsmSplit.CoreJS.ECMAScriptPremises

@[expose] public section

namespace CoreJS.HostPremises

/-- Additional static methods observed in a deployment with the original data
properties. ECMA-262 makes these properties writable and configurable. The
deployment opts into their values independently of the global binding reads.
[Properties of the Object constructor](https://tc39.es/ecma262/#sec-properties-of-the-object-constructor),
[Math](https://tc39.es/ecma262/#sec-function-properties-of-the-math-object),
[String](https://tc39.es/ecma262/#sec-properties-of-the-string-constructor). -/
def nativeStaticMethods : HostPremises where
  refs := intrinsicMethods "Object" ["setPrototypeOf"] ++
    intrinsicMethods "Math" ["floor", "log", "max", "min", "random", "round"] ++
    -- The host encoding from ecmascriptBindings for the String receiver is "String".
    [(.property "String" "fromCharCode", .identity (IntrinsicIdentity.staticMethod "String" "fromCharCode").handle)]

end CoreJS.HostPremises

end
