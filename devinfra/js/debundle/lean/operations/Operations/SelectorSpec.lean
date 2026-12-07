import Lean.Data.Json

/-!
# Authored Debundle spec input

This is a small, fail-closed YAML reader for the subset used by Debundle's
authoring files. It keeps generic YAML values so that callers can retain
metadata they do not interpret, and gives typed access to module selectors,
declared imports, chunk roots, and import order. It is not a general YAML
implementation: anchors, aliases, tags, and unsupported selector fields are
rejected. Flow collections may span lines and use YAML's folded flow whitespace.
-/

open Lean (Json)

namespace EsmSplit.Approaches.Operations.AuthoredSpec

private def asciiLower (value : String) : String :=
  String.ofList (value.toList.map fun char =>
    if 'A' ≤ char && char ≤ 'Z' then Char.ofNat (char.toNat + 32) else char)

/-- Match Rust's `ModulePath::parse`: module identities are ASCII lowercase,
relative slash-separated paths, with surrounding slashes trimmed. -/
def canonicalModulePath (raw : String) : Except String String := do
  if raw.toList.contains '\\' then
    throw s!"not a valid relative module path: {repr raw}"
  let trimmed := raw.toList.dropWhile (· == '/') |>.reverse.dropWhile (· == '/') |>.reverse
  let normalized := asciiLower (String.ofList trimmed)
  if normalized.isEmpty || (normalized.splitOn "/").any fun part =>
      part.isEmpty || part == "." || part == ".." then
    throw s!"not a valid relative module path: {repr raw}"
  pure normalized

inductive Yaml where
  | scalar (value : String)
  | sequence (values : Array Yaml)
  | mapping (values : Array (String × Yaml))
  deriving Repr, Inhabited, BEq

namespace Yaml

private def spaces : List Char → List Char
  | c :: rest => if c == ' ' || c == '\t' then spaces rest else c :: rest
  | [] => []

private def trim (value : String) : String := value.trimAscii.toString

private def countIndent (line : String) : Nat :=
  (line.toList.takeWhile (· == ' ')).length

private def dropChars (value : String) (count : Nat) : String :=
  String.ofList (value.toList.drop count)

private def isSequenceEntry (line : String) (indent : Nat) : Bool :=
  let body := dropChars line indent
  body == "-" || body.startsWith "- " || body.startsWith "-\t"

private def stripCarriageReturn (value : String) : String :=
  match value.toList.reverse with
  | '\r' :: rest => String.ofList rest.reverse
  | _ => value

private def linesOf (source : String) : Array String :=
  let lines := (source.splitOn "\n").map stripCarriageReturn
  let lines := if source.endsWith "\n" then lines.dropLast else lines
  lines.toArray

private def ignorable (line : String) : Bool :=
  let body := trim line
  body.isEmpty || body.startsWith "#"

private partial def skipIgnorable (lines : Array String) (index : Nat) : Nat :=
  if index < lines.size && ignorable lines[index]! then
    skipIgnorable lines (index + 1)
  else index

private def lineError (lines : Array String) (index : Nat) (message : String) : String :=
  s!"YAML line {index + 1}: {message}: {repr (lines[index]?.getD "<end of input>")}"

private def stripComment (value : String) : String := Id.run do
  let mut quote : Option Char := none
  let mut escaped := false
  let mut singleEscaped := false
  let mut result : List Char := []
  let chars := value.toList
  for (char, index) in chars.zipIdx do
    match quote with
    | some '"' =>
      if escaped then escaped := false
      else if char == '\\' then escaped := true
      else if char == '"' then quote := none
    | some '\'' =>
      if singleEscaped then singleEscaped := false
      else if char == '\'' then
        if chars[index + 1]?.getD '\u0000' == '\'' then singleEscaped := true
        else quote := none
    | _ =>
      if char == '"' || char == '\'' then quote := some char
      else if char == '#' && (index == 0 || chars[index - 1]! == ' ' || chars[index - 1]! == '\t') then
        break
    result := char :: result
  return String.ofList result.reverse

private def splitPair (line : String) : Option (String × String) := Id.run do
  let chars := line.toList.toArray
  let mut quote : Option Char := none
  let mut escaped := false
  let mut singleEscaped := false
  let mut depth := 0
  for index in [:chars.size] do
    let char := chars[index]!
    match quote with
    | some '"' =>
      if escaped then escaped := false
      else if char == '\\' then escaped := true
      else if char == '"' then quote := none
    | some '\'' =>
      if singleEscaped then singleEscaped := false
      else if char == '\'' then
        if chars[index + 1]?.getD '\u0000' == '\'' then singleEscaped := true
        else quote := none
    | _ =>
      if char == '"' || char == '\'' then quote := some char
      else if char == '[' || char == '{' then depth := depth + 1
      else if char == ']' || char == '}' then depth := depth - 1
      else if char == ':' && depth == 0 &&
          (index + 1 == chars.size || chars[index + 1]! == ' ' || chars[index + 1]! == '\t') then
        let key := trim (String.ofList (chars.toList.take index))
        let value := String.ofList (chars.toList.drop (index + 1))
        return some (key, value)
  return none

private inductive QuotedError where
  | unterminatedDouble
  | unterminatedSingle
  | invalid (reason : String)

private def QuotedError.message : QuotedError → String
  | .unterminatedDouble => "unterminated double-quoted scalar"
  | .unterminatedSingle => "unterminated single-quoted scalar"
  | .invalid reason => reason

private def parseQuoted (value : String) : Except QuotedError (String × String) := do
  let chars := value.toList
  match chars with
  | '"' :: rest =>
    let rec takeDouble : List Char → List Char → Bool → Except QuotedError (String × List Char)
      | [], _, _ => throw .unterminatedDouble
      | char :: tail, accumulated, escaped =>
        if escaped then takeDouble tail (char :: accumulated) false
        else if char == '\\' then takeDouble tail (char :: accumulated) true
        else if char == '"' then
          let escaped := accumulated.reverse.flatMap fun char =>
            match char with
            | '\n' => ['\\', 'n']
            | '\r' => ['\\', 'r']
            | '\t' => ['\\', 't']
            | _ => [char]
          let raw := String.ofList ('"' :: escaped ++ ['"'])
          match Json.parse raw with
          | .ok (.str result) => pure (result, tail)
          | .ok _ => throw (.invalid "double-quoted scalar did not parse as a string")
          | .error why => throw (.invalid s!"invalid double-quoted scalar: {why}")
        else takeDouble tail (char :: accumulated) false
    let (decoded, remaining) ← takeDouble rest [] false
    pure (decoded, String.ofList remaining)
  | '\'' :: rest =>
    let rec takeSingle : List Char → List Char → Except QuotedError (String × List Char)
      | [], _ => throw .unterminatedSingle
      | '\'' :: '\'' :: tail, accumulated => takeSingle tail ('\'' :: accumulated)
      | '\'' :: tail, accumulated => pure (String.ofList accumulated.reverse, tail)
      | char :: tail, accumulated => takeSingle tail (char :: accumulated)
    let (decoded, remaining) ← takeSingle rest []
    pure (decoded, String.ofList remaining)
  | _ => throw (.invalid "expected a quoted scalar")

private partial def parseFlowValue (chars : List Char) : Except String (Yaml × List Char) := do
  let chars := spaces chars
  match chars with
  | '[' :: rest => parseFlowSequence rest #[]
  | '{' :: rest => parseFlowMapping rest #[]
  | '"' :: _ | '\'' :: _ =>
    let (value, remaining) ← (parseQuoted (String.ofList chars)).mapError QuotedError.message
    pure (.scalar value, remaining.toList)
  | _ => parseFlowPlain chars
where
  parseFlowPlain (chars : List Char) : Except String (Yaml × List Char) := do
    let token := chars.takeWhile fun char => char != ',' && char != ']' && char != '}'
    let rest := chars.drop token.length
    let value := trim (String.ofList token)
    if value.isEmpty then throw "empty flow scalar"
    pure (.scalar value, rest)

  parseFlowSequence (chars : List Char) (items : Array Yaml) : Except String (Yaml × List Char) := do
    let chars := spaces chars
    match chars with
    | ']' :: rest => pure (.sequence items, rest)
    | _ =>
      let (item, rest) ← parseFlowValue chars
      match spaces rest with
      | ',' :: rest => parseFlowSequence rest (items.push item)
      | ']' :: rest => pure (.sequence (items.push item), rest)
      | _ => throw "expected `,` or `]` in flow sequence"

  parseFlowMapping (chars : List Char) (items : Array (String × Yaml)) : Except String (Yaml × List Char) := do
    let chars := spaces chars
    match chars with
    | '}' :: rest => pure (.mapping items, rest)
    | _ =>
      let (key, rest) ← parseFlowKey chars
      let rest := spaces rest
      let ':' :: rest := rest | throw "expected `:` after flow mapping key"
      let (value, rest) ← parseFlowValue rest
      if items.any (·.1 == key) then throw ("duplicate YAML key " ++ reprStr key)
      match spaces rest with
      | ',' :: rest => parseFlowMapping rest (items.push (key, value))
      | '}' :: rest => pure (.mapping (items.push (key, value)), rest)
      | _ => throw "expected `,` or `}` in flow mapping"

  parseFlowKey (chars : List Char) : Except String (String × List Char) := do
    match spaces chars with
    | '"' :: _ | '\'' :: _ => do
      let (key, remaining) ← (parseQuoted (String.ofList (spaces chars))).mapError QuotedError.message
      pure (key, remaining.toList)
    | rest =>
      let key := rest.takeWhile (· != ':')
      let value := trim (String.ofList key)
      if value.isEmpty then throw "empty flow mapping key"
      pure (value, rest.drop key.length)

private def parseInline (raw : String) : Except String Yaml := do
  let value := trim (stripComment raw)
  if value.startsWith "[" || value.startsWith "{" then
    let (parsed, rest) ← parseFlowValue value.toList
    if !(trim (String.ofList rest)).isEmpty then throw "trailing text after flow collection"
    pure parsed
  else if value.startsWith "\"" || value.startsWith "'" then
    let (parsed, rest) ← (parseQuoted value).mapError QuotedError.message
    if !(trim rest).isEmpty then throw "trailing text after quoted scalar"
    pure (.scalar parsed)
  else if value.startsWith "&" || value.startsWith "*" || value.startsWith "!" then
    throw "YAML anchors, aliases, and tags are unsupported"
  else pure (.scalar value)

private structure FlowScanState where
  closers : List Char := []
  quote : Option Char := none
  escaped : Bool := false

/-- Scan one physical line of an open flow collection. This only finds the
collection boundary and removes YAML comments; `parseFlowValue` remains the
single parser for flow values. Quote state crosses physical lines so comment
markers and closing delimiters inside quoted scalars remain data. -/
private def scanFlowLine (raw : String) (initial : FlowScanState) :
    FlowScanState × String × Bool := Id.run do
  let chars := raw.toList.toArray
  let mut state := initial
  let mut result : List Char := []
  let mut index := 0
  let mut comment := false
  let mut complete := false
  while index < chars.size && !comment do
    let char := chars[index]!
    let next := chars[index + 1]?.getD '\u0000'
    if complete then
      result := char :: result
    else
      match state.quote with
      | some '"' =>
        result := char :: result
        if state.escaped then state := { state with escaped := false }
        else if char == '\\' then state := { state with escaped := true }
        else if char == '"' then state := { state with quote := none }
      | some '\'' =>
        result := char :: result
        if char == '\'' then
          if next == '\'' then
            result := next :: result
            index := index + 1
          else state := { state with quote := none }
      | _ =>
        if char == '#' && (index == 0 || chars[index - 1]! == ' ' || chars[index - 1]! == '\t') then
          comment := true
        else
          result := char :: result
          if char == '"' || char == '\'' then
            state := { state with quote := some char, escaped := false }
          else if char == '[' then
            state := { state with closers := ']' :: state.closers }
          else if char == '{' then
            state := { state with closers := '}' :: state.closers }
          else if (char == ']' || char == '}') && state.closers.head? == some char then
            let closers := state.closers.tail!
            state := { state with closers }
            complete := closers.isEmpty
    index := index + 1
  return (state, String.ofList result.reverse, complete)

/-- Read a flow collection starting on this line, folding its continuation
lines with YAML's flow whitespace rule. The result goes through the existing
inline/flow parser, so nested collection and scalar validation stay shared. -/
private def parseFlowContinuation (lines : Array String) (start : Nat) (raw : String) :
    Except String (Yaml × Nat) := do
  let (initialState, initialText, initialComplete) := scanFlowLine raw {}
  let mut state := initialState
  let mut value := trim initialText
  let mut complete := initialComplete
  let mut previousQuotedBlank := false
  let mut index := start
  while !complete do
    if index >= lines.size then
      throw (lineError lines (index - 1) "unterminated multiline flow collection")
    let wasQuoted := state.quote.isSome
    let (nextState, lineText, lineComplete) := scanFlowLine lines[index]! state
    let text := trim lineText
    if wasQuoted && text.isEmpty && (trim lines[index]!).isEmpty then
      value := value ++ "\n"
      previousQuotedBlank := true
    else
      value := value ++ (if previousQuotedBlank then "" else " ") ++ text
      previousQuotedBlank := false
    state := nextState
    complete := lineComplete
    index := index + 1
  let parsed ← (parseInline value).mapError (lineError lines (index - 1))
  return (parsed, index)

private def parseQuotedContinuation
    (lines : Array String) (start parentIndent : Nat) (raw : String) : Except String (Yaml × Nat) := do
  let mut value := raw
  let mut index := start
  while true do
    match parseQuoted value with
    | .ok _ => return (← parseInline value, index)
    | .error (.invalid reason) => throw reason
    | .error .unterminatedDouble | .error .unterminatedSingle =>
      if index >= lines.size then
        throw "unterminated multiline quoted scalar"
      let line := lines[index]!
      if !((trim line).isEmpty) && countIndent line <= parentIndent then
        throw (lineError lines index "unterminated multiline quoted scalar")
      value := value ++ " " ++ trim line
      index := index + 1
  throw "unreachable quoted scalar parser state"

private def parsePlainContinuation
    (lines : Array String) (start parentIndent : Nat) (raw : String) : Except String (Yaml × Nat) := do
  let mut value := raw
  let mut index := start
  while index < lines.size do
    let line := lines[index]!
    if (trim line).isEmpty || (trim line).startsWith "#" then
      index := index + 1
    else if countIndent line > parentIndent then
      value := value ++ " " ++ trim line
      index := index + 1
    else break
  pure (← parseInline value, index)

private def blockMarker (raw : String) : Option (Char × Char × Option Nat) := Id.run do
  let value := trim (stripComment raw)
  let chars := value.toList
  let some style := chars.head? | return none
  if style != '|' && style != '>' then return none
  let rest := chars.drop 1
  let indent := rest.find? Char.isDigit
  let chomp := rest.find? (fun char => char == '+' || char == '-')
  let valid := rest.all fun char => Char.isDigit char || char == '+' || char == '-'
  if !valid || (rest.filter Char.isDigit).length > 1 || (rest.filter (fun c => c == '+' || c == '-')).length > 1 then
    return none
  return some (style, chomp.getD '\u0000', indent.map Char.toNat |>.map (· - '0'.toNat))

private def trailingNewlines (value : String) : (String × Nat) :=
  let chars := value.toList.reverse
  let count := chars.takeWhile (· == '\n') |>.length
  (String.ofList (chars.drop count).reverse, count)

private def foldLines : List String → String
  | [] => ""
  | first :: rest => Id.run do
    let mut result := first
    let mut previousEmpty := first.isEmpty
    for line in rest do
      result := result ++ (if previousEmpty || line.isEmpty then "\n" else " ") ++ line
      previousEmpty := line.isEmpty
    return result

private def blockValue (style chomp : Char) (body : List String) : String :=
  if body.isEmpty then ""
  else
    let content := if style == '>' then foldLines body else String.intercalate "\n" body
    let withEnding := content ++ "\n"
    let (withoutEnding, endings) := trailingNewlines withEnding
    if chomp == '-' then withoutEnding
    else if chomp == '+' then withEnding
    else if endings > 0 then withoutEnding ++ "\n" else withoutEnding

private partial def parseBlock
    (lines : Array String) (start indent : Nat) : Except String (Yaml × Nat) := do
  let start := skipIgnorable lines start
  if start >= lines.size then throw "expected a nested YAML value"
  let actualIndent := countIndent lines[start]!
  if actualIndent != indent then throw (lineError lines start s!"expected indentation {indent}, found {actualIndent}")
  let body := dropChars lines[start]! indent
  if body == "-" || body.startsWith "- " || body.startsWith "-\t" then
    parseSequence lines start indent #[]
  else if (splitPair body).isSome then
    parseMapping lines start indent #[]
  else
    if body.startsWith "[" || body.startsWith "{" then
      parseFlowContinuation lines (start + 1) body
        |>.mapError (lineError lines start)
    else
      let value ← parseInline body |>.mapError (lineError lines start)
      pure (value, start + 1)
where
  parseMapping (lines : Array String) (index indent : Nat) (items : Array (String × Yaml)) :
      Except String (Yaml × Nat) := do
    let index := skipIgnorable lines index
    if index >= lines.size then pure (.mapping items, index)
    else
      let line := lines[index]!
      let currentIndent := countIndent line
      if currentIndent < indent then pure (.mapping items, index)
      else if currentIndent > indent then throw (lineError lines index "unexpected indentation")
      else
        let body := dropChars line indent
        if body == "-" || body.startsWith "- " || body.startsWith "-\t" then
          throw (lineError lines index "mixed mapping and sequence entries")
        let some (rawKey, rawValue) := splitPair (stripComment body)
          | throw (lineError lines index "expected `key: value`")
        let key ← parseKey rawKey |>.mapError (lineError lines index)
        if items.any (·.1 == key) then throw (lineError lines index ("duplicate YAML key " ++ reprStr key))
        let (value, next) ← parsePairValue lines (index + 1) indent rawValue
          |>.mapError (lineError lines index)
        parseMapping lines next indent (items.push (key, value))

  parseSequence (lines : Array String) (index indent : Nat) (items : Array Yaml) :
      Except String (Yaml × Nat) := do
    let index := skipIgnorable lines index
    if index >= lines.size then pure (.sequence items, index)
    else
      let line := lines[index]!
      let currentIndent := countIndent line
      if currentIndent < indent then pure (.sequence items, index)
      else if currentIndent > indent then throw (lineError lines index "unexpected indentation in sequence")
      else
        let body := dropChars line indent
        if !(body == "-" || body.startsWith "- " || body.startsWith "-\t") then
          pure (.sequence items, index)
        else
          let rest := trim (dropChars body 1)
          if rest.isEmpty then
            let nested := skipIgnorable lines (index + 1)
            if nested < lines.size && countIndent lines[nested]! > indent then
              let nestedIndent := countIndent lines[nested]!
              let (value, next) ← parseBlock lines nested nestedIndent
              parseSequence lines next indent (items.push value)
            else parseSequence lines (index + 1) indent (items.push (.scalar ""))
          else if let some (rawKey, rawValue) := splitPair (stripComment rest) then
            let key ← parseKey rawKey |>.mapError (lineError lines index)
            let keyIndent := indent + 2
            let (firstValue, afterFirst) ←
              (parsePairValue lines (index + 1) keyIndent rawValue).mapError (lineError lines index)
            let mut fields := #[(key, firstValue)]
            let next := skipIgnorable lines afterFirst
            let (more, afterFields) ←
              if next < lines.size && countIndent lines[next]! == keyIndent &&
                  !(dropChars lines[next]! keyIndent).startsWith "-" then
                let (.mapping more, finalIndex) ← parseMapping lines next keyIndent #[]
                  | throw (lineError lines next "expected mapping fields after sequence item")
                pure (more, finalIndex)
              else pure (#[], afterFirst)
            for pair in more do
              if fields.any (·.1 == pair.1) then
                throw (lineError lines next ("duplicate YAML key " ++ reprStr pair.1))
              fields := fields.push pair
            parseSequence lines afterFields indent (items.push (.mapping fields))
          else
            if rest.startsWith "[" || rest.startsWith "{" then
              let (value, next) ← parseFlowContinuation lines (index + 1) rest
                |>.mapError (lineError lines index)
              parseSequence lines next indent (items.push value)
            else
              let value ← parseInline rest |>.mapError (lineError lines index)
              parseSequence lines (index + 1) indent (items.push value)

  parsePairValue (lines : Array String) (afterLine parentIndent : Nat) (raw : String) :
      Except String (Yaml × Nat) := do
    match blockMarker raw with
    | some (style, chomp, explicitIndent) => parseBlockScalar lines afterLine parentIndent style chomp explicitIndent
    | none =>
      let raw := trim (stripComment raw)
      if !raw.isEmpty then
        if raw.startsWith "\"" || raw.startsWith "'" then
          parseQuotedContinuation lines afterLine parentIndent raw
        else if raw.startsWith "[" || raw.startsWith "{" then
          parseFlowContinuation lines afterLine raw
        else parsePlainContinuation lines afterLine parentIndent raw
      else
        let nested := skipIgnorable lines afterLine
        if nested < lines.size then
          let nestedIndent := countIndent lines[nested]!
          if nestedIndent > parentIndent then
            parseBlock lines nested nestedIndent
          else if nestedIndent == parentIndent && isSequenceEntry lines[nested]! parentIndent then
            /- YAML permits an indentless sequence as a mapping value. The
               generated Excalidraw config emits `import_order` this way. -/
            parseBlock lines nested parentIndent
          else pure (.scalar "", nested)
        else pure (.scalar "", nested)

  parseBlockScalar (lines : Array String) (start parentIndent : Nat) (style chomp : Char)
      (explicitIndent : Option Nat) : Except String (Yaml × Nat) := do
    let mut index := start
    let mut body : Array (Nat × String) := #[]
    let mut inferredIndent : Option Nat := none
    while index < lines.size do
      let line := lines[index]!
      let indent := countIndent line
      if trim line |>.isEmpty then
        body := body.push (indent, "")
        index := index + 1
      else if indent <= parentIndent then break
      else
        inferredIndent := some (min (inferredIndent.getD indent) indent)
        body := body.push (indent, line)
        index := index + 1
    let base := explicitIndent.map (parentIndent + ·) |>.getD (inferredIndent.getD (parentIndent + 1))
    if body.any (fun (indent, line) => !line.isEmpty && indent < base) then
      throw (lineError lines start "block scalar line is less indented than its indicator")
    let text := body.toList.map fun (_, line) => if line.isEmpty then "" else dropChars line base
    pure (.scalar (blockValue style chomp text), index)

  parseKey (raw : String) : Except String String := do
    let raw := trim (stripComment raw)
    if raw.startsWith "\"" || raw.startsWith "'" then
      let (key, rest) ← (parseQuoted raw).mapError QuotedError.message
      if !(trim rest).isEmpty then throw "trailing text after quoted YAML key"
      pure key
    else if raw.isEmpty || raw.startsWith "[" || raw.startsWith "{" then
      throw "mapping key must be a scalar string"
    else pure raw

def parse (source : String) : Except String Yaml := do
  let lines := linesOf source
  let start := skipIgnorable lines 0
  if start >= lines.size then throw "expected a nonempty YAML document"
  let indent := countIndent lines[start]!
  let (value, next) ← parseBlock lines start indent
  let next := skipIgnorable lines next
  if next != lines.size then throw (lineError lines next "multiple YAML documents or trailing content are unsupported")
  pure value

def entries : Yaml → Except String (Array (String × Yaml))
  | .mapping values => pure values
  | _ => throw "expected a YAML mapping"

def values : Yaml → Except String (Array Yaml)
  | .sequence values => pure values
  | _ => throw "expected a YAML sequence"

def valuesOrEmpty : Yaml → Except String (Array Yaml)
  | .scalar "" | .scalar "null" | .scalar "~" => pure #[]
  | value => values value

def string : Yaml → Except String String
  | .scalar value => pure value
  | _ => throw "expected a YAML string scalar"

def find (value : Yaml) (key : String) : Except String Yaml := do
  let fields ← entries value
  match fields.find? (·.1 == key) with
  | some (_, field) => pure field
  | none => throw ("missing YAML field " ++ reprStr key)

def find? (value : Yaml) (key : String) : Except String (Option Yaml) := do
  let fields ← entries value
  pure ((fields.find? (·.1 == key)).map (·.2))

def getString (value : Yaml) (key : String) : Except String String := do
  string (← find value key)

def strings (value : Yaml) : Except String (Array String) := do
  (← values value).mapM string

end Yaml

inductive BindingKind where
  | variable_declarator
  | function_declaration
  | class_declaration
  | import_specifier
  deriving Repr, Inhabited, BEq

namespace BindingKind

def parse (raw : String) : Except String BindingKind :=
  match raw with
  | "variable_declarator" => .ok .variable_declarator
  | "function_declaration" => .ok .function_declaration
  | "class_declaration" => .ok .class_declaration
  | "import_specifier" => .ok .import_specifier
  | _ => .error s!"unsupported binding kind {reprStr raw}"

end BindingKind

structure BindingSelector where
  name : String
  kind : Option BindingKind := none
  deriving Repr, Inhabited, BEq

structure Member where
  name : Option String
  binding : BindingSelector
  deriving Repr, Inhabited, BEq

inductive SourceBinding where
  | local (name : String)
  | detailed (localName : String) (name : Option String)
  deriving Repr, Inhabited, BEq

structure SourceBindings where
  first : SourceBinding
  rest : Array SourceBinding
  deriving Repr, Inhabited, BEq

def SourceBindings.toArray (bindings : SourceBindings) : Array SourceBinding :=
  #[bindings.first] ++ bindings.rest

structure NoReentryCall where
  callbackArguments : Array Nat
  deriving Repr, Inhabited, BEq

inductive SourceMatchKind where
  | bindings (bindings : SourceBindings)
  | claimStatement (exact : Bool) (noReentryCall : Option NoReentryCall) (comment : Option String)
  deriving Repr, Inhabited, BEq

structure SourceMatch where
  matchSource : String
  kind : SourceMatchKind
  note : Option String := none
  deriving Repr, Inhabited, BEq

inductive DeclaredImport where
  | module (path : String)
  | chunk (id : String)
  | qualified (id path : String)
  deriving Repr, Inhabited, BEq

/-- Claim the remaining executable units of a pinned source interval after
structural selectors have resolved. The expected ordinals pin coverage as
well as count. -/
structure ResidualInterval where
  sourceSha256 : String
  start : Nat
  endExclusive : Nat
  expectedUnits : Array Nat
  deriving Repr, Inhabited, BEq

structure Module where
  members : Array Member := #[]
  sourceMatches : Array SourceMatch := #[]
  annotations : Yaml := .mapping #[]
  imports : Option (Array DeclaredImport) := none
  residualInterval : Option ResidualInterval := none
  comment : Option String := none
  note : Option String := none
  deriving Repr, Inhabited, BEq

private def knownKeys (value : Yaml) (context : String) (allowed : List String) : Except String Unit := do
  for (key, _) in (← Yaml.entries value) do
    unless allowed.contains key do throw (s!"{context}: unsupported field " ++ reprStr key)

private def optionalString (value : Yaml) (key : String) : Except String (Option String) := do
  match ← Yaml.find? value key with
  | none => pure none
  | some field => some <$> Yaml.string field

private def optionalBool (value : Yaml) (key : String) (default : Bool) : Except String Bool := do
  match ← Yaml.find? value key with
  | none => pure default
  | some (.scalar "true") => pure true
  | some (.scalar "false") => pure false
  | some _ => throw s!"{key}: expected `true` or `false`"

private def validateOptionalEnum (value : Yaml) (key : String) (allowed : List String) : Except String Unit := do
  match ← Yaml.find? value key with
  | none => pure ()
  | some raw =>
    let spelling ← Yaml.string raw
    unless allowed.contains spelling do
      throw s!"{key}: unsupported value {reprStr spelling}"

private def validateAnnotations (value : Yaml) : Except String Unit := do
  for (_, annotation) in (← Yaml.entries value) do
    knownKeys annotation "annotations[]"
      ["retained_record_factory", "purity", "initializer_purity", "initializer_binding_effects",
        "initializer_external_effects", "effect", "pure_members", "no_sync_callback_members",
        "comment", "note"]
    let _retainedRecordFactory ← optionalBool annotation "retained_record_factory" false
    validateOptionalEnum annotation "purity" ["default", "pure", "pure_new"]
    validateOptionalEnum annotation "initializer_purity" ["default", "pure"]
    validateOptionalEnum annotation "initializer_binding_effects" ["source_only"]
    validateOptionalEnum annotation "initializer_external_effects" ["isolated", "private_metadata"]
    validateOptionalEnum annotation "effect"
      ["default", "typescript_decorate_helper", "typescript_metadata_decorate_helper",
        "typescript_metadata_decorate_helper_with_member_decorators",
        "typescript_metadata_decorate_helper_three_args"]
    for key in ["pure_members", "no_sync_callback_members"] do
      match ← Yaml.find? annotation key with
      | none => pure ()
      | some names =>
        let _members ← (← Yaml.valuesOrEmpty names).mapM Yaml.string
    let _comment ← optionalString annotation "comment"
    let _note ← optionalString annotation "note"

private def parseMember (value : Yaml) : Except String Member := do
  knownKeys value "members[]" ["name", "selector"]
  let exportName ← optionalString value "name"
  let selector ← Yaml.find value "selector"
  knownKeys selector "members[].selector" ["binding"]
  let binding ← Yaml.find selector "binding"
  knownKeys binding "members[].selector.binding" ["name", "kind"]
  let bindingName ← Yaml.getString binding "name"
  let kind ← match ← optionalString binding "kind" with
    | none => pure none
    | some raw =>
      some <$> (BindingKind.parse raw).mapError fun error =>
        s!"members[].selector.binding.kind: {error}"
  let selector : BindingSelector := { name := bindingName, kind := kind }
  pure { name := exportName, binding := selector }

private def parseSourceBinding (value : Yaml) : Except String SourceBinding := do
  match value with
  | .scalar name => pure (.local name)
  | .mapping _ =>
    knownKeys value "source_matches[].bindings[]" ["local", "name"]
    let localName ← Yaml.getString value "local"
    let name ← optionalString value "name"
    pure (.detailed localName name)
  | _ => throw "source_matches[].bindings[]: expected a string or mapping"

private def parseNoReentry (value : Yaml) : Except String NoReentryCall := do
  knownKeys value "no_reentry_call" ["callback_arguments"]
  let raw ← Yaml.find value "callback_arguments"
  let args ← Yaml.values raw
  if args.isEmpty then throw "no_reentry_call.callback_arguments must be nonempty"
  let args ← args.mapM fun arg => do
    let .scalar text := arg | throw "no_reentry_call.callback_arguments must contain integers"
    let some position := text.toNat? | throw "no_reentry_call.callback_arguments must contain natural numbers"
    pure position
  for arg in args do
    if (args.toList.filter (· == arg)).length > 1 then
      throw s!"no_reentry_call.callback_arguments contains duplicate position {arg}"
  pure { callbackArguments := args }

private def parseSourceMatch (value : Yaml) : Except String SourceMatch := do
  knownKeys value "source_matches[]"
    ["match", "bindings", "claim_statement", "exact", "no_reentry_call", "note", "comment"]
  let matchSource ← Yaml.getString value "match"
  let bindings ← match ← Yaml.find? value "bindings" with
    | none => pure #[]
    | some raw => do
      let rows ← Yaml.values raw
      rows.mapM parseSourceBinding
  let claimStatement ← optionalBool value "claim_statement" false
  let note ← optionalString value "note"
  let comment ← optionalString value "comment"
  if claimStatement && !bindings.isEmpty then
    throw "source_matches[]: claim_statement cannot be combined with bindings"
  if claimStatement then
    let exact ← optionalBool value "exact" false
    let noReentryCall ← match ← Yaml.find? value "no_reentry_call" with
      | none => pure none
      | some raw => some <$> parseNoReentry raw
    pure { matchSource, kind := .claimStatement exact noReentryCall comment, note }
  else if (← optionalBool value "exact" false) then
    throw "source_matches[].exact requires claim_statement: true"
  else if (← Yaml.find? value "no_reentry_call").isSome then
    throw "source_matches[].no_reentry_call requires claim_statement: true"
  else if comment.isSome then
    throw "source_matches[].comment requires claim_statement: true"
  else if let some first := bindings[0]? then
    pure { matchSource, kind := .bindings { first, rest := bindings.extract 1 bindings.size }, note }
  else
    throw "source_matches[] has no bindings or claim_statement"

private def parseImport (context : String) (value : Yaml) : Except String DeclaredImport := do
  knownKeys value context ["module", "chunk"]
  match (← Yaml.find? value "module"), (← Yaml.find? value "chunk") with
  | some module, none => do
    let path ← Yaml.string module
    .module <$> canonicalModulePath path
  | none, some chunk => .chunk <$> Yaml.string chunk
  | some module, some chunk => do
    return .qualified (← Yaml.string chunk) (← canonicalModulePath (← Yaml.string module))
  | none, none => throw s!"{context}: expected `module`, `chunk`, or both"

private def parseImportList (context : String) (value : Yaml) : Except String (Array DeclaredImport) := do
  let rows ← Yaml.values value
  let imports ← rows.mapM (parseImport (context ++ "[]"))
  for entry in imports do
    if (imports.toList.filter (· == entry)).length > 1 then
      throw s!"{context}: duplicate entry {repr entry}"
  return imports

private def parseResidualInterval (value : Yaml) : Except String ResidualInterval := do
  knownKeys value "residual_interval" ["source_sha256", "start", "end", "expected_units"]
  let sourceSha256 ← Yaml.getString value "source_sha256"
  let natural (text : String) : Except String Nat :=
    match text.toNat? with
    | some ordinal => .ok ordinal
    | none => .error "residual_interval ordinals must be natural numbers"
  let start ← natural (← Yaml.getString value "start")
  let endExclusive ← natural (← Yaml.getString value "end")
  let expectedUnits ← (← Yaml.strings (← Yaml.find value "expected_units")).mapM natural
  return { sourceSha256, start, endExclusive, expectedUnits }

def parseModule (source : String) : Except String Module := do
  let raw ← Yaml.parse source
  knownKeys raw "module spec"
    ["members", "source_matches", "annotations", "comment", "note", "imports", "residual_interval"]
  let members ← match ← Yaml.find? raw "members" with
    | none => pure #[]
    | some rows => do
      let rows ← Yaml.valuesOrEmpty rows
      rows.mapM parseMember
  let sourceMatches ← match ← Yaml.find? raw "source_matches" with
    | none => pure #[]
    | some rows => do
      let rows ← Yaml.valuesOrEmpty rows
      rows.mapM parseSourceMatch
  let annotations := (← Yaml.find? raw "annotations").getD (.mapping #[])
  let annotations := if annotations == .scalar "" || annotations == .scalar "null" || annotations == .scalar "~"
    then .mapping #[] else annotations
  let _annotationEntries ← Yaml.entries annotations
  validateAnnotations annotations
  let imports ← match ← Yaml.find? raw "imports" with
    | none => pure none
    | some rows =>
      let imports ← parseImportList "imports" rows
      if imports.isEmpty then throw "imports: an empty list; omit `imports` to derive module imports"
      pure (some imports)
  let comment ← optionalString raw "comment"
  let note ← optionalString raw "note"
  let residualInterval ← (← Yaml.find? raw "residual_interval").mapM parseResidualInterval
  pure { members, sourceMatches, annotations, imports, residualInterval, comment, note }

structure AuthoringConfig where
  mainChunkId : String
  moduleRoots : Array (String × String)
  importOrder : Array (String × Array String)
  chunkImports : Array (String × Array DeclaredImport) := #[]
  inputs : Yaml
  unassignedMode : Yaml
  metadata : Array (String × Yaml) := #[]
  deriving Repr, Inhabited, BEq

private def parseStringMap (value : Yaml) : Except String (Array (String × String)) := do
  (← Yaml.entries value).mapM fun (key, item) => return (key, ← Yaml.string item)

private def parseStringListMap (value : Yaml) : Except String (Array (String × Array String)) := do
  (← Yaml.entries value).mapM fun (key, item) => do
    let paths ← Yaml.strings item
    return (key, ← paths.mapM canonicalModulePath)

private def validateUnassignedModes (value : Yaml) : Except String Unit := do
  for (_, mode) in (← Yaml.entries value) do
    let kind ← Yaml.getString mode "kind"
    match kind with
    | "inline_in_entry" | "per_atomic_group" =>
      knownKeys mode "unassigned_mode[]" ["kind"]
    | "catchall_file" =>
      knownKeys mode "unassigned_mode[]" ["kind", "target"]
      let _target ← optionalString mode "target"
    | "coarse_atomic_groups" =>
      knownKeys mode "unassigned_mode[]" ["kind", "complete_partial_atomic_groups_for"]
      match ← Yaml.find? mode "complete_partial_atomic_groups_for" with
      | none => pure ()
      | some owners =>
        let _owners ← (← Yaml.valuesOrEmpty owners).mapM Yaml.string
    | _ => throw s!"unassigned_mode[]: unsupported kind {reprStr kind}"

def parseAuthoringConfig (source : String) : Except String AuthoringConfig := do
  let raw ← Yaml.parse source
  knownKeys raw "authoring config"
    ["main_chunk_id", "module_roots", "inputs", "host_behavior", "program_premises",
      "browser_harness", "write_js_tree", "unassigned_mode", "chunk_analysis_options",
      "chunk_export_purity", "chunk_renames", "import_order", "chunk_imports"]
  let mainChunkId ← Yaml.getString raw "main_chunk_id"
  let moduleRoots ← match ← Yaml.find? raw "module_roots" with
    | none => pure #[("", mainChunkId)]
    | some (.mapping #[]) | some (.scalar "") | some (.scalar "null") | some (.scalar "~") =>
      pure #[("", mainChunkId)]
    | some value => do
      let roots ← parseStringMap value
      if roots.any (fun (root, _) => root.isEmpty) then
        throw "module_roots: explicit root must not be empty"
      pure roots
  let importOrder ← match ← Yaml.find? raw "import_order" with
    | none => pure #[]
    | some value => parseStringListMap value
  let chunkImports ← match ← Yaml.find? raw "chunk_imports" with
    | none => pure #[]
    | some value => (← Yaml.entries value).mapM fun (chunk, rows) => do
      return (chunk, ← parseImportList s!"chunk_imports.{chunk}" rows)
  let inputs ← Yaml.find raw "inputs"
  knownKeys inputs "inputs" ["root", "js_list_path", "embedded_loaders_path"]
  let _root ← Yaml.getString inputs "root"
  let _jsListPath ← Yaml.getString inputs "js_list_path"
  let _embeddedLoadersPath ← optionalString inputs "embedded_loaders_path"
  let unassignedMode ← Yaml.find raw "unassigned_mode"
  let _unassignedModeEntries ← Yaml.entries unassignedMode
  validateUnassignedModes unassignedMode
  let metadata := (← Yaml.entries raw).filter fun (key, _) =>
    !["main_chunk_id", "module_roots", "import_order", "chunk_imports", "inputs", "unassigned_mode"].contains key
  pure { mainChunkId, moduleRoots, importOrder, chunkImports, inputs, unassignedMode, metadata }

def readModule (path : System.FilePath) : IO Module := do
  let source ← IO.FS.readFile path
  IO.ofExcept ((parseModule source).mapError fun why => s!"{path}: {why}")

def readAuthoringConfig (path : System.FilePath) : IO AuthoringConfig := do
  let source ← IO.FS.readFile path
  IO.ofExcept ((parseAuthoringConfig source).mapError fun why => s!"{path}: {why}")

end EsmSplit.Approaches.Operations.AuthoredSpec
