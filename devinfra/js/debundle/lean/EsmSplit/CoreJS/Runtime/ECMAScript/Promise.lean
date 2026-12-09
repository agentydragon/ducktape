module

public import EsmSplit.CoreJS.ObjectModel

@[expose] public section

/-! The Promise identity and prototype used by the modeled ECMAScript realm. -/

namespace CoreJS

@[match_pattern] abbrev Promise.identity : String := IntrinsicName.ofPath "Promise"

/-- The intrinsic prototype exists even without a global Promise binding.
Its methods cannot run until the Promise jobs are modeled. -/
def Promise.prototype (objectPrototype : Addr) : Obj :=
  { proto := some objectPrototype,
    props :=
      (PropertyKey.str "constructor", Property.data (.host Promise.identity) true false true) ::
        (hostMembers "Promise.prototype" ["then", "catch", "finally"] ++ [stringTag "Promise"]) }

end CoreJS

end
