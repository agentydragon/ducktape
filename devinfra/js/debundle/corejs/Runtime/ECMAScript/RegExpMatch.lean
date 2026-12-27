module

public import CoreJS.Value.Number
public import CoreJS.Runtime.Coercion
import CoreJS.Runtime.ECMAScript.RegExp.Anchored
public import CoreJS.Runtime.ECMAScript.RegExp.Exec
public import CoreJS.State.World

public section

/-! String.match dispatches to an object's Symbol.match method. The built-in
RegExp hook handles flagless, non-global startup patterns. Calls of the
intrinsic exec method check the receiver's internal slots directly. -/

namespace CoreJS.RegExpMatch

@[match_pattern] abbrev execIdentity : HostIdentity := .intrinsic ⟨"%RegExp.prototype.exec%"⟩

structure Slots where
  receiver : WVal
  input : JSString
  source : String
  direct : Bool
  global : Bool := false
  sticky : Bool := false

inductive Pending where
  | hook (pattern : WVal) (input : JSString)
  | global (pattern : WVal) (input : JSString)
  | exec (pattern : WVal) (input : JSString)
  | index (slots : Slots)
  | source (pattern : WVal) (input : JSString) (direct : Bool)
  | flag (slots : Slots) (flag : Char) (rest : List Char)
  | lastIndex (slots : Slots)
  | updated (input : JSString) (hit : Option RegExpExec.Hit)
  | array (input : JSString) (index : Nat)
  | absent (array : WVal) (name : String) (value : WVal) (rest : List (String × WVal))
  | field (array : WVal) (remaining : List (String × WVal))
  | forward

abbrev Next := Request × Option Pending

private def key (name : String) : WVal := .prim (.str name)

/-- The inner result contains the UTF-16 index and the full match followed by
any capture. An absent outer result means the pattern is outside the fragment. -/
private def runPattern (source : String) (input : JSString) :
    Option (Option (Nat × List (Option JSString))) := do
  if source.startsWith "^" then
    return (← Anchored.run source input).map fun values => (0, values)
  if source == "\\s|\\/" then
    let characterMatches := fun unit : UInt16 => unit.toNat == 47 || Num.isSpace (Char.ofNat unit.toNat)
    return (input.units.zipIdx.find? (fun (unit, _) => characterMatches unit)).map fun (unit, index) =>
      (index, [some (JSString.ofUnits [unit])])
  let name ← source.dropSuffix? "=([^;]+)"
  let name := name.toString
  guard (!name.isEmpty && name.toList.all fun char => char.toNat < 128 && (char.isAlphanum || char == '_'))
  let literalPrefix := (JSString.text (name ++ "=")).units
  return (List.range input.units.length).findSome? fun index => do
    let rest := input.units.drop index
    guard (literalPrefix.isPrefixOf rest)
    let captured := (rest.drop literalPrefix.length).takeWhile (· != 59)
    guard (!captured.isEmpty)
    return (index, [some (JSString.ofUnits (literalPrefix ++ captured)), some (JSString.ofUnits captured)])

private def resultArray (input : JSString) (index : Nat) (values : List (Option JSString)) : Next :=
  let elements := values.map fun value => WVal.prim ((value.map Primitive.str).getD .undef)
  (.prim (.sparseArray []) elements, some (.array input index))

private def result (input : JSString) : Option RegExpExec.Hit → Next
  | none => (.done (.prim .null), none)
  | some hit => resultArray input hit.index (some hit.full :: hit.captures)

/-- [RegExpBuiltinExec](https://tc39.es/ecma262/#sec-regexpbuiltinexec)
uses ToLength even when the search ignores lastIndex. Only numeric values
are supported here. A stateful search must Set with Throw, even on a miss
with lastIndex already zero. A thrown write prevents result allocation. -/
private def execute (slots : Slots) (index : Float) : Next :=
  let stateful := slots.global || slots.sticky
  match toLength (.num index) with
  | .error _ => (.unknown "unsupported RegExp exec lastIndex", none)
  | .ok offset =>
    let start := if stateful then offset else 0
    match RegExpExec.run slots.source slots.input start slots.sticky with
    | none => (.unknown "unsupported RegExp exec pattern", none)
    | some hit =>
      if stateful then
        let next := (hit.map RegExpExec.Hit.endIndex).getD 0
        (.set slots.receiver (key "lastIndex") (.prim (.num (Float.ofNat next))), some (.updated slots.input hit))
      else result slots.input hit

private def readFlags (slots : Slots) : List Char → Next
  | flag :: rest =>
    (.prim (.regExpGet (.flag flag)) [slots.receiver], some (.flag slots flag rest))
  | [] =>
    if slots.direct then (.get slots.receiver (key "lastIndex"), some (.lastIndex slots))
    else (.get slots.receiver (key "lastIndex"), some (.index slots))

def start (message : Told) : Option Next :=
  match message with
  | .host execIdentity pattern@(.handle _) (.prim (.str input) :: _) false =>
    -- Check the brand before Get(lastIndex). Source and flags are internal
    -- slot reads, independent of shadowing getters on the receiver.
    some (.prim (.regExpGet .source) [pattern], some (.source pattern input true))
  | .host (.intrinsic ⟨"%String.prototype.match%"⟩) (.prim (.str input)) (pattern@(.handle _) :: _) false =>
    some (.get pattern (.wellKnownSymbol .matchSymbol), some (.hook pattern input))
  | .host (.intrinsic ⟨"%RegExp.prototype[%Symbol.match%]%"⟩) pattern@(.handle _) (.prim (.str input) :: _) false =>
    some (.get pattern (key "global"), some (.global pattern input))
  | _ => none

def resume (pending : Pending) (value : WVal) : Next :=
  match pending, value with
  | .hook _ _, .prim .undef | .hook _ _, .prim .null =>
    (.unknown "String.match requires a modeled Symbol.match hook", none)
  | .hook pattern input, hook => (.call hook pattern [.prim (.str input)], some .forward)
  | .global pattern input, .prim (.bool false) => (.get pattern (key "exec"), some (.exec pattern input))
  | .global .., _ => (.unknown "RegExp match requires a false global flag", none)
  | .exec pattern input, .host execIdentity =>
    -- A borrowed intrinsic exec rejects an unbranded receiver before Get(lastIndex).
    (.prim (.regExpGet .source) [pattern], some (.source pattern input false))
  | .index slots, .prim (.num _) =>
    match runPattern slots.source slots.input with
    | some none => (.done (.prim .null), none)
    | some (some (index, values)) => resultArray slots.input index values
    | none => (.unknown "unsupported RegExp match pattern", none)
  | .index .., _ => (.unknown "RegExp match needs numeric lastIndex", none)
  | .exec .., _ => (.unknown "RegExp match with a replaced exec method", none)
  | .source pattern input direct, .prim (.str source) =>
    match source.toString? with
    | some source => readFlags { receiver := pattern, input, source, direct } "dgimsuvy".toList
    | none => (.unknown "unpaired surrogate in RegExp source", none)
  | .flag slots _ rest, .prim (.bool false) => readFlags slots rest
  | .flag slots flag rest, .prim (.bool true) =>
    if !slots.direct then (.unknown "RegExp match requires a flagless pattern", none)
    else if flag == 'g' then readFlags { slots with global := true } rest
    else if flag == 'y' then readFlags { slots with sticky := true } rest
    else (.unknown "unsupported RegExp exec flag", none)
  | .lastIndex slots, .prim (.num index) => execute slots index
  | .lastIndex _, _ => (.unknown "RegExp exec needs numeric lastIndex", none)
  | .updated input hit, _ => result input hit
  | .array input index, array =>
    let fields := [("input", WVal.prim (.str input)), ("groups", WVal.prim .undef)]
    let start := WVal.prim (.num (Float.ofNat index))
    (.has (key "index") array, some (.absent array "index" start fields))
  -- RegExpBuiltinExec creates own data properties. Only use ordinary Set
  -- when there is no inherited descriptor (in particular, no setter).
  | .absent array name fieldValue rest, .prim (.bool false) =>
    (.set array (key name) fieldValue, some (.field array rest))
  | .absent .., _ => (.unknown "inherited RegExp result field", none)
  | .field array ((name, fieldValue) :: rest), _ =>
    (.has (key name) array, some (.absent array name fieldValue rest))
  | .field array [], _ => (.done array, none)
  | .forward, _ => (.done value, none)
  | _, _ => (.unknown "unexpected RegExp match observation", none)

/-- Any write issued on receiving lastIndex targets that same RegExp. The
continuation retains the actual search result across the potentially throwing
write. A miss resets the index. A hit writes the end of the match. Its
start is at or beyond the requested offset, exactly there for sticky searches. -/
theorem lastIndex_write {slots n receiver property value pending}
    (write : resume (.lastIndex slots) (.prim (.num n)) = (.set receiver property value, pending)) :
    receiver = slots.receiver ∧ property = .prim (.str "lastIndex") ∧
    (slots.global = true ∨ slots.sticky = true) ∧
    ∃ offset hit, toLength (.num n) = .ok offset ∧
      RegExpExec.run slots.source slots.input offset slots.sticky = some hit ∧
      pending = some (.updated slots.input hit) ∧
      ((hit = none ∧ value = .prim (.num (Float.ofNat 0))) ∨
       ∃ m, hit = some m ∧ offset ≤ m.index ∧ (slots.sticky = true → m.index = offset) ∧
         value = .prim (.num (Float.ofNat m.endIndex))) := by
  change execute slots n = _ at write
  cases length : toLength (.num n) with
  | error => simp [execute, length] at write
  | ok offset =>
    by_cases stateful : (slots.global || slots.sticky) = true
    · cases search : RegExpExec.run slots.source slots.input offset slots.sticky with
      | none => simp [execute, length, stateful, search] at write
      | some hit =>
        simp only [execute, length, stateful, ite_true, search, Prod.mk.injEq, Request.set.injEq] at write
        obtain ⟨⟨rfl, rfl, rfl⟩, rfl⟩ := write
        refine ⟨rfl, rfl, Bool.or_eq_true_iff.mp stateful, offset, hit, rfl, search, rfl, ?_⟩
        cases hit with
        | none => exact .inl ⟨rfl, rfl⟩
        | some m =>
          have pos := RegExpExec.run_position search
          exact .inr ⟨m, rfl, pos.1, pos.2, rfl⟩
    · cases search : RegExpExec.run slots.source slots.input 0 slots.sticky with
      | none => simp [execute, length, stateful, search] at write
      | some hit => cases hit <;> simp [execute, length, stateful, search, result, resultArray] at write

end CoreJS.RegExpMatch

end
