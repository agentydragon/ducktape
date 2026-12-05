import NativeJs.Unicode

/-!
# Validation of ECMAScript regular-expression literals

The lexer locates the literal and validates its flags. This module checks the
pattern grammar and the capture, quantifier, and character-class constraints.
The pattern text itself remains unchanged in ESTree. Unicode property escapes
use the same property and value aliases as the pinned Acorn parser.
-/

namespace NativeJs.RegExp

private structure Cursor where
  input : Array Nat
  index : Nat := 0
  unicode : Bool
  unicodeSets : Bool
  deriving Inhabited

private def Cursor.peek (c : Cursor) : Option Nat := c.input[c.index]?

private def Cursor.ch (c : Cursor) : Option Char := c.peek.map Char.ofNat

private def Cursor.skip (c : Cursor) (width := 1) : Cursor := { c with index := c.index + width }

private def Cursor.at (c : Cursor) (ch : Char) : Bool := c.peek == some ch.toNat

private def Cursor.pair (c : Cursor) (first second : Char) : Bool :=
  c.at first && c.skip.at second

private def Cursor.consume (c : Cursor) (ch : Char) : Except String Cursor :=
  if c.at ch then .ok c.skip else .error s!"expected '{ch}' in regular expression"

private def codePoints (pattern : String) (unicode : Bool) : Array Nat :=
  pattern.foldl (fun acc ch =>
    let cp := ch.toNat
    if unicode || cp ≤ 0xffff then acc.push cp
    else
      let offset := cp - 0x10000
      (acc.push (0xd800 + offset / 0x400)).push (0xdc00 + offset % 0x400))
    #[]

private def digit (cp : Nat) : Option Nat :=
  if '0'.toNat ≤ cp && cp ≤ '9'.toNat then some (cp - '0'.toNat) else none

private def hexDigit (cp : Nat) : Option Nat :=
  if 'a'.toNat ≤ cp && cp ≤ 'f'.toNat then some (cp - 'a'.toNat + 10)
  else if 'A'.toNat ≤ cp && cp ≤ 'F'.toNat then some (cp - 'A'.toNat + 10)
  else digit cp

private def hex (c : Cursor) (count : Nat) (value := 0) : Option (Nat × Cursor) :=
  match count with
  | 0 => some (value, c)
  | n + 1 => do
    let d ← c.peek.bind hexDigit
    hex c.skip n (16 * value + d)

private partial def bracedHex (c : Cursor) (value := 0) (seenDigit := false) : Option (Nat × Cursor) :=
  if c.at '}' then
    if seenDigit then some (value, c.skip) else none
  else do
    let d ← c.peek.bind hexDigit
    let value := 16 * value + d
    if value ≤ 0x10ffff then bracedHex c.skip value true else none

private def isLead (cp : Nat) : Bool := 0xd800 ≤ cp && cp ≤ 0xdbff
private def isTrail (cp : Nat) : Bool := 0xdc00 ≤ cp && cp ≤ 0xdfff

private def surrogatePair (hi lo : Nat) : Nat :=
  0x10000 + (hi - 0xd800) * 0x400 + (lo - 0xdc00)

private def unicodeEscape (c : Cursor) (unicode : Bool) : Option (Nat × Cursor) :=
  if unicode && c.at '{' then bracedHex c.skip
  else do
    let (cp, stop) ← hex c 4
    if unicode && isLead cp && stop.pair '\\' 'u' then
      if let some (lo, next) := hex (stop.skip 2) 4 then
        if isTrail lo then return (surrogatePair cp lo, next)
    return (cp, stop)

private partial def nameChars (c : Cursor) (name := "") : Except String (String × Cursor) := do
  if !name.isEmpty && c.at '>' then return (name, c.skip)
  let some cp := c.peek | throw "unterminated regular expression group name"
  let (cp, next) ←
    if c.pair '\\' 'u' then
      match unicodeEscape (c.skip 2) true with
      | some result => pure result
      | none => throw "invalid Unicode escape in regular expression group name"
    else if isLead cp then
      match c.skip.peek with
      | some lo => pure (if isTrail lo then (surrogatePair cp lo, c.skip 2) else (cp, c.skip))
      | none => pure (cp, c.skip)
    else pure (cp, c.skip)
  let ch := Char.ofNat cp
  unless if name.isEmpty then Unicode.isIdStart ch else Unicode.isIdContinue ch do
    throw "invalid regular expression group name"
  nameChars next (name.push ch)

private partial def digits (c : Cursor) (value := 0) : Nat × Cursor :=
  match c.peek.bind digit with
  | some d => digits c.skip (10 * value + d)
  | none => (value, c)

private partial def octalEscape (acc : Nat) (c : Cursor) (maxMore : Nat) : Nat × Cursor :=
  match maxMore, c.peek.bind digit with
  | n + 1, some d => if d < 8 then octalEscape (8 * acc + d) c.skip n else (acc, c)
  | _, _ => (acc, c)

private def interval (c : Cursor) : Option (Nat × Option Nat × Cursor) := do
  let _ ← c.skip.peek.bind digit
  let (lower, rest) := digits c.skip
  if rest.at '}' then return (lower, some lower, rest.skip)
  if !rest.at ',' then none
  else if rest.skip.at '}' then return (lower, none, rest.skip 2)
  else do
    let _ ← rest.skip.peek.bind digit
    let (upper, stop) := digits rest.skip
    if stop.at '}' then some (lower, some upper, stop.skip) else none

private def quantifier (c : Cursor) : Except String (Option Cursor) := do
  let lazy_ (stop : Cursor) := if stop.at '?' then stop.skip else stop
  if c.ch.any ("*+?".contains ·) then return some (lazy_ c.skip)
  if !c.at '{' then return none
  if let some (lower, upper, stop) := interval c then
    if upper.any (· < lower) then throw "reversed quantifier interval in regular expression"
    return some (lazy_ stop)
  if c.unicode then throw "invalid regular expression quantifier interval"
  return none

private inductive ClassUnit where
  | char (cp : Nat)
  | set (mayContainStrings : Bool := false)

private def ClassUnit.mayContainStrings : ClassUnit → Bool
  | .char _ => false
  | .set value => value

private def setPunctuation := "&-!#%,:;<=>@`~"

private def syntaxCharacter := "^$\\.*+?()[]{}|/"

private def propertyChar (ch : Char) : Bool := ch.isAlphanum || ch == '_'

private partial def takePropertyWord (c : Cursor) (word := "") : String × Cursor :=
  match c.ch with
  | some ch =>
    if propertyChar ch then takePropertyWord c.skip (word.push ch) else (word, c)
  | none => (word, c)

-- ECMAScript property aliases as accepted by the pinned Acorn 8.19.0.
-- The inputs to these tables are ecma14BinaryProperties, unicodeGeneralCategoryValues,
-- ecma14ScriptValues and ecma14BinaryPropertiesOfStrings in its generated Unicode data.
private def binaryProperties : List String := [
  "AHex", "ASCII", "ASCII_Hex_Digit", "Alpha", "Alphabetic", "Any", "Assigned", "Bidi_C",
  "Bidi_Control", "Bidi_M", "Bidi_Mirrored", "CI", "CWCF", "CWCM", "CWKCF", "CWL", "CWT", "CWU",
  "Case_Ignorable", "Cased", "Changes_When_Casefolded", "Changes_When_Casemapped",
  "Changes_When_Lowercased", "Changes_When_NFKC_Casefolded", "Changes_When_Titlecased",
  "Changes_When_Uppercased", "DI", "Dash", "Default_Ignorable_Code_Point", "Dep", "Deprecated",
  "Dia", "Diacritic", "EBase", "EComp", "EMod", "EPres", "Emoji", "Emoji_Component",
  "Emoji_Modifier", "Emoji_Modifier_Base", "Emoji_Presentation", "Ext", "ExtPict",
  "Extended_Pictographic", "Extender", "Gr_Base", "Gr_Ext", "Grapheme_Base", "Grapheme_Extend",
  "Hex", "Hex_Digit", "IDC", "IDS", "IDSB", "IDST", "IDS_Binary_Operator", "IDS_Trinary_Operator",
  "ID_Continue", "ID_Start", "Ideo", "Ideographic", "Join_C", "Join_Control", "LOE",
  "Logical_Order_Exception", "Lower", "Lowercase", "Math", "NChar", "Noncharacter_Code_Point",
  "Pat_Syn", "Pat_WS", "Pattern_Syntax", "Pattern_White_Space", "QMark", "Quotation_Mark", "RI",
  "Radical", "Regional_Indicator", "SD", "STerm", "Sentence_Terminal", "Soft_Dotted", "Term",
  "Terminal_Punctuation", "UIdeo", "Unified_Ideograph", "Upper", "Uppercase", "VS",
  "Variation_Selector", "White_Space", "XIDC", "XIDS", "XID_Continue", "XID_Start", "space"
]

private def generalCategories : List String := [
  "C", "Cased_Letter", "Cc", "Cf", "Close_Punctuation", "Cn", "Co", "Combining_Mark",
  "Connector_Punctuation", "Control", "Cs", "Currency_Symbol", "Dash_Punctuation", "Decimal_Number",
  "Enclosing_Mark", "Final_Punctuation", "Format", "Initial_Punctuation", "L", "LC", "Letter",
  "Letter_Number", "Line_Separator", "Ll", "Lm", "Lo", "Lowercase_Letter", "Lt", "Lu", "M", "Mark",
  "Math_Symbol", "Mc", "Me", "Mn", "Modifier_Letter", "Modifier_Symbol", "N", "Nd", "Nl", "No",
  "Nonspacing_Mark", "Number", "Open_Punctuation", "Other", "Other_Letter", "Other_Number",
  "Other_Punctuation", "Other_Symbol", "P", "Paragraph_Separator", "Pc", "Pd", "Pe", "Pf", "Pi",
  "Po", "Private_Use", "Ps", "Punctuation", "S", "Sc", "Separator", "Sk", "Sm", "So",
  "Space_Separator", "Spacing_Mark", "Surrogate", "Symbol", "Titlecase_Letter", "Unassigned",
  "Uppercase_Letter", "Z", "Zl", "Zp", "Zs", "cntrl", "digit", "punct"
]

private def scripts : List String := [
  "Adlam", "Adlm", "Aghb", "Ahom", "Anatolian_Hieroglyphs", "Arab", "Arabic", "Armenian", "Armi",
  "Armn", "Avestan", "Avst", "Bali", "Balinese", "Bamu", "Bamum", "Bass", "Bassa_Vah", "Batak",
  "Batk", "Beng", "Bengali", "Berf", "Beria_Erfe", "Bhaiksuki", "Bhks", "Bopo", "Bopomofo", "Brah",
  "Brahmi", "Brai", "Braille", "Bugi", "Buginese", "Buhd", "Buhid", "Cakm", "Canadian_Aboriginal",
  "Cans", "Cari", "Carian", "Caucasian_Albanian", "Chakma", "Cham", "Cher", "Cherokee", "Chorasmian",
  "Chrs", "Common", "Copt", "Coptic", "Cpmn", "Cprt", "Cuneiform", "Cypriot", "Cypro_Minoan",
  "Cyrillic", "Cyrl", "Deseret", "Deva", "Devanagari", "Diak", "Dives_Akuru", "Dogr", "Dogra",
  "Dsrt", "Dupl", "Duployan", "Egyp", "Egyptian_Hieroglyphs", "Elba", "Elbasan", "Elym", "Elymaic",
  "Ethi", "Ethiopic", "Gara", "Garay", "Geor", "Georgian", "Glag", "Glagolitic", "Gong", "Gonm",
  "Goth", "Gothic", "Gran", "Grantha", "Greek", "Grek", "Gujarati", "Gujr", "Gukh", "Gunjala_Gondi",
  "Gurmukhi", "Guru", "Gurung_Khema", "Han", "Hang", "Hangul", "Hani", "Hanifi_Rohingya", "Hano",
  "Hanunoo", "Hatr", "Hatran", "Hebr", "Hebrew", "Hira", "Hiragana", "Hluw", "Hmng", "Hmnp", "Hrkt",
  "Hung", "Imperial_Aramaic", "Inherited", "Inscriptional_Pahlavi", "Inscriptional_Parthian", "Ital",
  "Java", "Javanese", "Kaithi", "Kali", "Kana", "Kannada", "Katakana", "Katakana_Or_Hiragana",
  "Kawi", "Kayah_Li", "Khar", "Kharoshthi", "Khitan_Small_Script", "Khmer", "Khmr", "Khoj", "Khojki",
  "Khudawadi", "Kirat_Rai", "Kits", "Knda", "Krai", "Kthi", "Lana", "Lao", "Laoo", "Latin", "Latn",
  "Lepc", "Lepcha", "Limb", "Limbu", "Lina", "Linb", "Linear_A", "Linear_B", "Lisu", "Lyci",
  "Lycian", "Lydi", "Lydian", "Mahajani", "Mahj", "Maka", "Makasar", "Malayalam", "Mand", "Mandaic",
  "Mani", "Manichaean", "Marc", "Marchen", "Masaram_Gondi", "Medefaidrin", "Medf", "Meetei_Mayek",
  "Mend", "Mende_Kikakui", "Merc", "Mero", "Meroitic_Cursive", "Meroitic_Hieroglyphs", "Miao",
  "Mlym", "Modi", "Mong", "Mongolian", "Mro", "Mroo", "Mtei", "Mult", "Multani", "Myanmar", "Mymr",
  "Nabataean", "Nag_Mundari", "Nagm", "Nand", "Nandinagari", "Narb", "Nbat", "New_Tai_Lue", "Newa",
  "Nko", "Nkoo", "Nshu", "Nushu", "Nyiakeng_Puachue_Hmong", "Ogam", "Ogham", "Ol_Chiki", "Ol_Onal",
  "Olck", "Old_Hungarian", "Old_Italic", "Old_North_Arabian", "Old_Permic", "Old_Persian",
  "Old_Sogdian", "Old_South_Arabian", "Old_Turkic", "Old_Uyghur", "Onao", "Oriya", "Orkh", "Orya",
  "Osage", "Osge", "Osma", "Osmanya", "Ougr", "Pahawh_Hmong", "Palm", "Palmyrene", "Pau_Cin_Hau",
  "Pauc", "Perm", "Phag", "Phags_Pa", "Phli", "Phlp", "Phnx", "Phoenician", "Plrd", "Prti",
  "Psalter_Pahlavi", "Qaac", "Qaai", "Rejang", "Rjng", "Rohg", "Runic", "Runr", "Samaritan", "Samr",
  "Sarb", "Saur", "Saurashtra", "Sgnw", "Sharada", "Shavian", "Shaw", "Shrd", "Sidd", "Siddham",
  "Sidetic", "Sidt", "SignWriting", "Sind", "Sinh", "Sinhala", "Sogd", "Sogdian", "Sogo", "Sora",
  "Sora_Sompeng", "Soyo", "Soyombo", "Sund", "Sundanese", "Sunu", "Sunuwar", "Sylo", "Syloti_Nagri",
  "Syrc", "Syriac", "Tagalog", "Tagb", "Tagbanwa", "Tai_Le", "Tai_Tham", "Tai_Viet", "Tai_Yo",
  "Takr", "Takri", "Tale", "Talu", "Tamil", "Taml", "Tang", "Tangsa", "Tangut", "Tavt", "Tayo",
  "Telu", "Telugu", "Tfng", "Tglg", "Thaa", "Thaana", "Thai", "Tibetan", "Tibt", "Tifinagh", "Tirh",
  "Tirhuta", "Tnsa", "Todhri", "Todr", "Tolong_Siki", "Tols", "Toto", "Tulu_Tigalari", "Tutg",
  "Ugar", "Ugaritic", "Unknown", "Vai", "Vaii", "Vith", "Vithkuqi", "Wancho", "Wara", "Warang_Citi",
  "Wcho", "Xpeo", "Xsux", "Yezi", "Yezidi", "Yi", "Yiii", "Zanabazar_Square", "Zanb", "Zinh", "Zyyy",
  "Zzzz"
]

private def stringProperties : List String := [
  "Basic_Emoji", "Emoji_Keycap_Sequence", "RGI_Emoji", "RGI_Emoji_Flag_Sequence",
  "RGI_Emoji_Modifier_Sequence", "RGI_Emoji_Tag_Sequence", "RGI_Emoji_ZWJ_Sequence"
]

private def propertyEscape (c : Cursor) (negative : Bool) : Except String (ClassUnit × Cursor) := do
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
  if isString && (negative || !c.unicodeSets) then
    throw "a Unicode property of strings requires a positive escape with the v flag"
  return (.set isString, ← rest.consume '}')

/-- Decode the escapes shared by atoms and character classes. The caller handles
    assertions and backreferences before calling this function. -/
private def characterEscape (c : Cursor) (inClass : Bool) :
    Except String (ClassUnit × Cursor) := do
  let some ch := c.ch | throw "unterminated regular expression escape"
  let stop := c.skip
  if ("dDsSwW".contains ch) then return (.set false, stop)
  if c.unicode && (ch == 'p' || ch == 'P') then return ← propertyEscape stop (ch == 'P')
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
      if next.isAlpha || (!c.unicode && inClass && (next.isDigit || next == '_')) then
        return (.char (next.toNat % 32), stop.skip)
    if !c.unicode then
      -- Annex B treats an invalid control escape as a literal backslash.
      return (.char '\\'.toNat, c)
  if ch == 'u' || ch == 'x' then
    let value := if ch == 'u' then unicodeEscape stop c.unicode else hex stop 2
    if let some (cp, after) := value then return (.char cp, after)
  if ch == '0' && !(stop.peek.bind digit).isSome then return (.char 0, stop)
  if !c.unicode then
    if let some d := digit ch.toNat then
      if d < 8 then
        let (cp, after) := octalEscape d stop (if d < 4 then 2 else 1)
        return (.char cp, after)
    return (.char (c.peek.getD 0), stop)
  if syntaxCharacter.contains ch || (inClass && ch == '-') ||
      (inClass && c.unicodeSets && setPunctuation.contains ch) then
    return (.char ch.toNat, stop)
  throw "invalid character escape in Unicode regular expression"

private def checkRange (left right : ClassUnit) (unicode : Bool) : Except String Unit :=
  match left, right with
  | .char low, .char high => if low > high then throw "reversed character class range" else pure ()
  | _, _ => if unicode then throw "regular expression class range endpoint must be a character" else pure ()

private def classUnit (c : Cursor) : Except String (ClassUnit × Cursor) :=
  if c.at '\\' then characterEscape c.skip true
  else if let some cp := c.peek then pure (.char cp, c.skip)
  else throw "unterminated regular expression character class"

private partial def ordinaryClass (c : Cursor) : Except String Cursor := do
  if c.at ']' then return c.skip
  let (first, stop) ← classUnit c
  if stop.at '-' && !stop.skip.at ']' then
    let (last, next) ← classUnit stop.skip
    checkRange first last c.unicode
    ordinaryClass next
  else ordinaryClass stop

private def vCharacter (c : Cursor) : Except String (ClassUnit × Cursor) :=
  if c.at '\\' then characterEscape c.skip true
  else if let some cp := c.peek then
    let ch := Char.ofNat cp
    if "()[]{}/-\\|".contains ch ||
        ("&!#$%*+,.:;<=>?@^`~".contains ch && c.skip.at ch) then
      throw "unescaped reserved character in Unicode regular expression set"
    else pure (.char cp, c.skip)
  else throw "unterminated Unicode regular expression set"

private partial def classStrings (c : Cursor) (count := 0) (hasStrings := false) :
    Except String (ClassUnit × Cursor) := do
  if c.at '}' then return (.set (hasStrings || count != 1), c.skip)
  if c.at '|' then return ← classStrings c.skip 0 (hasStrings || count != 1)
  let (unit, stop) ← vCharacter c
  let .char _ := unit | throw "a character escape is required in a regular expression class string"
  classStrings stop (count + 1) hasStrings

mutual

private partial def vOperand (c : Cursor) : Except String (ClassUnit × Cursor) := do
  if c.at '[' then
    let (strings, stop) ← vClass c.skip
    return (.set strings, stop)
  if c.pair '\\' 'q' then classStrings (← (c.skip 2).consume '{')
  else vCharacter c

private partial def vUnion (c : Cursor) (first : ClassUnit) (hasStrings : Bool) :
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

private partial def vOperation (c : Cursor) (op : Char) (hasStrings : Bool) :
    Except String (Bool × Cursor) := do
  if !c.pair op op then return (hasStrings, ← c.consume ']')
  let rightStart := c.skip 2
  if op == '&' && rightStart.at '&' then throw "unescaped '&' after Unicode set intersection"
  let (right, stop) ← vOperand rightStart
  vOperation stop op (hasStrings && (op == '-' || right.mayContainStrings))

private partial def vClass (c : Cursor) : Except String (Bool × Cursor) := do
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

private partial def hasNamedGroup (c : Cursor) (inClass := false) : Bool :=
  if c.peek.isNone then false
  else if c.at '\\' then hasNamedGroup (c.skip 2) inClass
  else if inClass then hasNamedGroup c.skip (!c.at ']')
  else if c.at '[' then hasNamedGroup c.skip true
  else if c.pair '(' '?' && (c.skip 2).at '<' &&
      !((c.skip 3).ch.any ("=!".contains ·)) then true
  else hasNamedGroup c.skip false

private inductive Group where
  | capturing (name : Option String := none)
  | matchGroup
  | lookahead
  | lookbehind

private partial def modifiers (c : Cursor) (seen := "") (afterMinus := false) :
    Except String Cursor := do
  let some ch := c.ch | throw "unterminated regular expression modifier group"
  if ch == ':' && !seen.isEmpty then return c.skip
  if ch == '-' && !afterMinus then return ← modifiers c.skip seen true
  if "ims".contains ch && !seen.contains ch then modifiers c.skip (seen.push ch) afterMinus
  else throw "invalid regular expression group modifier"

private def groupHead (c : Cursor) : Except String (Group × Cursor) := do
  if !c.at '?' then return (.capturing none, c)
  let start := c.skip
  if start.at ':' then return (.matchGroup, start.skip)
  if start.ch.any ("=!".contains ·) then return (.lookahead, start.skip)
  if start.at '<' then
    if start.skip.ch.any ("=!".contains ·) then return (.lookbehind, start.skip 2)
    let (name, stop) ← nameChars start.skip
    return (.capturing (some name), stop)
  return (.matchGroup, ← modifiers start)

private structure Captures where
  total : Nat := 0
  maxReference : Nat := 0
  namedRefs : List String := []
  /-- Named references have special syntax even with legacy escapes when a
      named capture occurs anywhere in the pattern. -/
  hasNames : Bool
  deriving Inhabited

private def atomEscape (c : Cursor) (captures : Captures) : Except String (Cursor × Captures × Bool) := do
  if c.ch.any ("bB".contains ·) then return (c.skip, captures, false)
  if c.at 'k' && (c.unicode || captures.hasNames) then
    let (name, stop) ← nameChars (← c.skip.consume '<')
    return (stop, { captures with namedRefs := name :: captures.namedRefs }, true)
  if c.peek.any (fun cp => (digit cp).any (· > 0)) then
    if c.unicode then
      let (index, stop) := digits c
      return (stop, { captures with maxReference := max index captures.maxReference }, true)
  let (_, stop) ← characterEscape c false
  return (stop, captures, true)

private def isSyntaxDelimiter (c : Cursor) : Bool :=
  c.peek.isNone || c.ch.any ("|)".contains ·)

-- Names from different alternatives may coincide. Within one sequence they
-- may not, including names transitively declared by any groups in that sequence.
mutual

private partial def terms (c : Cursor) (captures : Captures) (names : List String := []) :
    Except String (Cursor × Captures × List String) := do
  if isSyntaxDelimiter c then return (c, captures, names)
  if (← quantifier c).isSome then throw "regular expression quantifier has no atom"
  let some ch := c.ch | throw "unterminated regular expression"
  let (stop, captures, innerNames, quantifiable) ←
    match ch with
    | '(' => group c.skip captures
    | '^' | '$' => pure (c.skip, captures, [], false)
    | '\\' => do
      let (stop, captures, quantifiable) ← atomEscape c.skip captures
      pure (stop, captures, [], quantifiable)
    | '[' => do
      let start := c.skip
      let stop ← if c.unicodeSets then (·.2) <$> vClass start
        else ordinaryClass (if start.at '^' then start.skip else start)
      pure (stop, captures, [], true)
    | '}' | ']' =>
      if c.unicode then throw "unescaped delimiter in Unicode regular expression"
      else pure (c.skip, captures, [], true)
    | _ => pure (c.skip, captures, [], true)
  if innerNames.any names.contains then
    throw "duplicate regular expression group name in one alternative"
  let stop ←
    if let some endOfQuantifier ← quantifier stop then
      if quantifiable then pure endOfQuantifier else throw "a regular expression assertion cannot be quantified"
    else pure stop
  terms stop captures (innerNames ++ names)

private partial def alternatives (c : Cursor) (captures : Captures) (names : List String := []) :
    Except String (Cursor × Captures × List String) := do
  let (stop, captures, altNames) ← terms c captures
  let names := altNames ++ names
  if stop.at '|' then alternatives stop.skip captures names
  else return (stop, captures, names)

private partial def group (c : Cursor) (captures : Captures) :
    Except String (Cursor × Captures × List String × Bool) := do
  let (head, start) ← groupHead c
  let captures := match head with
    | .capturing _ => { captures with total := captures.total + 1 }
    | _ => captures
  let (stop, captures, names) ← alternatives start captures
  let stop ← stop.consume ')'
  match head with
  | .capturing (some name) =>
    if names.contains name then throw "duplicate regular expression group name in one alternative"
    return (stop, captures, name :: names, true)
  | .capturing none | .matchGroup => return (stop, captures, names, true)
  | .lookahead => return (stop, captures, names, !c.unicode)
  | .lookbehind => return (stop, captures, names, false)

end

def validate (pattern flags : String) : Except String Unit := do
  let unicodeSets := flags.contains 'v'
  let unicode := flags.contains 'u' || unicodeSets
  let c : Cursor := { input := codePoints pattern unicode, unicode, unicodeSets }
  let (stop, captures, names) ← alternatives c { hasNames := !unicode && hasNamedGroup c }
  unless stop.peek.isNone do throw "unmatched ')' in regular expression"
  if captures.maxReference > captures.total then throw "regular expression reference exceeds capture count"
  if captures.namedRefs.any (fun name => !names.contains name) then throw "unknown regular expression capture name"

end NativeJs.RegExp
