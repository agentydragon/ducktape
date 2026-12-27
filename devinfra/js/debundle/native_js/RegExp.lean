module

public import CoreJS.Value.JSString
public import CoreJS.Value.Number
public import NativeJS.Unicode
public import NativeJS.UnicodeTables

@[expose] public section

/-!
# Validation of ECMAScript regular-expression literals

The lexer locates the literal and validates its flags. This module checks the
pattern grammar and the capture, quantifier, and character-class constraints.
The pattern text itself remains unchanged in ESTree. Unicode property escapes
use ECMA-262 property names and Unicode property value aliases.
-/

namespace NativeJS.RegExp

inductive Mode where
  | legacy
  | unicode
  | unicodeSets
  deriving Repr, Inhabited, BEq

def Mode.isUnicode : Mode → Bool
  | .legacy => false
  | .unicode | .unicodeSets => true

structure Cursor where
  input : Array Nat
  index : Nat := 0
  mode : Mode
  deriving Inhabited

def Cursor.peek (c : Cursor) : Option Nat := c.input[c.index]?

def Cursor.ch (c : Cursor) : Option Char := c.peek.map Char.ofNat

def Cursor.skip (c : Cursor) (width := 1) : Cursor := { c with index := c.index + width }

def Cursor.at (c : Cursor) (ch : Char) : Bool := c.peek == some ch.toNat

def Cursor.pair (c : Cursor) (first second : Char) : Bool :=
  c.at first && c.skip.at second

def Cursor.consume (c : Cursor) (ch : Char) : Except String Cursor :=
  if c.at ch then .ok c.skip else .error s!"expected '{ch}' in regular expression"

def codePoints (pattern : String) (unicode : Bool) : Array Nat :=
  pattern.foldl (fun acc ch =>
    if unicode || ch.toNat ≤ 0xffff then acc.push ch.toNat
    else (CoreJS.JSString.encodeChar ch).foldl (fun units unit => units.push unit.toNat) acc) #[]

def digit (cp : Nat) : Option Nat :=
  if '0'.toNat ≤ cp && cp ≤ '9'.toNat then some (cp - '0'.toNat) else none

def hex (c : Cursor) (count : Nat) (value := 0) : Option (Nat × Cursor) :=
  match count with
  | 0 => some (value, c)
  | n + 1 => do
    let d ← c.ch.bind CoreJS.Num.digitValue
    hex c.skip n (16 * value + d)

partial def bracedHex (c : Cursor) (value := 0) (seenDigit := false) : Option (Nat × Cursor) :=
  if c.at '}' then
    if seenDigit then some (value, c.skip) else none
  else do
    let d ← c.ch.bind CoreJS.Num.digitValue
    let value := 16 * value + d
    if value ≤ 0x10ffff then bracedHex c.skip value true else none

def isLead (cp : Nat) : Bool := 0xd800 ≤ cp && cp ≤ 0xdbff
def isTrail (cp : Nat) : Bool := 0xdc00 ≤ cp && cp ≤ 0xdfff

def unicodeEscape (c : Cursor) (unicode : Bool) : Option (Nat × Cursor) :=
  if unicode && c.at '{' then bracedHex c.skip
  else do
    let (cp, stop) ← hex c 4
    if unicode && isLead cp && stop.pair '\\' 'u' then
      if let some (lo, next) := hex (stop.skip 2) 4 then
        if isTrail lo then return (CoreJS.JSString.surrogatePair cp lo, next)
    return (cp, stop)

partial def nameChars (c : Cursor) (name := "") : Except String (String × Cursor) := do
  if !name.isEmpty && c.at '>' then return (name, c.skip)
  let some cp := c.peek | throw "unterminated regular expression group name"
  let (cp, next) ←
    if c.pair '\\' 'u' then
      match unicodeEscape (c.skip 2) true with
      | some result => pure result
      | none => throw "invalid Unicode escape in regular expression group name"
    else if isLead cp then
      match c.skip.peek with
      | some lo => pure (if isTrail lo then (CoreJS.JSString.surrogatePair cp lo, c.skip 2) else (cp, c.skip))
      | none => pure (cp, c.skip)
    else pure (cp, c.skip)
  let ch := Char.ofNat cp
  unless if name.isEmpty then Unicode.isIdStart ch else Unicode.isIdContinue ch do
    throw "invalid regular expression group name"
  nameChars next (name.push ch)

partial def digits (c : Cursor) (value := 0) : Nat × Cursor :=
  match c.peek.bind digit with
  | some d => digits c.skip (10 * value + d)
  | none => (value, c)

partial def octalEscape (acc : Nat) (c : Cursor) (maxMore : Nat) : Nat × Cursor :=
  match maxMore, c.peek.bind digit with
  | n + 1, some d => if d < 8 then octalEscape (8 * acc + d) c.skip n else (acc, c)
  | _, _ => (acc, c)

def interval (c : Cursor) : Option (Nat × Option Nat × Cursor) := do
  let _ ← c.skip.peek.bind digit
  let (lower, rest) := digits c.skip
  if rest.at '}' then return (lower, some lower, rest.skip)
  if !rest.at ',' then none
  else if rest.skip.at '}' then return (lower, none, rest.skip 2)
  else do
    let _ ← rest.skip.peek.bind digit
    let (upper, stop) := digits rest.skip
    if stop.at '}' then some (lower, some upper, stop.skip) else none

def quantifier (c : Cursor) : Except String (Option Cursor) := do
  let lazy_ (stop : Cursor) := if stop.at '?' then stop.skip else stop
  if c.ch.any ("*+?".contains ·) then return some (lazy_ c.skip)
  if !c.at '{' then return none
  if let some (lower, upper, stop) := interval c then
    if upper.any (· < lower) then throw "reversed quantifier interval in regular expression"
    return some (lazy_ stop)
  if c.mode.isUnicode then throw "invalid regular expression quantifier interval"
  return none

inductive ClassUnit where
  | char (cp : Nat)
  | set (mayContainStrings : Bool := false)

def ClassUnit.mayContainStrings : ClassUnit → Bool
  | .char _ => false
  | .set value => value

def setPunctuation := "&-!#%,:;<=>@`~"

def syntaxCharacter := "^$\\.*+?()[]{}|/"

def propertyChar (ch : Char) : Bool := ch.isAlphanum || ch == '_'

partial def takePropertyWord (c : Cursor) (word := "") : String × Cursor :=
  match c.ch with
  | some ch =>
    if propertyChar ch then takePropertyWord c.skip (word.push ch) else (word, c)
  | none => (word, c)

def propertyEscape (c : Cursor) (negative : Bool) : Except String (ClassUnit × Cursor) := do
  let start ← c.consume '{'
  let (name, rest) := takePropertyWord start
  if name.isEmpty then throw "empty Unicode property escape in regular expression"
  if rest.at '=' then
    let values ←
      match name with
      | "General_Category" | "gc" => pure generalCategories
      | "Script" | "sc" | "Script_Extensions" | "scx" => pure scripts
      | _ => throw "invalid Unicode property name in regular expression"
    let (value, stop) := takePropertyWord rest.skip
    unless values.contains value do throw "invalid Unicode property value in regular expression"
    return (.set false, ← stop.consume '}')
  let isString := stringProperties.contains name
  unless isString || binaryProperties.contains name || generalCategories.contains name do
    throw "invalid Unicode property in regular expression"
  if isString && (negative || c.mode != .unicodeSets) then
    throw "a Unicode property of strings requires a positive escape with the v flag"
  return (.set isString, ← rest.consume '}')

/-- Decode the escapes shared by atoms and character classes. The caller handles
    assertions and backreferences before calling this function. -/
def characterEscape (c : Cursor) (inClass : Bool) :
    Except String (ClassUnit × Cursor) := do
  let some ch := c.ch | throw "unterminated regular expression escape"
  let stop := c.skip
  if ("dDsSwW".contains ch) then return (.set false, stop)
  if c.mode.isUnicode && (ch == 'p' || ch == 'P') then return ← propertyEscape stop (ch == 'P')
  let control : Option Nat := match ch with
    | 'b' => if inClass then some 8 else none
    | 'f' => some 12
    | 'n' => some 10
    | 'r' => some 13
    | 't' => some 9
    | 'v' => some 11
    | _ => none
  if let some cp := control then return (.char cp, stop)
  if ch == 'c' then
    if let some next := stop.ch then
      if next.isAlpha || (!c.mode.isUnicode && inClass && (next.isDigit || next == '_')) then
        return (.char (next.toNat % 32), stop.skip)
    if !c.mode.isUnicode then
      -- Annex B treats an invalid control escape as a literal backslash.
      return (.char '\\'.toNat, c)
  if ch == 'u' || ch == 'x' then
    let value := if ch == 'u' then unicodeEscape stop c.mode.isUnicode else hex stop 2
    if let some (cp, after) := value then return (.char cp, after)
  if ch == '0' && !(stop.peek.bind digit).isSome then return (.char 0, stop)
  if !c.mode.isUnicode then
    if let some d := digit ch.toNat then
      if d < 8 then
        let (cp, after) := octalEscape d stop (if d < 4 then 2 else 1)
        return (.char cp, after)
    return (.char (c.peek.getD 0), stop)
  if syntaxCharacter.contains ch || (inClass && ch == '-') ||
      (inClass && c.mode == .unicodeSets && setPunctuation.contains ch) then
    return (.char ch.toNat, stop)
  throw "invalid character escape in Unicode regular expression"

def checkRange (left right : ClassUnit) (unicode : Bool) : Except String Unit :=
  match left, right with
  | .char low, .char high => if low > high then throw "reversed character class range" else pure ()
  | _, _ => if unicode then throw "regular expression class range endpoint must be a character" else pure ()

def classUnit (c : Cursor) : Except String (ClassUnit × Cursor) :=
  if c.at '\\' then characterEscape c.skip true
  else if let some cp := c.peek then pure (.char cp, c.skip)
  else throw "unterminated regular expression character class"

partial def ordinaryClass (c : Cursor) : Except String Cursor := do
  if c.at ']' then return c.skip
  let (first, stop) ← classUnit c
  if stop.at '-' && !stop.skip.at ']' then
    let (last, next) ← classUnit stop.skip
    checkRange first last c.mode.isUnicode
    ordinaryClass next
  else ordinaryClass stop

def vCharacter (c : Cursor) : Except String (ClassUnit × Cursor) :=
  if c.at '\\' then characterEscape c.skip true
  else if let some cp := c.peek then
    let ch := Char.ofNat cp
    if "()[]{}/-\\|".contains ch ||
        ("&!#$%*+,.:;<=>?@^`~".contains ch && c.skip.at ch) then
      throw "unescaped reserved character in Unicode regular expression set"
    else pure (.char cp, c.skip)
  else throw "unterminated Unicode regular expression set"

partial def classStrings (c : Cursor) (count := 0) (hasStrings := false) :
    Except String (ClassUnit × Cursor) := do
  if c.at '}' then return (.set (hasStrings || count != 1), c.skip)
  if c.at '|' then return ← classStrings c.skip 0 (hasStrings || count != 1)
  let (unit, stop) ← vCharacter c
  let .char _ := unit | throw "a character escape is required in a regular expression class string"
  classStrings stop (count + 1) hasStrings

mutual

partial def vOperand (c : Cursor) : Except String (ClassUnit × Cursor) := do
  if c.at '[' then
    let (strings, stop) ← vClass c.skip
    return (.set strings, stop)
  if c.pair '\\' 'q' then classStrings (← (c.skip 2).consume '{')
  else vCharacter c

partial def vUnion (c : Cursor) (first : ClassUnit) (hasStrings : Bool) :
    Except String (Bool × Cursor) := do
  let (hasStrings, stop) ←
    if c.at '-' && !c.skip.at '-' then do
      let (last, stop) ← vOperand c.skip
      checkRange first last true
      pure (hasStrings, stop)
    else pure (hasStrings || first.mayContainStrings, c)
  if stop.at ']' then return (hasStrings, stop.skip)
  let (next, stop) ← vOperand stop
  vUnion stop next hasStrings

partial def vOperation (c : Cursor) (op : Char) (hasStrings : Bool) :
    Except String (Bool × Cursor) := do
  if !c.pair op op then return (hasStrings, ← c.consume ']')
  let rightStart := c.skip 2
  if op == '&' && rightStart.at '&' then throw "unescaped '&' after Unicode set intersection"
  let (right, stop) ← vOperand rightStart
  vOperation stop op (hasStrings && (op == '-' || right.mayContainStrings))

partial def vClass (c : Cursor) : Except String (Bool × Cursor) := do
  let negative := c.at '^'
  let start := if negative then c.skip else c
  if start.at ']' then return (false, start.skip)
  let (first, rest) ← vOperand start
  let (hasStrings, stop) ←
    if rest.pair '&' '&' then vOperation rest '&' first.mayContainStrings
    else if rest.pair '-' '-' then vOperation rest '-' first.mayContainStrings
    else vUnion rest first false
  if negative && hasStrings then throw "a negated regular expression set cannot contain strings"
  return (hasStrings, stop)

end

partial def hasNamedGroup (c : Cursor) (inClass := false) : Bool :=
  if c.peek.isNone then false
  else if c.at '\\' then hasNamedGroup (c.skip 2) inClass
  else if inClass then hasNamedGroup c.skip (!c.at ']')
  else if c.at '[' then hasNamedGroup c.skip true
  else if c.pair '(' '?' && (c.skip 2).at '<' &&
      !((c.skip 3).ch.any ("=!".contains ·)) then true
  else hasNamedGroup c.skip false

inductive Group where
  | capturing (name : Option String := none)
  | matchGroup
  | lookahead
  | lookbehind

partial def modifiers (c : Cursor) (seen := "") (afterMinus := false) :
    Except String Cursor := do
  let some ch := c.ch | throw "unterminated regular expression modifier group"
  if ch == ':' && !seen.isEmpty then return c.skip
  if ch == '-' && !afterMinus then return ← modifiers c.skip seen true
  if "ims".contains ch && !seen.contains ch then modifiers c.skip (seen.push ch) afterMinus
  else throw "invalid regular expression group modifier"

def groupHead (c : Cursor) : Except String (Group × Cursor) := do
  if !c.at '?' then return (.capturing none, c)
  let start := c.skip
  if start.at ':' then return (.matchGroup, start.skip)
  if start.ch.any ("=!".contains ·) then return (.lookahead, start.skip)
  if start.at '<' then
    if start.skip.ch.any ("=!".contains ·) then return (.lookbehind, start.skip 2)
    let (name, stop) ← nameChars start.skip
    return (.capturing (some name), stop)
  return (.matchGroup, ← modifiers start)

structure Captures where
  total : Nat := 0
  maxReference : Nat := 0
  namedRefs : List String := []
  hasModifiers : Bool := false
  /-- Named references have special syntax even with legacy escapes when a
      named capture occurs anywhere in the pattern. -/
  hasNames : Bool
  deriving Inhabited

def atomEscape (c : Cursor) (captures : Captures) : Except String (Cursor × Captures × Bool) := do
  if c.ch.any ("bB".contains ·) then return (c.skip, captures, false)
  if c.at 'k' && (c.mode.isUnicode || captures.hasNames) then
    let (name, stop) ← nameChars (← c.skip.consume '<')
    return (stop, { captures with namedRefs := name :: captures.namedRefs }, true)
  if c.peek.any (fun cp => (digit cp).any (· > 0)) then
    if c.mode.isUnicode then
      let (index, stop) := digits c
      return (stop, { captures with maxReference := max index captures.maxReference }, true)
  let (_, stop) ← characterEscape c false
  return (stop, captures, true)

def isSyntaxDelimiter (c : Cursor) : Bool :=
  c.peek.isNone || c.ch.any ("|)".contains ·)

-- Names from different alternatives may coincide. Within one sequence they
-- may not, including names transitively declared by any groups in that sequence.
structure GroupResult where
  «end» : Cursor
  captures : Captures
  names : List String
  quantifiable : Bool

mutual

partial def terms (c : Cursor) (captures : Captures) (names : List String := []) :
    Except String (Cursor × Captures × List String) := do
  if isSyntaxDelimiter c then return (c, captures, names)
  if (← quantifier c).isSome then throw "regular expression quantifier has no atom"
  let some ch := c.ch | throw "unterminated regular expression"
  let (stop, captures, innerNames, quantifiable) ←
    match ch with
    | '(' => do
      let parsed ← group c.skip captures
      pure (parsed.«end», parsed.captures, parsed.names, parsed.quantifiable)
    | '^' | '$' => pure (c.skip, captures, [], false)
    | '\\' => do
      let (stop, captures, quantifiable) ← atomEscape c.skip captures
      pure (stop, captures, [], quantifiable)
    | '[' => do
      let start := c.skip
      let stop ← if c.mode == .unicodeSets then (·.2) <$> vClass start
        else ordinaryClass (if start.at '^' then start.skip else start)
      pure (stop, captures, [], true)
    | '}' | ']' =>
      if c.mode.isUnicode then throw "unescaped delimiter in Unicode regular expression"
      else pure (c.skip, captures, [], true)
    | _ => pure (c.skip, captures, [], true)
  if innerNames.any names.contains then
    throw "duplicate regular expression group name in one alternative"
  let stop ←
    if let some endOfQuantifier ← quantifier stop then
      if quantifiable then pure endOfQuantifier else throw "a regular expression assertion cannot be quantified"
    else pure stop
  terms stop captures (innerNames ++ names)

partial def alternatives (c : Cursor) (captures : Captures) (names : List String := []) :
    Except String (Cursor × Captures × List String) := do
  let (stop, captures, altNames) ← terms c captures
  let names := altNames ++ names
  if stop.at '|' then alternatives stop.skip captures names
  else return (stop, captures, names)

partial def group (c : Cursor) (captures : Captures) :
    Except String GroupResult := do
  let (head, start) ← groupHead c
  let captures := match head with
    | .capturing _ => { captures with total := captures.total + 1 }
    | .matchGroup => { captures with hasModifiers := captures.hasModifiers || !c.pair '?' ':' }
    | _ => captures
  let (stop, captures, names) ← alternatives start captures
  let stop ← stop.consume ')'
  match head with
  | .capturing (some name) =>
    if names.contains name then throw "duplicate regular expression group name in one alternative"
    return { «end» := stop, captures, names := name :: names, quantifiable := true }
  | .capturing none | .matchGroup => return { «end» := stop, captures, names, quantifiable := true }
  | .lookahead => return { «end» := stop, captures, names, quantifiable := !c.mode.isUnicode }
  | .lookbehind => return { «end» := stop, captures, names, quantifiable := false }

end

/-- Retain decoded group names and modifier use for callers with stricter
group syntax than the literal grammar. -/
def modeFromFlags (flags : String) : Mode :=
  if flags.contains 'v' then .unicodeSets
  else if flags.contains 'u' then .unicode
  else .legacy

def validateGroups (pattern flags : String) : Except String (List String × Bool) := do
  let mode := modeFromFlags flags
  let c : Cursor := { input := codePoints pattern mode.isUnicode, mode }
  let (stop, captures, names) ← alternatives c { hasNames := !mode.isUnicode && hasNamedGroup c }
  unless stop.peek.isNone do throw "unmatched ')' in regular expression"
  if captures.maxReference > captures.total then throw "regular expression reference exceeds capture count"
  if captures.namedRefs.any (fun name => !names.contains name) then throw "unknown regular expression capture name"
  return (names, captures.hasModifiers)

def validate (pattern flags : String) : Except String Unit := do
  discard <| validateGroups pattern flags

end NativeJS.RegExp

end
