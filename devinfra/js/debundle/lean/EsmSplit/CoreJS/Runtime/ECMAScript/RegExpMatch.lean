module

public import EsmSplit.CoreJS.Number
public import EsmSplit.CoreJS.World

public section

/-! String.match dispatches to an object's Symbol.match method. The built-in
RegExp hook handles two flagless, non-global startup pattern forms. -/

namespace CoreJS.RegExpMatch

inductive Pending where
  | hook (pattern : WVal) (input : JSString)
  | global (pattern : WVal) (input : JSString)
  | exec (pattern : WVal) (input : JSString)
  | source (pattern : WVal) (input : JSString)
  | flag (pattern : WVal) (input : JSString) (source : String) (rest : List Char)
  | array (input : JSString) (index : Nat)
  | field (array : WVal) (remaining : List (String × WVal))
  | forward

abbrev Next := Request × Option Pending

private def key (name : String) : WVal := .prim (.str name)

/-- The inner result contains the UTF-16 index and the full match followed by
any capture. An absent outer result means the pattern is outside the fragment. -/
private def runPattern (source : String) (input : JSString) :
    Option (Option (Nat × List JSString)) := do
  if source == "\\s|\\/" then
    let characterMatches := fun unit : UInt16 => unit.toNat == 47 || Num.isSpace (Char.ofNat unit.toNat)
    return (input.units.zipIdx.find? (fun (unit, _) => characterMatches unit)).map fun (unit, index) =>
      (index, [JSString.ofUnits [unit]])
  let name ← source.dropSuffix? "=([^;]+)"
  let name := name.toString
  guard (!name.isEmpty && name.toList.all fun char => char.toNat < 128 && (char.isAlphanum || char == '_'))
  let literalPrefix := (JSString.text (name ++ "=")).units
  return (List.range input.units.length).findSome? fun index => do
    let rest := input.units.drop index
    guard (literalPrefix.isPrefixOf rest)
    let captured := (rest.drop literalPrefix.length).takeWhile (· != 59)
    guard (!captured.isEmpty)
    return (index, [JSString.ofUnits (literalPrefix ++ captured), JSString.ofUnits captured])

private def readFlags (pattern : WVal) (input : JSString) (source : String) : List Char → Next
  | flag :: rest => (.prim (.regExpGet (.flag flag)) [pattern], some (.flag pattern input source rest))
  | [] =>
    match runPattern source input with
    | some none => (.done (.prim .null), none)
    | some (some (index, values)) =>
      (.prim (.sparseArray []) (values.map fun value => .prim (.str value)), some (.array input index))
    | none => (.unknown "unsupported RegExp match pattern", none)

def start (message : Told) : Option Next :=
  match message with
  | .host "String.prototype.match" (.prim (.str input)) (pattern@(.handle _) :: _) false =>
    some (.get pattern (.wellKnownSymbol .matchSymbol), some (.hook pattern input))
  | .host "RegExp.prototype[Symbol.match]" pattern@(.handle _) (.prim (.str input) :: _) false =>
    some (.get pattern (key "global"), some (.global pattern input))
  | _ => none

def resume (pending : Pending) (value : WVal) : Next :=
  match pending, value with
  | .hook _ _, .prim .undef | .hook _ _, .prim .null =>
    (.unknown "String.match requires a modeled Symbol.match hook", none)
  | .hook pattern input, hook => (.call hook pattern [.prim (.str input)], some .forward)
  | .global pattern input, .prim (.bool false) => (.get pattern (key "exec"), some (.exec pattern input))
  | .global .., _ => (.unknown "RegExp match requires a false global flag", none)
  | .exec pattern input, .host "RegExp.prototype.exec" =>
    (.prim (.regExpGet .source) [pattern], some (.source pattern input))
  | .exec .., _ => (.unknown "RegExp match with a replaced exec method", none)
  | .source pattern input, .prim (.str source) =>
    match source.toString? with
    | some source => readFlags pattern input source "dgimsuvy".toList
    | none => (.unknown "unpaired surrogate in RegExp source", none)
  | .flag pattern input source rest, .prim (.bool false) => readFlags pattern input source rest
  | .flag .., _ => (.unknown "RegExp match requires a flagless pattern", none)
  | .array input index, array =>
    let fields := [("input", WVal.prim (.str input)), ("groups", WVal.prim .undef)]
    (.set array (key "index") (.prim (.num (Float.ofNat index))), some (.field array fields))
  | .field array ((name, fieldValue) :: rest), _ =>
    (.set array (key name) fieldValue, some (.field array rest))
  | .field array [], _ => (.done array, none)
  | .forward, _ => (.done value, none)
  | _, _ => (.unknown "unexpected RegExp match observation", none)

end CoreJS.RegExpMatch

end
