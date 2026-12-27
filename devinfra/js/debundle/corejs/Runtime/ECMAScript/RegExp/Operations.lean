module

public import CoreJS.Runtime.ECMAScript.RegExp.Prototype
public import CoreJS.Runtime.Property.Access

@[expose] public section

/-! Construction and guarded string replacement for modeled RegExp objects. -/

namespace CoreJS

variable {W : World}

def regexpObject (data : RegExpData) : Obj :=
  { proto := some regexpProto, kind := .regexp data,
    props := [("lastIndex", .data (.num 0) true false false)] }

/-- Validate the source and flags before allocating the instance. Store the
observable source spelling, just as for a regular expression literal. -/
def regexpConstructorData (args : List Val) : Except String RegExpData := do
  let args : List Val := match args with
    | [] => [.str ""]
    | .undef :: rest => .str "" :: rest
    | other => other
  let (input, flags) ← match args with
    | [.str input] | [.str input, .undef] => pure (input, "")
    | [.str input, .str rawFlags] => do
      let some flags := rawFlags.toString? | throw "ill-formed RegExp flags"
      pure (input, flags)
    | _ => throw "RegExp constructor requires a primitive source string and optional flags string"
  let some source := input.toString? | throw "ill-formed RegExp source"
  let flags := if flags == "ug" then "gu" else flags
  unless ["", "g", "i", "u", "gu"].contains flags do throw "unsupported RegExp constructor flags"
  -- EscapeRegExpPattern spells the empty pattern as a noncapturing group.
  let source := if source.isEmpty then "(?:)" else source
  unless validConstructedSource source flags do throw "unsupported or invalid RegExp constructor pattern"
  return ⟨String.ofList (quoteDelimiters false source.toList), flags⟩

/-- Allocate a RegExp only after its supported constructor arguments pass validation. -/
def constructRegExp (args : List Val) : M W Val := do
  match regexpConstructorData args with
  | .error why => unknown why
  | .ok data => .obj <$> alloc (regexpObject data)

def guardedWordReplacement (obj proto : Obj) (text literal : JSString) :
    Option (Bool × JSString) := do
  let rx ← obj.regexp
  let [(PropertyKey.str "lastIndex", Property.data (.num index) true false false)] := obj.props | none
  guard (index.toBits == 0 && obj.proto == some regexpProto && proto.props == regexpPrototype.props)
  return (rx.flags.contains 'g', ← rx.replaceString text literal)

/-- [RegExp.prototype @@replace](https://tc39.es/ecma262/#sec-regexp.prototype-@@replace)
for the guarded string result. Check both objects before committing the global
lastIndex reset (already +0), including any write restriction. -/
def regexpWordReplace (search : Val) (prepared : Option (Bool × JSString)) : M W Val :=
  match search with
  | .obj a => do
    let _ ← getNonProxyObj a
    let _ ← getNonProxyObj regexpProto
    match prepared with
    | some (true, result) =>
      writeObj a id
      pure (.str result)
    | some (false, result) => pure (.str result)
    | none => unknown "unsupported RegExp replacement pattern, descriptor or substitution"
  | _ => unknown "RegExp replacement needs primitive strings and a modeled RegExp"

def regexpWordReplaceCall (name : HostIdentity) (this : Val) (args : List Val) : Bool :=
  name == (.intrinsic ⟨"%String.prototype.replace%"⟩) &&
    (match this, args with
    | .str _, .obj _ :: .str _ :: _ => true
    | _, _ => false)

def regexpWordReplacement? (state : State W) (name : HostIdentity) (this : Val)
    (args : List Val) : Option (Bool × JSString) :=
  match this, args with
  | .str text, .obj a :: .str literal :: _ =>
    if !regexpWordReplaceCall name this args then none
    else
      match state.objAt a, state.objAt regexpProto with
      | some obj, some proto => guardedWordReplacement obj proto text literal
      | _, _ => none
  | _, _ => none

def regexpWordReplaceEligible (state : State W) (name : HostIdentity) (this : Val)
    (args : List Val) : Bool :=
  (regexpWordReplacement? state name this args).isSome

/-- The generic flags getter performs observable property reads in ECMAScript order. -/
def regexpFlagOrder : List (String × String) :=
  [("hasIndices", "d"), ("global", "g"), ("ignoreCase", "i"), ("multiline", "m"), ("dotAll", "s"),
    ("unicode", "u"), ("unicodeSets", "v"), ("sticky", "y")]

def regexpFlags (call : Call W) (receiver : Val) : List (String × String) → M W JSString
  | [] => pure ""
  | (key, letter) :: rest => do
    let enabled ← lift (toBoolean (← getProp call receiver (.str key)) W.hostObject)
    let tail ← regexpFlags call receiver rest
    return if enabled then (letter : JSString) ++ tail else tail

/-- %RegExp.prototype% has no matcher slots. Its accessors have special results. -/
def regexpSlot (a : Addr) (data : Option RegExpData) (letter : Option Char) : M W Val :=
  match data, letter with
  | some rx, some c => pure (.bool (rx.flags.contains c))
  | some rx, none => pure (.str rx.pattern)
  | none, _ =>
    if a == regexpProto then pure (if letter.isNone then .str "(?:)" else .undef)
    else throwErr .type "RegExp getter called on an incompatible receiver"

def readRegExp (call : Call W) (getter : RegExpGetter) (receiver : Val) : M W Val := do
  let a ← requireObj "RegExp getter receiver" receiver
  match getter with
  | .source =>
    regexpSlot a (← getNonProxyObj a).regexp none
  | .flag c =>
    regexpSlot a (← getNonProxyObj a).regexp (some c)
  | .flags =>
    .str <$> regexpFlags call receiver regexpFlagOrder

end CoreJS

end
