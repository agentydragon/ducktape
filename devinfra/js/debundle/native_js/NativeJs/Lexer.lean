module

public import EsmSplit.ESTree.Syntax

import EsmSplit.CoreJS.JSString
import EsmSplit.CoreJS.Number
import Lean.Data.Lsp.Utf16
import NativeJs.Unicode
import NativeJs.RegExp

public section

namespace NativeJs

inductive TokenKind where
  | word (value : String)
  | privateName (value : String)
  | punct (value : String)
  | literal (value : ESTree.Literal)
  | quasi (value : ESTree.TemplateElement)
  | eof
  deriving Repr, BEq, Inhabited

structure Token where
  kind : TokenKind
  span : ESTree.Span
  byteStart : Nat
  byteStop : Nat
  /-- A line terminator occurred in the trivia preceding this token. -/
  lineBreak : Bool
  /-- An IdentifierName contained a Unicode escape. -/
  escaped : Bool := false
  deriving Repr, BEq, Inhabited

structure Cursor where
  source : String
  private pos : String.Pos.Raw := 0
  utf16Offset : Nat := 0

def Cursor.start (source : String) : Cursor := { source }

def Cursor.byteOffset (c : Cursor) : Nat := c.pos.byteIdx

private def Cursor.peek (c : Cursor) : Option Char := c.pos.get? c.source

private def Cursor.advance (c : Cursor) (ch : Char) : Cursor :=
  { c with
    pos := ⟨c.byteOffset + ch.utf8Size⟩
    utf16Offset := c.utf16Offset + (Lean.Char.utf16Size ch).toNat }

private def Cursor.skipAscii (c : Cursor) (size : Nat := 1) : Cursor :=
  { c with pos := ⟨c.byteOffset + size⟩, utf16Offset := c.utf16Offset + size }

private def Cursor.startsWith (c : Cursor) (s : String) : Bool :=
  c.byteOffset + s.utf8ByteSize ≤ c.source.utf8ByteSize &&
    c.pos.substrEq c.source s 0 s.utf8ByteSize

private def Cursor.slice (start stop : Cursor) : String :=
  start.pos.extract start.source stop.pos

private def Cursor.fail (c : Cursor) (message : String) : Except String α :=
  .error s!"{message} at UTF-16 offset {c.utf16Offset}"

private def token (start stop : Cursor) (kind : TokenKind) (lineBreak : Bool) (escaped := false) : Token :=
  { kind, span := ⟨start.utf16Offset, stop.utf16Offset⟩, byteStart := start.byteOffset,
    byteStop := stop.byteOffset, lineBreak, escaped }

private def isLineTerminator (ch : Char) : Bool :=
  ch == '\n' || ch == '\r' || ch.toNat == 0x2028 || ch.toNat == 0x2029

private partial def lineComment (c : Cursor) : Cursor :=
  match c.peek with
  | some ch => if isLineTerminator ch then c else lineComment (c.advance ch)
  | none => c

private partial def blockComment (c : Cursor) (lineBreak : Bool) : Except String (Cursor × Bool) :=
  if c.startsWith "*/" then return (c.skipAscii 2, lineBreak)
  else
    match c.peek with
    | some ch => blockComment (c.advance ch) (lineBreak || isLineTerminator ch)
    | none => c.fail "unterminated block comment"

private partial def skipTrivia (c : Cursor) (lineBreak : Bool := false) : Except String (Cursor × Bool) := do
  if c.startsWith "//" || (c.byteOffset == 0 && c.startsWith "#!") then
    skipTrivia (lineComment (c.skipAscii 2)) lineBreak
  else if c.startsWith "/*" then
    let (stop, lineBreak) ← blockComment (c.skipAscii 2) lineBreak
    skipTrivia stop lineBreak
  else
    match c.peek with
    | some ch =>
      if CoreJS.Num.isSpace ch then skipTrivia (c.advance ch) (lineBreak || isLineTerminator ch)
      else return (c, lineBreak)
    | none => return (c, lineBreak)

private def takeHex (c : Cursor) (count : Nat) (value : Nat := 0) : Except String (Nat × Cursor) :=
  match count with
  | 0 => return (value, c)
  | n + 1 =>
    match c.peek.bind CoreJS.Num.digitValue with
    | some digit => takeHex (c.skipAscii) n (16 * value + digit)
    | none => c.fail "expected a hexadecimal digit in escape"

private partial def bracedUnicodeEscape (c : Cursor) (seenDigit : Bool := false) (value : Nat := 0) :
    Except String (Nat × Cursor) :=
  match c.peek with
  | some '}' =>
    if seenDigit then return (value, c.skipAscii)
    else c.fail "empty Unicode escape"
  | ch =>
    match ch.bind CoreJS.Num.digitValue with
    | none => c.fail "expected a Unicode code point"
    | some digit =>
      let value := 16 * value + digit
      if value > 0x10ffff then c.fail "Unicode escape exceeds U+10FFFF"
      else bracedUnicodeEscape c.skipAscii true value

private def unicodeEscape (c : Cursor) : Except String (Nat × Cursor) :=
  if c.peek == some '{' then bracedUnicodeEscape c.skipAscii
  else takeHex c 4

private def isSurrogate (cp : Nat) : Bool := 0xd800 ≤ cp && cp ≤ 0xdfff

private def identifierEscape (c : Cursor) (accept : Char → Bool) : Except String (Char × Cursor) := do
  unless c.startsWith "\\u" do c.fail "expected a Unicode escape in identifier"
  let (cp, stop) ← unicodeEscape (c.skipAscii 2)
  let ch := Char.ofNat cp
  unless !isSurrogate cp && accept ch do c.fail "Unicode escape is not valid in identifier"
  return (ch, stop)

private partial def identifierTail (c : Cursor) (name : String) (escaped : Bool) :
    Except String (String × Cursor × Bool) :=
  match c.peek with
  | some '\\' => do
    let (ch, next) ← identifierEscape c Unicode.isIdContinue
    identifierTail next (name.push ch) true
  | some ch =>
    if Unicode.isIdContinue ch then identifierTail (c.advance ch) (name.push ch) escaped
    else return (name, c, escaped)
  | none => return (name, c, escaped)

private def identifier (c : Cursor) : Except String (String × Cursor × Bool) :=
  match c.peek with
  | some '\\' => do
    let (ch, next) ← identifierEscape c Unicode.isIdStart
    identifierTail next (String.singleton ch) true
  | some ch =>
    if Unicode.isIdStart ch then identifierTail (c.advance ch) (String.singleton ch) false
    else c.fail "expected an identifier"
  | none => c.fail "expected an identifier"

private def escape (c : Cursor) : Except String (Option Nat × Cursor) := do
  let some ch := c.peek | c.fail "unterminated escape"
  let next := c.advance ch
  if isLineTerminator ch then
    return (none, if ch == '\r' && next.peek == some '\n' then next.skipAscii else next)
  match ch with
  | 'x' =>
    let (value, stop) ← takeHex next 2
    return (some value, stop)
  | 'u' =>
    let (value, stop) ← unicodeEscape next
    return (some value, stop)
  | '0' =>
    if next.peek.any Char.isDigit then c.fail "legacy octal escape"
    else return (some 0, next)
  | 'b' => return (some 8, next)
  | 'f' => return (some 12, next)
  | 'n' => return (some 10, next)
  | 'r' => return (some 13, next)
  | 't' => return (some 9, next)
  | 'v' => return (some 11, next)
  | ch =>
    if ch.isDigit then c.fail "legacy decimal escape"
    else return (some ch.toNat, next)

-- Building the text in reverse lets a trailing surrogate complete the
-- preceding leading surrogate, including adjacent UTF-16 escape sequences.
private def pushCodePoint (cp : Nat) (codePoints : List Nat) : List Nat :=
  match codePoints with
  | hi :: rest =>
    if 0xd800 ≤ hi && hi ≤ 0xdbff && 0xdc00 ≤ cp && cp ≤ 0xdfff then
      CoreJS.JSString.surrogatePair hi cp :: rest
    else cp :: codePoints
  | [] => [cp]

private def pushEscape (cp : Option Nat) (codePoints : List Nat) : List Nat :=
  match cp with
  | some value => pushCodePoint value codePoints
  | none => codePoints

private partial def stringBody (c : Cursor) (quote : Char) (codePoints : List Nat := []) :
    Except String (List Nat × Cursor) := do
  let some ch := c.peek | c.fail "unterminated string literal"
  let next := c.advance ch
  if ch == quote then return (codePoints.reverse, next)
  else if ch == '\\' then
    let (cp, stop) ← escape next
    stringBody stop quote (pushEscape cp codePoints)
  else if ch == '\n' || ch == '\r' then c.fail "line break in string literal"
  else stringBody next quote (pushCodePoint ch.toNat codePoints)

private def unicodeText (codePoints : List Nat) : String :=
  String.ofList (codePoints.map fun cp => if isSurrogate cp then '�' else Char.ofNat cp)

private def hexDigits (cp : Nat) : String :=
  Nat.toDigits 16 cp |> String.ofList

private def codePointList (codePoints : List Nat) : String :=
  String.intercalate "," (codePoints.map hexDigits)

private def stringLiteral (c : Cursor) (quote : Char) : Except String (ESTree.Literal × Cursor) := do
  let (codePoints, stop) ← stringBody (c.advance quote) quote
  let cooked := unicodeText codePoints
  let key :=
    if codePoints.any isSurrogate then "s16:" ++ codePointList codePoints
    else "s:" ++ cooked
  return ({ key := some key, raw := some (c.slice stop), value := some (.string cooked) }, stop)

private partial def templateBody (c : Cursor) (codePoints : Option (List Nat) := some []) :
    Except String (Option (List Nat) × Cursor × Bool) := do
  let some ch := c.peek | c.fail "unterminated template literal"
  if ch == '`' then return (codePoints.map List.reverse, c, true)
  else if c.startsWith "${" then return (codePoints.map List.reverse, c, false)
  else
    let next := c.advance ch
    if ch == '\\' then
      match escape next with
      | .ok (cp, stop) => templateBody stop (codePoints.map (pushEscape cp))
      | .error _ => templateBody next none
    else if ch == '\r' then
      templateBody (if next.peek == some '\n' then next.skipAscii else next)
        (codePoints.map (10 :: ·))
    else templateBody next (codePoints.map (pushCodePoint ch.toNat))

/-- Scan a template quasi immediately after a backtick or an interpolation's closing brace.
    The cursor returned by this function is immediately after the following `${` or closing backtick. -/
def scanTemplate (c : Cursor) : Except String (Token × Cursor) := do
  let (codePoints, endOfText, tail) ← templateBody c
  let cookedWellFormed := !(codePoints.any (·.any isSurrogate))
  let quasi : ESTree.TemplateElement := {
    raw := ((c.slice endOfText).replace "\r\n" "\n").replace "\r" "\n"
    cooked := codePoints.map (if cookedWellFormed then unicodeText else codePointList)
    tail
    cookedWellFormed
  }
  let stop := endOfText.skipAscii (if tail then 1 else 2)
  return (token c endOfText (.quasi quasi) false, stop)

private def isDigitIn (base : Nat) (ch : Char) : Bool :=
  (CoreJS.Num.digitValue ch).any (· < base)

private partial def numeralDigits (c : Cursor) (base : Nat) (seenDigit : Bool := false) :
    Except String (Cursor × Bool) :=
  match c.peek with
  | some '_' =>
    let next := c.skipAscii
    if seenDigit && next.peek.any (isDigitIn base) then numeralDigits next base false
    else c.fail "numeric separator must be between digits"
  | some ch =>
    if isDigitIn base ch then numeralDigits c.skipAscii base true
    else return (c, seenDigit)
  | none => return (c, seenDigit)

private def requireDigits (c : Cursor) (base : Nat) : Except String Cursor := do
  let (stop, seenDigit) ← numeralDigits c base
  if seenDigit then return stop
  else c.fail "expected digits in numeric literal"

private def decimal (c : Cursor) : Except String (Cursor × Bool) := do
  let whole ←
    if c.peek == some '0' then
      let next := c.skipAscii
      if next.peek.any (fun ch => ch.isDigit || ch == '_') then c.fail "leading zero in decimal literal"
      else pure next
    else if c.peek == some '.' then pure c
    else requireDigits c 10
  let hasDot := whole.peek == some '.'
  let fraction ←
    if hasDot then
      if whole.byteOffset == c.byteOffset then requireDigits whole.skipAscii 10
      else (·.1) <$> numeralDigits whole.skipAscii 10
    else pure whole
  if fraction.peek.any (fun ch => ch == 'e' || ch == 'E') then
    let exponent := fraction.skipAscii
    let exponent := if exponent.peek.any (fun ch => ch == '+' || ch == '-') then exponent.skipAscii else exponent
    return (← requireDigits exponent 10, false)
  else return (fraction, !hasDot)

private def numberValue (key : String) : ESTree.LiteralValue :=
  if key == "Infinity" then .string key
  else
    match Lean.Json.parse key with
    | .ok (.num n) => .number n
    | _ => .string key

private def numericLiteral (c : Cursor) : Except String (ESTree.Literal × Cursor) := do
  let base := if c.peek == some '0' then
    match c.skipAscii.peek with
    | some 'x' | some 'X' => 16
    | some 'o' | some 'O' => 8
    | some 'b' | some 'B' => 2
    | _ => 10
    else 10
  let (numberEnd, integral) ← if base == 10 then decimal c else
    pure (← requireDigits (c.skipAscii 2) base, true)
  let bigint := integral && numberEnd.peek == some 'n'
  let stop := if bigint then numberEnd.skipAscii else numberEnd
  if stop.peek.any (fun ch => Unicode.isIdStart ch || ch.isDigit || ch == '\\') then
    stop.fail "unexpected character after numeric literal"
  else
    let raw := c.slice stop
    let clean := (c.slice numberEnd).replace "_" ""
    if bigint then
      let digits := if base == 10 then clean.toList else clean.toList.drop 2
      let some value := CoreJS.Num.natOf base digits | c.fail "invalid BigInt literal"
      let text := toString value
      return ({ key := some ("bi:" ++ text), raw := some raw, value := some (.string text), bigint := some text }, stop)
    else
      let key := CoreJS.Num.toString (CoreJS.Num.ofString clean)
      return ({ key := some ("n:" ++ key), raw := some raw, value := some (numberValue key) }, stop)

private partial def regexpBody (c : Cursor) (inClass := false) (escaped := false) : Except String Cursor := do
  let some ch := c.peek | c.fail "unterminated regular expression"
  if isLineTerminator ch then c.fail "line break in regular expression"
  else if escaped then regexpBody (c.advance ch) inClass false
  else if ch == '/' && !inClass then return c
  else if ch == '\\' then regexpBody c.skipAscii inClass true
  else if ch == '[' then regexpBody c.skipAscii true false
  else if ch == ']' then regexpBody c.skipAscii false false
  else regexpBody (c.advance ch) inClass false

private partial def regexpFlags (c : Cursor) (flags := "") : Except String (String × Cursor) :=
  match c.peek with
  | some ch =>
    if Unicode.isIdContinue ch || ch == '\\' then
      if !("dgimsuvy".contains ch) || flags.contains ch then c.fail "invalid regular expression flag"
      else if (ch == 'u' && flags.contains 'v') || (ch == 'v' && flags.contains 'u') then
        c.fail "regular expression flags u and v are mutually exclusive"
      else regexpFlags c.skipAscii (flags.push ch)
    else return (flags, c)
  | none => return (flags, c)

private def regexpLiteral (c : Cursor) : Except String (ESTree.Literal × Cursor) := do
  let start := c.skipAscii
  let bodyEnd ← regexpBody start
  let pattern := start.slice bodyEnd
  let (flags, stop) ← regexpFlags bodyEnd.skipAscii
  match RegExp.validate pattern flags with
  | .error message => c.fail message
  | .ok () => pure ()
  let lit : ESTree.Literal := {
    key := some ("r:" ++ pattern ++ "/" ++ flags)
    raw := some (c.slice stop)
    regex := some ⟨pattern, flags⟩
    value := some .null
  }
  return (lit, stop)

private def punctuation (c : Cursor) (ch : Char) : Option String := do
  let candidates : List String := match ch with
    | '.' => ["..."]
    | '=' => ["===", "==", "=>"]
    | '!' => ["!==", "!="]
    | '<' => ["<<=", "<<", "<="]
    | '>' => [">>>=", ">>>", ">>=", ">>", ">="]
    | '+' => ["++", "+="]
    | '-' => ["--", "-="]
    | '*' => ["**=", "**", "*="]
    | '/' => ["/="]
    | '%' => ["%="]
    | '&' => ["&&=", "&&", "&="]
    | '|' => ["||=", "||", "|="]
    | '^' => ["^="]
    | '?' => ["??=", "??", "?."]
    | _ => []
  let accept (s : String) : Bool :=
    c.startsWith s && (s != "?." || !((c.skipAscii 2).peek.any Char.isDigit))
  match candidates.find? accept with
  | some s => some s
  | none =>
    if "{}()[]<>.,;:+-*/%&|^!~=?`".contains ch then some (String.singleton ch)
    else none

/-- Read one ECMAScript module token. The parser supplies the lexical goal for a slash.
    Template quasi scanning is separate because no trivia is skipped inside a template. -/
def scan (c : Cursor) (allowRegExp : Bool) : Except String (Token × Cursor) := do
  let (start, lineBreak) ← skipTrivia c
  let some ch := start.peek | return (token start start .eof lineBreak, start)
  let finish (kind : TokenKind) (stop : Cursor) (escaped := false) : Token × Cursor :=
    (token start stop kind lineBreak escaped, stop)
  if ch == '"' || ch == '\'' then
    let (lit, stop) ← stringLiteral start ch
    return finish (.literal lit) stop
  else if ch.isDigit || (ch == '.' && start.skipAscii.peek.any Char.isDigit) then
    let (lit, stop) ← numericLiteral start
    return finish (.literal lit) stop
  else if ch == '/' && allowRegExp then
    let (lit, stop) ← regexpLiteral start
    return finish (.literal lit) stop
  else if ch == '#' || ch == '\\' || Unicode.isIdStart ch then
    let (word, stop, escaped) ← identifier (if ch == '#' then start.skipAscii else start)
    return finish (if ch == '#' then .privateName word else .word word) stop escaped
  else
    let some punct := punctuation start ch | start.fail s!"unexpected character {repr ch}"
    return finish (.punct punct) (start.skipAscii punct.utf8ByteSize)

end NativeJs

end
