module

public import CoreJS.Value.IntrinsicCatalog
public import Std.Data.HashMap

@[expose] public section

/-! Names of the ECMA-262 intrinsics, used by CoreJS dispatch and host premises. An intrinsic has one name, its id in
the generated table `SpecRealm.objects`. A web platform object has no intrinsic notation, so its name (`WebName`) has
no delimiters. A global binding or a property key is not an intrinsic and has none either. -/

namespace CoreJS

namespace IntrinsicIdentity

/-- Translate at the realm and recording boundaries. Well-known symbols and candidate member
paths can lack an object row. An unlisted name never matches a built-in dispatch pattern. -/
def indices : Std.HashMap String Nat := Std.HashMap.ofList names.toList.zipIdx

def ofHandle (name : String) : IntrinsicIdentity :=
  match indices[name]? with
  | some i => .row i
  | none => .unlisted name

def handle : IntrinsicIdentity → String
  | .row i => names[i]?.getD s!"invalid intrinsic slot {i}"
  | .unlisted name => name

def pathHandle (path : String) : String := "%" ++ path ++ "%"

def ofPath (path : String) : IntrinsicIdentity := ofHandle (pathHandle path)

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

end IntrinsicIdentity

/-- World-owned values. A host can use any string for a handle, including an
intrinsic's printed name. Only the intrinsic case can select a built-in. -/
inductive HostIdentity where
  | intrinsic (id : IntrinsicIdentity)
  | embedder (handle : String)
  | runThenable
  | boundFunction (index : Nat)
  | dynamicFunction (index : Nat)
  | resolver (index : Nat)
  | finalizationRegistry (index : Nat)
  | proxy (callable : Bool) (index : Nat)
  | buffer (index : Nat)
  | view (index : Nat)
  deriving DecidableEq, Repr, Hashable

instance : ToString HostIdentity where
  toString
    | .intrinsic id => id.handle
    | .embedder handle => handle
    | .runThenable => "%NewPromiseResolveThenableJob%"
    | .boundFunction i => s!"CoreJS.boundFunction.{i}"
    | .dynamicFunction i => s!"CoreJS.dynamicFunction.{i}"
    | .resolver i => s!"promise resolver {i}"
    | .finalizationRegistry i => s!"finalization registry {i}"
    | .proxy true i => s!"callable proxy {i}"
    | .proxy false i => s!"object proxy {i}"
    | .buffer i => s!"typed-array buffer {i}"
    | .view i => s!"typed-array view {i}"

namespace IntrinsicName

def ofPath (path : String) : HostIdentity := .intrinsic (.ofPath path)

@[match_pattern] abbrev symbol : HostIdentity := .intrinsic .«%Symbol%»
@[match_pattern] abbrev symbolFor : HostIdentity := .intrinsic .«%Symbol.for%»
@[match_pattern] abbrev symbolKeyFor : HostIdentity := .intrinsic .«%Symbol.keyFor%»
@[match_pattern] abbrev array : HostIdentity := .intrinsic .«%Array%»
@[match_pattern] abbrev arrayPrototypeSlice : HostIdentity := .intrinsic .«%Array.prototype.slice%»
@[match_pattern] abbrev arrayPrototypeJoin : HostIdentity := .intrinsic .«%Array.prototype.join%»
@[match_pattern] abbrev arrayPrototypeReverse : HostIdentity := .intrinsic .«%Array.prototype.reverse%»
@[match_pattern] abbrev stringPrototypeSubstring : HostIdentity := .intrinsic .«%String.prototype.substring%»
@[match_pattern] abbrev finalizationRegistry : HostIdentity := .intrinsic .«%FinalizationRegistry%»
@[match_pattern] abbrev regExp : HostIdentity := .intrinsic .«%RegExp%»
@[match_pattern] abbrev function : HostIdentity := .intrinsic .«%Function%»
@[match_pattern] abbrev functionPrototypeToString : HostIdentity := .intrinsic .«%Function.prototype.toString%»
@[match_pattern] abbrev object : HostIdentity := .intrinsic .«%Object%»
@[match_pattern] abbrev throwTypeError : HostIdentity := .intrinsic .«%ThrowTypeError%»
@[match_pattern] abbrev math : HostIdentity := .intrinsic .«%Math%»
@[match_pattern] abbrev reflect : HostIdentity := .intrinsic .«%Reflect%»
@[match_pattern] abbrev reflectDefineProperty : HostIdentity := .intrinsic .«%Reflect.defineProperty%»
@[match_pattern] abbrev reflectGet : HostIdentity := .intrinsic .«%Reflect.get%»
@[match_pattern] abbrev reflectIsExtensible : HostIdentity := .intrinsic .«%Reflect.isExtensible%»
@[match_pattern] abbrev reflectOwnKeys : HostIdentity := .intrinsic .«%Reflect.ownKeys%»
@[match_pattern] abbrev reflectPreventExtensions : HostIdentity := .intrinsic .«%Reflect.preventExtensions%»
@[match_pattern] abbrev reflectSet : HostIdentity := .intrinsic .«%Reflect.set%»

@[match_pattern] abbrev arrayPrototypeSort : HostIdentity := .intrinsic .«%Array.prototype.sort%»
@[match_pattern] abbrev setPrototypeForEach : HostIdentity := .intrinsic .«%Set.prototype.forEach%»
@[match_pattern] abbrev numberPrototypeToString : HostIdentity := .intrinsic .«%Number.prototype.toString%»
@[match_pattern] abbrev dateNow : HostIdentity := .intrinsic .«%Date.now%»
@[match_pattern] abbrev stringFromCharCode : HostIdentity := .intrinsic .«%String.fromCharCode%»
@[match_pattern] abbrev mathRandom : HostIdentity := .intrinsic .«%Math.random%»
@[match_pattern] abbrev encodeURIComponent : HostIdentity := .intrinsic .«%encodeURIComponent%»
@[match_pattern] abbrev stringPrototypeLocaleUpperCase : HostIdentity := .intrinsic .«%String.prototype.toLocaleUpperCase%»
@[match_pattern] abbrev arrayPrototypeIncludes : HostIdentity := .intrinsic .«%Array.prototype.includes%»
@[match_pattern] abbrev arrayPrototypeConcat : HostIdentity := .intrinsic .«%Array.prototype.concat%»
@[match_pattern] abbrev arrayPrototypePush : HostIdentity := .intrinsic .«%Array.prototype.push%»
@[match_pattern] abbrev arrayPrototypeFlat : HostIdentity := .intrinsic .«%Array.prototype.flat%»
@[match_pattern] abbrev arrayPrototypeFilter : HostIdentity := .intrinsic .«%Array.prototype.filter%»
@[match_pattern] abbrev arrayPrototypeMap : HostIdentity := .intrinsic .«%Array.prototype.map%»
@[match_pattern] abbrev arrayPrototypeReduce : HostIdentity := .intrinsic .«%Array.prototype.reduce%»
@[match_pattern] abbrev arrayPrototypeForEach : HostIdentity := .intrinsic .«%Array.prototype.forEach%»
@[match_pattern] abbrev arrayPrototypeSome : HostIdentity := .intrinsic .«%Array.prototype.some%»
@[match_pattern] abbrev arrayPrototypeEvery : HostIdentity := .intrinsic .«%Array.prototype.every%»

@[match_pattern] abbrev objectCreate : HostIdentity := .intrinsic .«%Object.create%»
@[match_pattern] abbrev objectDefineProperty : HostIdentity := .intrinsic .«%Object.defineProperty%»
@[match_pattern] abbrev objectGetOwnPropertyDescriptor : HostIdentity := .intrinsic .«%Object.getOwnPropertyDescriptor%»
@[match_pattern] abbrev objectGetPrototypeOf : HostIdentity := .intrinsic .«%Object.getPrototypeOf%»
@[match_pattern] abbrev objectSetPrototypeOf : HostIdentity := .intrinsic .«%Object.setPrototypeOf%»
@[match_pattern] abbrev objectHasOwnProperty : HostIdentity := .intrinsic .«%Object.prototype.hasOwnProperty%»
@[match_pattern] abbrev stringSplit : HostIdentity := .intrinsic .«%String.prototype.split%»
@[match_pattern] abbrev functionCall : HostIdentity := .intrinsic .«%Function.prototype.call%»

/-- `%GeneratorPrototype%.next`, `return` and `throw`, which resume a generator. -/
def resumesGenerator : HostIdentity → Bool
  | .intrinsic .«%GeneratorFunction.prototype.prototype.next%»
  | .intrinsic .«%GeneratorFunction.prototype.prototype.return%»
  | .intrinsic .«%GeneratorFunction.prototype.prototype.throw%» => true
  | _ => false

end IntrinsicName

end CoreJS
end
