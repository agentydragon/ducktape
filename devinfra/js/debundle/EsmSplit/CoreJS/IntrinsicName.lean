module

@[expose] public section

/-! Names of the ECMA-262 intrinsics, used by CoreJS dispatch and host premises. An intrinsic has one name, its id in
the generated table `SpecRealm.objects`. A web platform object has no intrinsic notation, so its name (`WebName`) has
no delimiters. A global binding or a property key is not an intrinsic and has none either. -/

namespace CoreJS.IntrinsicName

/-- ECMA-262 intrinsic notation encloses the whole path, e.g. `%Object.assign%`.
An accessor function has none of its own: `get %Map.prototype.size%`. -/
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
@[match_pattern] abbrev reflectDefineProperty : String := "%Reflect.defineProperty%"
@[match_pattern] abbrev reflectGet : String := "%Reflect.get%"
@[match_pattern] abbrev reflectIsExtensible : String := "%Reflect.isExtensible%"
@[match_pattern] abbrev reflectOwnKeys : String := "%Reflect.ownKeys%"
@[match_pattern] abbrev reflectPreventExtensions : String := "%Reflect.preventExtensions%"
@[match_pattern] abbrev reflectSet : String := "%Reflect.set%"

@[match_pattern] abbrev arrayPrototypeSort : String := "%Array.prototype.sort%"
@[match_pattern] abbrev setPrototypeForEach : String := "%Set.prototype.forEach%"
@[match_pattern] abbrev numberPrototypeToString : String := "%Number.prototype.toString%"
@[match_pattern] abbrev dateNow : String := "%Date.now%"
@[match_pattern] abbrev stringFromCharCode : String := "%String.fromCharCode%"
@[match_pattern] abbrev mathRandom : String := "%Math.random%"
@[match_pattern] abbrev encodeURIComponent : String := "%encodeURIComponent%"
@[match_pattern] abbrev stringPrototypeLocaleUpperCase : String := "%String.prototype.toLocaleUpperCase%"
@[match_pattern] abbrev arrayPrototypeIncludes : String := "%Array.prototype.includes%"
@[match_pattern] abbrev arrayPrototypeConcat : String := "%Array.prototype.concat%"
@[match_pattern] abbrev arrayPrototypePush : String := "%Array.prototype.push%"
@[match_pattern] abbrev arrayPrototypeFlat : String := "%Array.prototype.flat%"
@[match_pattern] abbrev arrayPrototypeFilter : String := "%Array.prototype.filter%"
@[match_pattern] abbrev arrayPrototypeMap : String := "%Array.prototype.map%"
@[match_pattern] abbrev arrayPrototypeReduce : String := "%Array.prototype.reduce%"
@[match_pattern] abbrev arrayPrototypeForEach : String := "%Array.prototype.forEach%"
@[match_pattern] abbrev arrayPrototypeSome : String := "%Array.prototype.some%"
@[match_pattern] abbrev arrayPrototypeEvery : String := "%Array.prototype.every%"

@[match_pattern] abbrev objectCreate : String := "%Object.create%"
@[match_pattern] abbrev objectDefineProperty : String := "%Object.defineProperty%"
@[match_pattern] abbrev objectGetOwnPropertyDescriptor : String := "%Object.getOwnPropertyDescriptor%"
@[match_pattern] abbrev objectGetPrototypeOf : String := "%Object.getPrototypeOf%"
@[match_pattern] abbrev objectSetPrototypeOf : String := "%Object.setPrototypeOf%"
@[match_pattern] abbrev objectHasOwnProperty : String := "%Object.prototype.hasOwnProperty%"
@[match_pattern] abbrev stringSplit : String := "%String.prototype.split%"
@[match_pattern] abbrev functionCall : String := "%Function.prototype.call%"

/-- `%GeneratorPrototype%.next`, `return` and `throw`, which resume a generator. -/
def resumesGenerator (name : String) : Bool :=
  ["next", "return", "throw"].any (ofPath s!"GeneratorFunction.prototype.prototype.{·}" == name)

end CoreJS.IntrinsicName

namespace CoreJS

/-- An identity in the realm, independent of a global binding or a property key.
`handle` is its encoding at the existing host-value and observation boundary.
See [ECMA-262, Well-Known Intrinsic Objects](https://tc39.es/ecma262/#sec-well-known-intrinsic-objects). -/
structure IntrinsicIdentity where
  handle : String
  deriving DecidableEq

namespace IntrinsicIdentity

def ofPath (path : String) : IntrinsicIdentity := ⟨IntrinsicName.ofPath path⟩

/-- The initial value of the member `key` of the intrinsic at the path `owner`. A writable binding or member still
needs a realm observation before dispatch. A few members share another member's function: see for example
[Number.parseInt](https://tc39.es/ecma262/#sec-number.parseint). -/
def member (owner key : String) : IntrinsicIdentity :=
  match owner, key with
  | "Number", "parseFloat" | "Number", "parseInt" => ofPath key
  | "Set.prototype", "keys" => ofPath "Set.prototype.values"
  | "String.prototype", "trimLeft" => ofPath "String.prototype.trimStart"
  | "String.prototype", "trimRight" => ofPath "String.prototype.trimEnd"
  | _, _ => ofPath s!"{owner}.{key}"

def math : IntrinsicIdentity := ⟨IntrinsicName.math⟩
def mathMin : IntrinsicIdentity := member "Math" "min"
def symbol : IntrinsicIdentity := ⟨IntrinsicName.symbol⟩
def function : IntrinsicIdentity := ⟨IntrinsicName.function⟩
def object : IntrinsicIdentity := ⟨IntrinsicName.object⟩
def array : IntrinsicIdentity := ⟨IntrinsicName.array⟩
def regExp : IntrinsicIdentity := ⟨IntrinsicName.regExp⟩

end IntrinsicIdentity
end CoreJS
