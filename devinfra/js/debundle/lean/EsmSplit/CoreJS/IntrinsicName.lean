module

@[expose] public section

/-! Stable host identity names used by CoreJS dispatch and host premises. -/

namespace CoreJS.IntrinsicName

@[match_pattern] abbrev symbol : String := "intrinsic.Symbol"
@[match_pattern] abbrev symbolFor : String := "intrinsic.Symbol.for"
@[match_pattern] abbrev symbolKeyFor : String := "intrinsic.Symbol.keyFor"
@[match_pattern] abbrev array : String := "intrinsic.Array"
@[match_pattern] abbrev arrayIsArray : String := "intrinsic.Array.isArray"
@[match_pattern] abbrev regExp : String := "intrinsic.RegExp"
@[match_pattern] abbrev object : String := "intrinsic.Object"
@[match_pattern] abbrev objectFreeze : String := "intrinsic.Object.freeze"
@[match_pattern] abbrev throwTypeError : String := "%ThrowTypeError%"
@[match_pattern] abbrev math : String := "Math"

end CoreJS.IntrinsicName
