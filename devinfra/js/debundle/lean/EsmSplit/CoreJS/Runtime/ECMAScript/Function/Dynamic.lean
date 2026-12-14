module

public import EsmSplit.CoreJS.World
import NativeJs.Lexer

public section

namespace CoreJS.DynamicFunction

/-- The empty body or a single non-strict
[ReturnStatement](https://tc39.es/ecma262/#sec-return-statement). -/
inductive Body where
  | empty
  | thisValue
  | boolean (value : Bool)
  | null

/-- Recognize a whole FunctionBody with the JS lexer. A hashbang is legal only
at the start of a script or module. Reject escaped keywords, the restricted
line break after `return`, directive prologues and any trailing statement.
No supplied source is executed or interpolated into another program. -/
private def parse (source : JSString) : Option Body := do
  let text ← source.toString?
  if text.isEmpty then return .empty
  guard (!text.startsWith "#!")
  let (keyword, cursor) ← (NativeJs.scan (.start text) false).toOption
  guard (keyword.kind == .word "return" && !keyword.escaped)
  let (expr, cursor) ← (NativeJs.scan cursor false).toOption
  guard (!expr.lineBreak && !expr.escaped)
  let body ← match expr.kind with
    | .word "this" => some Body.thisValue
    | .word "true" => some (.boolean true)
    | .word "false" => some (.boolean false)
    | .word "null" => some .null
    | _ => none
  let (endToken, cursor) ← (NativeJs.scan cursor false).toOption
  if endToken.kind == .punct ";" then
    let (last, _) ← (NativeJs.scan cursor false).toOption
    guard (last.kind == .eof)
  else guard (endToken.kind == .eof)
  return body

def identity (index : Nat) : String := s!"CoreJS.dynamicFunction.{index}"

def index? (name : String) : Option Nat := do
  let index ← (← name.dropPrefix? "CoreJS.dynamicFunction.").toString.toNat?
  guard (name == identity index)
  return index

def isIdentity (name : String) : Bool := (index? name).isSome

/-- [OrdinaryCallBindThis](https://tc39.es/ecma262/#sec-ordinarycallbindthis)
substitutes the realm's global this value, the host identity `global`, on
nullish receivers. A program
object already has the required identity. Decline primitive boxing and
opaque receivers. The closed literals cannot observe the receiver. -/
private def applyBody (global : String) (body : Body) (receiver : WVal) : Request :=
  match body, receiver with
  | .empty, _ => .done (.prim .undef)
  | .boolean value, _ => .done (.prim (.bool value))
  | .null, _ => .done (.prim .null)
  | .thisValue, .prim .undef | .thisValue, .prim .null => .done (.host global)
  | .thisValue, .handle _ => .done receiver
  | .thisValue, _ => .unknown "unsupported dynamic function receiver"

/-- [CreateDynamicFunction](https://tc39.es/ecma262/#sec-createdynamicfunction)
in the bare reference realm, where HostEnsureCanCompileStrings permits
compilation. One primitive string needs no observable coercion and supplies
no formal parameters. Calling the intrinsic or using it as its own new target
selects the fixed %Function.prototype%. A fresh host identity preserves
allocation and prevents unsupported function reflection from guessing values.
Only the allocated function can invoke the body, without lexical captures.
Construction through the result and alternative new targets stay unsupported. -/
def start (global : String) (msg : Told) (bodies : Array Body) : Option (Request × Array Body) := do
  let .host name receiver args construct := msg | none
  if name == IntrinsicName.function then
    if construct then
      let .host IntrinsicName.function := receiver | none
    let [.prim (.str source)] := args | none
    let body ← parse source
    return (.done (.host (identity bodies.size)), bodies.push body)
  guard (!construct)
  let body ← bodies[← index? name]?
  return (applyBody global body receiver, bodies)

/-- A call and construction with the intrinsic new target each allocate the
next registry slot for exactly one empty source string. -/
theorem empty_compile (global : String) (before : Array Body) (receiver : WVal) :
    let allocated := some (Request.done (.host (identity before.size)), before.push .empty)
    start global (.host IntrinsicName.function receiver [.prim (.str (.text ""))] false) before = allocated ∧
    start global (.host IntrinsicName.function (.host IntrinsicName.function) [.prim (.str (.text ""))] true)
      before = allocated := by
  exact ⟨rfl, rfl⟩

/-- Calling a registered empty body ignores the receiver and already
evaluated arguments, returns undefined, and leaves every slot intact. -/
theorem empty_call {global name : String} {i : Nat} {bodies : Array Body}
    (call : name ≠ IntrinsicName.function) (index : index? name = some i)
    (found : bodies[i]? = some .empty) (receiver : WVal) (args : List WVal) :
    start global (.host name receiver args false) bodies = some (.done (.prim .undef), bodies) := by
  simp [start, call, index, found, guard, applyBody]

/-- A successful invocation cannot select a different program object,
expose a capture or change the function registry. A returned global object
requires a nullish receiver. This is a property of the host dispatcher,
independent of which source strings the lexer accepts. -/
theorem call_result {global name receiver args before after value}
    (call : name ≠ IntrinsicName.function)
    (ok : start global (.host name receiver args false) before = some (.done value, after)) :
    after = before ∧
      (value = .prim .undef ∨ value = .prim .null ∨ (∃ b, value = .prim (.bool b)) ∨
       (value = .host global ∧ (receiver = .prim .undef ∨ receiver = .prim .null)) ∨
       (∃ k, receiver = .handle k ∧ value = .handle k)) := by
  cases index : index? name with
  | none => simp [start, call, index] at ok
  | some i =>
    cases found : before[i]? with
    | none => simp [start, call, index, found] at ok
    | some body =>
      have h : applyBody global body receiver = .done value ∧ before = after := by
        simpa [start, call, index, found, guard] using ok
      refine ⟨h.2.symm, ?_⟩
      have result := h.1
      unfold applyBody at result
      split at result <;> grind

end CoreJS.DynamicFunction

end
