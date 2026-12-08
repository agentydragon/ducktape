module

@[expose] public section

/-! Stable host identity names used by CoreJS dispatch and host premises. -/

namespace CoreJS.IntrinsicName

/-- ECMA-262 intrinsic notation encloses the whole path, e.g. `%Object.assign%`.
Global binding names and keys in property observations have no delimiters. -/
def ofPath (path : String) : String := "%" ++ path ++ "%"

@[match_pattern] abbrev symbol : String := "%Symbol%"
@[match_pattern] abbrev symbolFor : String := "%Symbol.for%"
@[match_pattern] abbrev symbolKeyFor : String := "%Symbol.keyFor%"
@[match_pattern] abbrev array : String := "%Array%"
@[match_pattern] abbrev arrayIsArray : String := "%Array.isArray%"
@[match_pattern] abbrev regExp : String := "%RegExp%"
@[match_pattern] abbrev object : String := "%Object%"
@[match_pattern] abbrev objectGetOwnPropertyDescriptors : String := "%Object.getOwnPropertyDescriptors%"
@[match_pattern] abbrev objectFreeze : String := "%Object.freeze%"
@[match_pattern] abbrev throwTypeError : String := "%ThrowTypeError%"
@[match_pattern] abbrev math : String := "Math"

end CoreJS.IntrinsicName
