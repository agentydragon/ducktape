module

public import CoreJS.Runtime.ECMAScript.SpecRealm.Heap
public import CoreJS.Runtime.ECMAScript.String.CodeUnits
public import CoreJS.State.Basic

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
def replace (text search replacement : JSString) : Except ResourceLimit JSString := do
  let input := text.units
  let needle := search.units
  let template := replacement.units
  let maxUnits := 65536
  let maxWork := 1048576
  let work := (input.length + 1) * (needle.length + 1)
  if input.length > maxUnits then throw ⟨.stringReplaceInput, maxUnits, some input.length⟩
  if template.length > maxUnits then throw ⟨.stringReplaceTemplate, maxUnits, some template.length⟩
  if work > maxWork then throw ⟨.stringReplaceSearch, maxWork, some work⟩
  let some i := stringIndexOf input needle 0 | return text
  let before := input.take i
  let after := input.drop (i + needle.length)
  let some piece := expand before needle after template (maxUnits - before.length - after.length) []
    | throw ⟨.stringReplaceOutput, maxUnits, none⟩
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

def args? (name : HostIdentity) (receiver : Val) (args : List Val) : Option (JSString × JSString × JSString) :=
  if name == (.intrinsic ⟨"%String.prototype.replace%"⟩) then
    match receiver, args with
    | .str text, [.str search, .str replacement] => some (text, search, replacement)
    | _, _ => none
  else none

def run (text search replacement : JSString) : M W Val := fun s =>
  if unhooked s then
    match replace text search replacement with
    | .ok result => .ok (.str result) s
    | .error bound => .unknown (.resource bound) s
  else .unknown (.model "string replacement requires absent Symbol.replace") s

end CoreJS.StringReplace

end
