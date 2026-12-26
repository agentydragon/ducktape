module

public import EsmSplit.CoreJS.Runtime.ECMAScript.SpecRealm.Heap
public import EsmSplit.CoreJS.Runtime.ECMAScript.String.CodeUnits
public import EsmSplit.CoreJS.State

@[expose] public section

namespace CoreJS.StringReplace

variable {W : World}

/-- GetSubstitution with no captures. Only $$, $&, $` and $' consume
two units. Count expanded units before copying a possibly repeated slice. -/
def expand (before matched after : List UInt16) : List UInt16 → Nat → List UInt16 → Option (List UInt16)
  | [], _, acc => some acc.reverse
  | 36 :: next :: rest, budget, acc => do
    let piece := match next with
      | 36 => [36]
      | 38 => matched
      | 96 => before
      | 39 => after
      | _ => [36, next]
    let n := piece.length
    guard (n ≤ budget)
    expand before matched after rest (budget - n) (piece.reverse ++ acc)
  | u :: rest, budget, acc => do
    guard (budget > 0)
    expand before matched after rest (budget - 1) (u :: acc)

/-- String search selects a single leftmost match, including the empty
needle at zero. Bound the naive search and the complete output separately. -/
def replace (text search replacement : JSString) : Option JSString := do
  let input := text.units
  let needle := search.units
  let template := replacement.units
  guard ((input.length + 1) * (needle.length + 1) ≤ 1048576 &&
    input.length ≤ 65536 && template.length ≤ 65536)
  let some i := stringIndexOf input needle 0 | return text
  let before := input.take i
  let after := input.drop (i + needle.length)
  let piece ← expand before needle after template (65536 - before.length - after.length) []
  return JSString.ofUnits (before ++ piece ++ after)

/-- GetMethod(search, @@replace) can reach a descriptor on either live
prototype. Only bypass it when the complete lookup is an ordinary miss. -/
def unhooked (s : State W) : Bool :=
  (s.objAt SpecRealm.stringPrototype).any (fun o =>
      o.proto == some objectProto && o.integerView.isNone && o.proxy.isNone &&
        (o.props.lookup (.symbol (.wellKnown .replace))).isNone) &&
    (s.objAt objectProto).any (fun o =>
      o.proto.isNone && o.integerView.isNone && o.proxy.isNone &&
        (o.props.lookup (.symbol (.wellKnown .replace))).isNone)

def args? (name : String) (receiver : Val) (args : List Val) : Option (JSString × JSString × JSString) :=
  if name == "%String.prototype.replace%" then
    match receiver, args with
    | .str text, [.str search, .str replacement] => some (text, search, replacement)
    | _, _ => none
  else none

def run (text search replacement : JSString) : M W Val := fun s =>
  if unhooked s then
    match replace text search replacement with
    | some result => .ok (.str result) s
    | none => .unknown (.model "string replacement work limit") s
  else .unknown (.model "string replacement requires absent Symbol.replace") s

end CoreJS.StringReplace

end
