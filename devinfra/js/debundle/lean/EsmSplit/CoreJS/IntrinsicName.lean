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
@[match_pattern] abbrev arrayPrototypeSlice : String := "%Array.prototype.slice%"
@[match_pattern] abbrev arrayPrototypeJoin : String := "%Array.prototype.join%"
@[match_pattern] abbrev arrayPrototypeReverse : String := "%Array.prototype.reverse%"
@[match_pattern] abbrev stringPrototypeSubstring : String := "%String.prototype.substring%"
@[match_pattern] abbrev finalizationRegistry : String := "%FinalizationRegistry%"
@[match_pattern] abbrev regExp : String := "%RegExp%"
@[match_pattern] abbrev function : String := "%Function%"
@[match_pattern] abbrev functionPrototypeToString : String := "%Function.prototype.toString%"
@[match_pattern] abbrev object : String := "%Object%"
@[match_pattern] abbrev throwTypeError : String := "%ThrowTypeError%"
@[match_pattern] abbrev math : String := "%Math%"
@[match_pattern] abbrev reflect : String := "%Reflect%"
@[match_pattern] abbrev reflectOwnKeys : String := "%Reflect.ownKeys%"

-- These modeled identities retain the runtime's stable handle encoding.
-- A visible binding or property key is a separate name.
@[match_pattern] abbrev arrayPrototypeSort : String := "Array.prototype.sort"
@[match_pattern] abbrev setPrototypeForEach : String := "Set.prototype.forEach"
@[match_pattern] abbrev numberPrototypeToString : String := "Number.prototype.toString"
@[match_pattern] abbrev dateNow : String := "Date.now"
@[match_pattern] abbrev stringFromCharCode : String := "%String.fromCharCode%"
@[match_pattern] abbrev mathRandom : String := "%Math.random%"
@[match_pattern] abbrev encodeURIComponent : String := "encodeURIComponent"
@[match_pattern] abbrev stringPrototypeLocaleUpperCase : String := "String.prototype.toLocaleUpperCase"
@[match_pattern] abbrev arrayPrototypeIncludes : String := "Array.prototype.includes"
@[match_pattern] abbrev arrayPrototypeConcat : String := "Array.prototype.concat"
@[match_pattern] abbrev arrayPrototypePush : String := "Array.prototype.push"
@[match_pattern] abbrev arrayPrototypeFlat : String := "Array.prototype.flat"
@[match_pattern] abbrev arrayPrototypeFilter : String := "Array.prototype.filter"
@[match_pattern] abbrev arrayPrototypeMap : String := "Array.prototype.map"
@[match_pattern] abbrev arrayPrototypeReduce : String := "Array.prototype.reduce"
@[match_pattern] abbrev arrayPrototypeForEach : String := "Array.prototype.forEach"

@[match_pattern] abbrev objectCreate : String := "%Object.create%"
@[match_pattern] abbrev objectDefineProperty : String := "%Object.defineProperty%"
@[match_pattern] abbrev objectGetOwnPropertyDescriptor : String := "%Object.getOwnPropertyDescriptor%"
@[match_pattern] abbrev objectGetPrototypeOf : String := "%Object.getPrototypeOf%"
@[match_pattern] abbrev objectSetPrototypeOf : String := "%Object.setPrototypeOf%"
@[match_pattern] abbrev objectHasOwnProperty : String := "Object.prototype.hasOwnProperty"
@[match_pattern] abbrev stringSplit : String := "String.prototype.split"
@[match_pattern] abbrev functionCall : String := "Function.prototype.call"

end CoreJS.IntrinsicName

namespace CoreJS

/-- An identity in the realm, independent of a global binding or a property key.
`handle` is its encoding at the existing host-value and observation boundary.
See [ECMA-262, Well-Known Intrinsic Objects](https://tc39.es/ecma262/#sec-well-known-intrinsic-objects). -/
structure IntrinsicIdentity where
  handle : String
  deriving DecidableEq

namespace IntrinsicIdentity

/-- The conventional encoding for an intrinsic when no host-specific handle
alias applies. -/
def ofPath (path : String) : IntrinsicIdentity := ⟨IntrinsicName.ofPath path⟩

/-- Host encodings for constructors installed under these names in the startup realm. -/
def constructor (name : String) : IntrinsicIdentity :=
  match name with
  | "Boolean" | "Number" | "String" | "Date" | "Proxy" => ⟨name⟩
  | _ => ⟨"%" ++ name ++ "%"⟩

/-- Handles used to populate ordinary prototype objects. Keep this small: object
initialization is reduced throughout the proof suite. -/
def prototypeMember (owner key : String) : IntrinsicIdentity :=
  match owner with
  | "Array.prototype" =>
    match key with
    | "slice" => ⟨IntrinsicName.arrayPrototypeSlice⟩
    | "join" => ⟨IntrinsicName.arrayPrototypeJoin⟩
    | "reverse" => ⟨IntrinsicName.arrayPrototypeReverse⟩
    | _ => ⟨owner ++ "." ++ key⟩
  | "String.prototype" =>
    match key with
    | "substring" => ⟨IntrinsicName.stringPrototypeSubstring⟩
    | _ => ⟨owner ++ "." ++ key⟩
  | _ => ⟨owner ++ "." ++ key⟩

/-- Resolve the modeled intrinsic for a named member of an initial realm object.
A writable binding or member still needs a realm observation before dispatch.
Keep historical host handles at this boundary. Number.parseInt and Number.parseFloat
are aliases of their global functions. See [Number.parseInt](https://tc39.es/ecma262/#sec-number.parseint). -/
def member (owner key : String) : IntrinsicIdentity :=
  let path := owner ++ "." ++ key
  match owner with
  | "Array.prototype" | "String.prototype" => prototypeMember owner key
  | "Function.prototype" =>
    if key == "toString" then ⟨IntrinsicName.functionPrototypeToString⟩ else prototypeMember owner key
  | "Number" =>
    match key with
    | "parseFloat" | "parseInt" => ⟨key⟩
    | _ => ofPath path
  | "Set.prototype" =>
    if key == "keys" then ⟨"Set.prototype.values"⟩ else prototypeMember owner key
  | "MapIteratorPrototype" =>
    if key == "next" then ofPath path else prototypeMember owner key
  | "Map.prototype" =>
    if key == "values" then ofPath path else prototypeMember owner key
  | "Object" | "Math" | "Reflect" | "Promise" | "Array" => ofPath path
  | "Symbol" =>
    match key with
    | "for" | "keyFor" => ofPath path
    | _ => ⟨path⟩
  | "String" =>
    match key with
    | "fromCharCode" | "fromCodePoint" => ofPath path
    | _ => ⟨path⟩
  | _ => ⟨path⟩

def math : IntrinsicIdentity := ⟨IntrinsicName.math⟩
def mathMin : IntrinsicIdentity := member "Math" "min"
def symbol : IntrinsicIdentity := ⟨IntrinsicName.symbol⟩
def function : IntrinsicIdentity := ⟨IntrinsicName.function⟩
def object : IntrinsicIdentity := ⟨IntrinsicName.object⟩
def array : IntrinsicIdentity := ⟨IntrinsicName.array⟩
def regExp : IntrinsicIdentity := ⟨IntrinsicName.regExp⟩

end IntrinsicIdentity
end CoreJS
