/-!
# Debundle selector regex subset

A pure Lean matcher for the `STR_LITERAL_MATCHING_RE` selector predicate. It
matches decoded string values and follows regex search semantics: a match may
start anywhere unless `^` is present, and must end at the string boundary only
when `$` is present.

The active selector census on 2026-12-05 found 10 occurrences in 5 tracked
Ducktape specs and 1,866 occurrences in 266 tracked `gaffer-private` specs.
Those patterns use literals, `^`/`$`, `.`, character classes and ranges,
`+`, `*`, `\d`, exact `{n}` repetitions, escaped punctuation, and one grouped
alternation. The parser supports those forms, plus `?` and negated classes.
Other regex syntax is rejected with an error so callers cannot confuse an
unsupported pattern with a non-match.

This module has no FFI, other-language runtime, or serialization boundary.
-/

namespace Debundle.SelectorRegex

private inductive ClassPart where
  | literal (char : Char)
  | range (first last : Char)
  | digit
  deriving Inhabited, Repr

private structure CharacterClass where
  negated : Bool
  parts : List ClassPart
  deriving Inhabited, Repr

private inductive Repetition where
  | optional
  | zeroOrMore
  | oneOrMore
  | exact (count : Nat)
  deriving Inhabited, Repr

private inductive Regex where
  | empty
  | literal (char : Char)
  | any
  | characterClass (cls : CharacterClass)
  | beginText
  | endText
  | sequence (parts : List Regex)
  | alternative (branches : List Regex)
  | repeat (inner : Regex) (kind : Repetition)
  deriving Inhabited, Repr

/-- A successfully parsed selector regex. -/
structure Compiled where
  private root : Regex
  private depth : Nat

private def isAsciiDigit (char : Char) : Bool := '0' ≤ char && char ≤ '9'

-- regex-syntax 0.8.12 defines Rust `\d` as Unicode 16.0 General_Category=Nd.
private def decimalDigitRanges : List (Nat × Nat) := [
  (0x0030, 0x0039), (0x0660, 0x0669), (0x06F0, 0x06F9), (0x07C0, 0x07C9),
  (0x0966, 0x096F), (0x09E6, 0x09EF), (0x0A66, 0x0A6F), (0x0AE6, 0x0AEF),
  (0x0B66, 0x0B6F), (0x0BE6, 0x0BEF), (0x0C66, 0x0C6F), (0x0CE6, 0x0CEF),
  (0x0D66, 0x0D6F), (0x0DE6, 0x0DEF), (0x0E50, 0x0E59), (0x0ED0, 0x0ED9),
  (0x0F20, 0x0F29), (0x1040, 0x1049), (0x1090, 0x1099), (0x17E0, 0x17E9),
  (0x1810, 0x1819), (0x1946, 0x194F), (0x19D0, 0x19D9), (0x1A80, 0x1A89),
  (0x1A90, 0x1A99), (0x1B50, 0x1B59), (0x1BB0, 0x1BB9), (0x1C40, 0x1C49),
  (0x1C50, 0x1C59), (0xA620, 0xA629), (0xA8D0, 0xA8D9), (0xA900, 0xA909),
  (0xA9D0, 0xA9D9), (0xA9F0, 0xA9F9), (0xAA50, 0xAA59), (0xABF0, 0xABF9),
  (0xFF10, 0xFF19), (0x104A0, 0x104A9), (0x10D30, 0x10D39), (0x10D40, 0x10D49),
  (0x11066, 0x1106F), (0x110F0, 0x110F9), (0x11136, 0x1113F), (0x111D0, 0x111D9),
  (0x112F0, 0x112F9), (0x11450, 0x11459), (0x114D0, 0x114D9), (0x11650, 0x11659),
  (0x116C0, 0x116C9), (0x116D0, 0x116E3), (0x11730, 0x11739), (0x118E0, 0x118E9),
  (0x11950, 0x11959), (0x11BF0, 0x11BF9), (0x11C50, 0x11C59), (0x11D50, 0x11D59),
  (0x11DA0, 0x11DA9), (0x11F50, 0x11F59), (0x16130, 0x16139), (0x16A60, 0x16A69),
  (0x16AC0, 0x16AC9), (0x16B50, 0x16B59), (0x16D70, 0x16D79), (0x1CCF0, 0x1CCF9),
  (0x1D7CE, 0x1D7FF), (0x1E140, 0x1E149), (0x1E2F0, 0x1E2F9), (0x1E4F0, 0x1E4F9),
  (0x1E5F1, 0x1E5FA), (0x1E950, 0x1E959), (0x1FBF0, 0x1FBF9)
]

private def isRegexDigit (char : Char) : Bool :=
  let codePoint := char.toNat
  decimalDigitRanges.any fun (first, last) => first ≤ codePoint && codePoint ≤ last

private def parseNat (chars : List Char) : Option Nat :=
  if chars.isEmpty then none
  else
    chars.foldlM (fun total char =>
      if isAsciiDigit char then some (total * 10 + (char.toNat - '0'.toNat)) else none) 0

private def uniqueAppend (seen values : List Nat) : List Nat :=
  values.foldl (fun result value => if result.contains value then result else result ++ [value]) seen

private def appendAll (left right : List Nat) : List Nat := uniqueAppend left right

private def escapedClassPart : List Char → Except String (ClassPart × List Char)
  | [] => .error "trailing backslash in regex"
  | 'd' :: rest => .ok (.digit, rest)
  | 'n' :: rest => .ok (.literal '\n', rest)
  | 'r' :: rest => .ok (.literal '\r', rest)
  | 't' :: rest => .ok (.literal '\t', rest)
  | char :: rest =>
      if char.isAlphanum then
        .error s!"unsupported regex escape: \\{char}"
      else
        .ok (.literal char, rest)

private def partMatches (part : ClassPart) (char : Char) : Bool :=
  match part with
  | .literal expected => char == expected
  | .range first last => first.toNat ≤ char.toNat && char.toNat ≤ last.toNat
  | .digit => isRegexDigit char

private def classMatches (cls : CharacterClass) (char : Char) : Bool :=
  let included := cls.parts.any (fun part => partMatches part char)
  if cls.negated then !included else included

private def charMatches (regex : Regex) (char : Char) : Bool :=
  match regex with
  | .literal expected => char == expected
  | .any => char != '\n'
  | .characterClass cls => classMatches cls char
  | _ => false

private def parseExactRepetition : List Char → Except String (Repetition × List Char)
  | '{' :: tail => do
      let (digits, rest) := tail.span isAsciiDigit
      let some count := parseNat digits | throw "expected an exact repetition count after '{'"
      if count > 1024 then throw "exact repetition count exceeds the supported limit of 1024"
      match rest with
      | '}' :: remaining => .ok (.exact count, remaining)
      | ',' :: _ => .error "bounded repetition ranges are unsupported; use an exact {n} count"
      | _ => .error "expected '}' after exact repetition count"
  | _ => .error "expected an exact repetition"

private def escapedClassPartOrLiteral : List Char → Except String (ClassPart × List Char)
  | '\\' :: rest => escapedClassPart rest
  | char :: rest => .ok (.literal char, rest)
  | [] => .error "unterminated character class"

mutual
  private partial def parseAlternative (input : List Char) : Except String (Regex × List Char) := do
    let (first, rest) ← parseSequence input
    match rest with
    | '|' :: tail =>
        let (other, remaining) ← parseAlternative tail
        match other with
        | .alternative branches => .ok (.alternative (first :: branches), remaining)
        | _ => .ok (.alternative [first, other], remaining)
    | _ => .ok (first, rest)

  private partial def parseSequence (input : List Char) : Except String (Regex × List Char) := do
    match input with
    | [] | ')' :: _ | '|' :: _ => .ok (.sequence [], input)
    | _ =>
        let (first, rest) ← parseRepeated input
        let (remaining, tail) ← parseSequence rest
        match remaining with
        | .sequence parts => .ok (.sequence (first :: parts), tail)
        | _ => .ok (.sequence [first, remaining], tail)

  private partial def parseRepeated (input : List Char) : Except String (Regex × List Char) := do
    let (atom, rest) ← parseAtom input
    match rest with
    | '*' :: tail => .ok (.repeat atom .zeroOrMore, tail)
    | '+' :: tail => .ok (.repeat atom .oneOrMore, tail)
    | '?' :: tail => .ok (.repeat atom .optional, tail)
    | '{' :: _ =>
        let (repetition, remaining) ← parseExactRepetition rest
        .ok (.repeat atom repetition, remaining)
    | _ => .ok (atom, rest)

  private partial def parseCharacterClassItems (input : List Char) :
      Except String (List ClassPart × List Char) := do
    match input with
    | [] => .error "unterminated character class"
    | ']' :: _ => .ok ([], input)
    | '&' :: '&' :: _ | '-' :: '-' :: _ | '~' :: '~' :: _ | '|' :: '|' :: _ =>
        .error "character-class set operations are unsupported"
    | _ =>
        let (first, rest) ← escapedClassPartOrLiteral input
        match rest with
        | '-' :: ']' :: _ =>
            let (tailParts, remaining) ← parseCharacterClassItems rest
            .ok (first :: tailParts, remaining)
        | '-' :: next :: tail => do
            let (last, remaining) ← escapedClassPartOrLiteral (next :: tail)
            match first, last with
            | .literal firstChar, .literal lastChar =>
                if firstChar.toNat > lastChar.toNat then
                  throw "character-class range starts after it ends"
                let (tailParts, final) ← parseCharacterClassItems remaining
                .ok (.range firstChar lastChar :: tailParts, final)
            | _, _ => .error "character-class ranges require literal endpoints"
        | _ =>
            let (tailParts, remaining) ← parseCharacterClassItems rest
            .ok (first :: tailParts, remaining)

  private partial def parseCharacterClass (input : List Char) : Except String (Regex × List Char) := do
    match input with
    | '[' :: rest =>
        let (negated, body) :=
          match rest with
          | '^' :: tail => (true, tail)
          | _ => (false, rest)
        let (parts, closing) ← parseCharacterClassItems body
        if parts.isEmpty then throw "empty character classes are unsupported"
        match closing with
        | ']' :: tail => .ok (.characterClass ⟨negated, parts⟩, tail)
        | _ => .error "unterminated character class"
    | _ => .error "expected '['"

  private partial def parseAtom (input : List Char) : Except String (Regex × List Char) := do
    match input with
    | '(' :: '?' :: _ => .error "lookaround, flags, and special groups are unsupported"
    | '(' :: rest =>
        let (inside, remaining) ← parseAlternative rest
        match remaining with
        | ')' :: tail => .ok (inside, tail)
        | _ => .error "unclosed group"
    | '[' :: _ => parseCharacterClass input
    | '.' :: rest => .ok (.any, rest)
    | '^' :: rest => .ok (.beginText, rest)
    | '$' :: rest => .ok (.endText, rest)
    | '\\' :: rest => do
        let (part, remaining) ← escapedClassPart rest
        match part with
        | .literal char => .ok (.literal char, remaining)
        | .range _ _ => .error "invalid escaped regex range"
        | .digit => .ok (.characterClass ⟨false, [.digit]⟩, remaining)
    | '*' :: _ | '+' :: _ | '?' :: _ | '{' :: _ =>
        .error "quantifier has no preceding expression"
    | ']' :: _ | '}' :: _ => .error "stray closing regex delimiter"
    | ')' :: _ | '|' :: _ => .error "unexpected regex delimiter"
    | char :: rest => .ok (.literal char, rest)
    | [] => .error "expected regex expression"
end

/-- Parse the supported regex subset. Unsupported and malformed syntax returns an error. -/
def compile (pattern : String) : Except String Compiled := do
  if pattern.length > 4096 then throw "regex pattern exceeds the supported limit of 4096 characters"
  let (root, rest) ← parseAlternative pattern.toList
  match rest with
  | [] => .ok ⟨root, pattern.length + 1⟩
  | ')' :: _ => .error "unexpected closing group"
  | _ => .error "unexpected regex input after parsed expression"

mutual
  partial def applyAt (fuel : Nat) (regex : Regex) (input : Array Char)
      (positions : List Nat) : Except String (List Nat) := do
    positions.foldlM (fun output position => do
      let ends ← evaluate fuel regex input position
      pure (appendAll output ends)) []

  partial def repeatExactly (fuel : Nat) (inner : Regex) (input : Array Char) :
      Nat → List Nat → Except String (List Nat)
    | 0, positions => .ok positions
    | count + 1, positions => do
        if fuel == 0 then throw "regex match exceeded the matcher work budget"
        let next ← applyAt (fuel - 1) inner input positions
        repeatExactly (fuel - 1) inner input count next

  partial def repeatClosure (fuel queueFuel : Nat) (inner : Regex)
      (input : Array Char) : List Nat → List Nat → List Nat → Except String (List Nat)
    | todo, seen, accepted =>
        match todo with
        | [] => .ok accepted
        | position :: rest => do
            if fuel == 0 || queueFuel == 0 then
              throw "regex match exceeded the finite input-position budget"
            let next ← evaluate (fuel - 1) inner input position
            let fresh := uniqueAppend [] (next.filter (fun value => !seen.contains value))
            repeatClosure (fuel - 1) (queueFuel - 1) inner input
              (rest ++ fresh) (appendAll seen next) (appendAll accepted next)

  partial def evaluate (fuel : Nat) (regex : Regex) (input : Array Char)
      (position : Nat) : Except String (List Nat) := do
    match fuel with
    | 0 => .error "regex expression nesting exceeded the matcher budget"
    | fuel + 1 =>
        match regex with
        | .empty => .ok [position]
        | .literal _ | .any | .characterClass _ =>
            match input[position]? with
            | some char => .ok (if charMatches regex char then [position + 1] else [])
            | none => .ok []
        | .beginText => .ok (if position == 0 then [position] else [])
        | .endText => .ok (if position == input.size then [position] else [])
        | .sequence parts =>
            parts.foldlM (fun positions part => applyAt fuel part input positions) [position]
        | .alternative branches =>
            branches.foldlM (fun positions branch => do
              let ends ← evaluate fuel branch input position
              pure (appendAll positions ends)) []
        | .repeat inner repetition =>
            match repetition with
            | .optional => do
                let once ← evaluate fuel inner input position
                .ok (appendAll [position] once)
            | .exact count => repeatExactly fuel inner input count [position]
            | .zeroOrMore => do
                let ends ← repeatClosure fuel (input.size + 2) inner input [position] [position] []
                .ok (appendAll [position] ends)
            | .oneOrMore =>
                repeatClosure fuel (input.size + 2) inner input [position] [position] []
end

/-- Match an already-compiled regex against the entire haystack search space. -/
def matchesCompiled (pattern : Compiled) (value : String) : Except String Bool := do
  let input := value.toList.toArray
  let starts := List.range (input.size + 1)
  starts.foldlM (fun found start => do
    if found then
      pure true
    else
      let fuel := pattern.depth * (input.size + 2) + 2048
      let ends ← evaluate fuel pattern.root input start
      pure (!ends.isEmpty)) false

/-- Parse and match a pattern in one step. Prefer `compile` plus `matches` for repeated use. -/
def matchesPattern (pattern value : String) : Except String Bool := do
  matchesCompiled (← compile pattern) value

end Debundle.SelectorRegex
