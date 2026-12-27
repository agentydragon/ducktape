module

import CoreJS.State.ResourceReport
public import CoreJS.Lowering.FromESTree
public import CoreJS.Machine.Basic
public import CoreJS.HostContract.NodeGlobals
public import CoreJS.Value.ShowVal
public import ESTree.Units

public section

/-!
# CoreJS: the `corejs` executable

`corejs --ast dumps.jsonl` runs annotated ESTree dumps and prints one JSON object per line.
`end` is `normal`, `throw`, `unknown`, `fuel`, `violated` or `malformed`. `out` has one entry
for each `console.log`. `detail` describes a thrown value as `differential.mjs` describes
Node's, or gives the reason for a stop. `region` is 1 + the identity of the statement
it ended in, or zero outside a unit. `order` gives the module evaluation order.
`pendingJobs` counts the remaining promise jobs and is null for outcomes without a state.

Each input line is an entry module,
optionally with `"entry"`, its filename (default `main`), and `"providers"`: its relative dependencies by
resolved filename, which may import the entry back. The entry point in
`Exe/Main.lean` lowers them through `LinkedInput.program`, the lowering that certification uses.
An async activation suspends at `await` and the runner drains queued jobs after the last unit.
An unsupported AST produces a `malformed` result with its reason.

`corejs --ast-ecmascript dumps.jsonl` uses a fresh standalone realm. Its integer typed-array
bindings live in the heap. Other ambient reads use the ECMAScript world. No recording is
accepted. Unsupported operations stop with `unknown`.

**The default world of a run** is a recording. A program may come with `"world": [call, …]`, the calls of host functions that
a run of the program in Node made, in order, each with how it ended. The model runs in the world that answers exactly
those calls: the next call of the model has to be the next one of the recording, the same function with the same
receiver and arguments, and ends as it did there. `world` in the output says where the model's calls left the
recording, if they did, and `left` how many recorded calls the model did not make. A call of a host value that hands
the world objects follows `"hostScripts"` (`hostLeft`: those it did not reach), and `"hostMembers"` lists the members of
host values the world reads as host values, and `"hostTypes"`
what `typeof` gives for host values. `"hostInObjects"` classifies identities whose property presence can be observed;
`"hostIn"` records the actual true or false result for each named string key, with missing pairs left unknown. A recording with
`"disposeSymbol"`/`"asyncDisposeSymbol": true` supplies the stable, effect-free observation of that well-known symbol,
which older realms lack, and `"keyForRegistry": true` that of the unreplaced `Symbol.keyFor`.

The model reads the globals of a Node module (`NodeGlobals.extend`): known built-ins have their modeled identities;
other host reads and calls use the recording.
-/

open Lean (Json)

namespace CoreJS

/-- A call of a host function in a recording, and how it ended. -/
structure Recorded where
  fn : HostIdentity
  this : Primitive
  args : List Primitive
  result : HostResult

/-- Requests for one part of opaque code, with Node expectations for its own-key responses. -/
structure Script where
  steps : List Request
  expectedKeys : List (List String) := []

/-- A recorded answer to the `in` operator for a host-owned object. -/
structure HostInObservation where
  receiver : HostIdentity
  key : String
  present : Bool
  deriving DecidableEq, Repr

/-- A running script and its registers. Register 0 is the callee, 1 is `this`, then the arguments, then each answer. -/
structure Conversation extends Script where
  regs : Array WVal

/-- The scripted part of opaque code: `(code, part)` and its requests, in which `WVal.handle k` stands for register
`k`. -/
structure ScriptKey where
  code : Nat
  part : Nat
  deriving DecidableEq, Repr

abbrev Scripts :=
  List (ScriptKey × Script)

/-- All data decoded from one replay input line. -/
structure ReplayInput where
  program : Program
  calls : List Recorded
  scripts : Scripts
  refs : List (HostRef × HostIdentity)
  hostScripts : List (HostIdentity × Script)
  hostTypes : List (HostIdentity × TypeofTag)
  hostInObjects : List HostIdentity
  hostIn : List HostInObservation

/-- Where a replay stands: the calls that are left, the first call of the model that was not the recorded one, and
the conversations about opaque code that are under way, innermost first. -/
structure Replay where
  left : List Recorded
  problem : Option String := none
  scripts : Scripts := []
  /-- What the world does for each call of a host value (`Told.host`), in the order of the calls. -/
  hostScripts : List (HostIdentity × Script) := []
  talks : List Conversation := []

/-- A request of a script with its registers filled in. -/
def Request.fill (regs : Array WVal) (r : Request) : Request :=
  let v : WVal → WVal := fun
    | .handle k => regs.getD k (.prim .undef)
    | w => w
  match r with
  | .done x => .done (v x)
  | .throw x => .throw (v x)
  | .unknown why => .unknown why
  | .resource bound => .resource bound
  | .readVar i => .readVar i
  | .writeVar i x => .writeVar i (v x)
  | .initVar i x => .initVar i (v x)
  | .enqueueMicrotask callback => .enqueueMicrotask (v callback)
  | .get o k => .get (v o) (v k)
  | .set o k x => .set (v o) (v k) (v x)
  | .delete o k => .delete (v o) (v k)
  | .has k o => .has (v k) (v o)
  | .keys o => .keys (v o)
  | .stringKeys o => .stringKeys (v o)
  | .numericArray o => .numericArray (v o)
  | .setEntry receiver index => .setEntry (v receiver) index
  | .call f this args => .call (v f) (v this) (args.map v)
  | .construct f args => .construct (v f) (args.map v)
  | .newObject proto => .newObject (proto.map v)
  | .newError kind message => .newError kind message
  | .newIntegerView name backing length target => .newIntegerView name backing length (v target)
  | .newFunction part name length constructor => .newFunction part name length constructor
  | .arraySortReplay observation receiver comparator => .arraySortReplay observation (v receiver) (v comparator)
  | .prim p args => .prim p (args.map v)

/-- The next request of the innermost conversation. One that ends the code ends the conversation. -/
def Replay.next (st : Replay) : Request × Replay :=
  match st.talks with
  | [] => (.unknown "world: no conversation is under way", st)
  | c :: rest =>
    match c.steps with
    | [] =>
      if c.expectedKeys.isEmpty then (.done (.prim .undef), { st with talks := rest })
      else (.unknown "model: script ended before its expected own keys", st)
    | r :: more =>
      match r.fill c.regs with
      | .done x =>
        if c.expectedKeys.isEmpty then (.done x, { st with talks := rest })
        else (.unknown "model: script ended before its expected own keys", st)
      | .throw x => (.throw x, { st with talks := rest })
      | .unknown why => (.unknown why, { st with talks := rest })
      | r => (r, { st with talks := { c with steps := more } :: rest })

/-- What the innermost conversation is told. A throw ends it with the same throw: a script catches nothing. -/
def Replay.told (told : Told) (st : Replay) : Request × Replay :=
  match told, st.talks with
  | .run code part callee this args _, talks =>
    match st.scripts.lookup { code, part } with
    | none => (.unknown s!"world: no script for part {part} of opaque code {code}", st)
    | some script =>
      Replay.next
        { st with
          talks := { toScript := script, regs := #[callee, this] ++ args.toArray } :: talks }
  | .host fn this args construct, talks =>
    match st.hostScripts with
    | (expected, script) :: rest =>
      if expected == fn then
        Replay.next
          { st with
            hostScripts := rest,
            talks := { toScript := script, regs := #[.host fn, this] ++ args.toArray } :: talks }
      else (.unknown s!"world: the model calls host function {fn}, Node called {expected}", st)
    | [] => (.unknown (if construct then s!"host value {fn} is constructed" else s!"host function {fn} is called"), st)
  | .value v, c :: rest => Replay.next { st with talks := { c with regs := c.regs.push v } :: rest }
  | .keys keys, c :: rest =>
    match c.expectedKeys with
    | expected :: more =>
      if keys == expected then
        Replay.next
          { st with
            talks :=
              { c with
                  expectedKeys := more, regs := c.regs.push (.prim .undef) } ::
                rest }
      else (.unknown s!"model: own keys {repr keys}, expected {repr expected}", st)
    | [] => (.unknown "model: own keys have no Node expectation", st)
  | .threw v, _ :: rest => (.throw v, { st with talks := rest })
  | .numbers _, _ => (.unknown "model: a numeric array snapshot has no Node expectation", st)
  | .setEntry _, _ => (.unknown "model: a Set entry has no Node expectation", st)
  | _, [] => (.unknown "world: no conversation is under way", st)

def samePrimitive : Primitive → Primitive → Bool
  | .undef, .undef | .null, .null => true
  | .bool a, .bool b => a == b
  | .bigint a, .bigint b => a == b
  | .num a, .num b => (a.isNaN && b.isNaN) || a.toBits == b.toBits
  | .str a, .str b => a == b
  | _, _ => false

def samePrimitives : List Primitive → List Primitive → Bool
  | [], [] => true
  | a :: as, b :: bs => samePrimitive a b && samePrimitives as bs
  | _, _ => false

def showPrimitive : Primitive → String
  | .undef => "undefined"
  | .null => "null"
  | .bool b => toString b
  | .bigint n => toString n ++ "n"
  | .num n => Num.toString n
  | .str s => s.quote

def showCall (fn : HostIdentity) (this : Primitive) (args : List Primitive) : String :=
  s!"{fn} on {showPrimitive this} with ({", ".intercalate (args.map showPrimitive)})"

/-- The world a recording describes. A call that is not the next recorded one stops the replay and throws. -/
def replay (calls : List Recorded) (scripts : Scripts := [])
    (refs : List (HostRef × HostIdentity) := []) (hostScripts : List (HostIdentity × Script) := [])
    (hostTypes : List (HostIdentity × TypeofTag) := []) (hostInObjects : List HostIdentity := [])
    (hostIn : List HostInObservation := []) : World
    where
  σ := Replay
  init := { left := calls, scripts, hostScripts }
  talk := Replay.told
  hostTypeof name := (hostTypes.lookup name).map TypeofTag.text
  hostRef ref st := (refs.lookup ref).map fun identity => (.identity identity, st)
  hostInObject := hostInObjects.contains
  hostIn name key st := (hostIn.find? fun observation => observation.receiver == name && observation.key == key).map
    fun observation => (observation.present, st)
  step fn this args st :=
    let stop (why : String) : HostResult × Replay :=
      (.throw (.str "world: not the recorded call"),
        { st with
          left := [], problem := st.problem.or (some why) })
    match st.left with
    | r :: rest =>
      if r.fn == fn && samePrimitive r.this this && samePrimitives r.args args then
        (r.result, { st with left := rest })
      else
        stop s!"the model calls {showCall fn this args}, Node called {showCall r.fn r.this r.args}"
    | [] =>
      stop s!"the model calls {showCall fn this args} after Node's last call"

namespace Decode

/-- A primitive: `["u"]`, `["n"]`, `["b", true]`, `["d", bits]`, `["bi", decimal]` for a BigInt, `["s", text]`
with well-formed Unicode text, or `["s16", units]` with the UTF-16 code units of any string. -/
def primitive (j : Json) : Except String Primitive := do
  match (← j.getArr?).toList with
  | [.str "u"] =>
    pure .undef
  | [.str "n"] =>
    pure .null
  | [.str "b", b] =>
    .bool <$> b.getBool?
  | [.str "d", .str hex] =>
    match Num.natOf 16 hex.toList with
    | some bits =>
      pure (.num (Float.ofBits bits.toUInt64))
    | none =>
      throw s!"not the bits of a number: {hex}"
  | [.str "bi", .str decimal] =>
    match decimal.toInt? with
    | some n => pure (.bigint n)
    | none => throw s!"not a BigInt in decimal: {decimal}"
  | [.str "s", .str s] =>
    pure (.str s)
  | [.str "s16", .arr units] =>
    let units ← units.toList.mapM fun unit => do
      let unit ← unit.getNat?
      unless unit < 0x10000 do
        throw s!"not a UTF-16 code unit: {unit}"
      pure unit.toUInt16
    pure (.str (JSString.ofUnits units))
  | _ =>
    throw "a primitive was expected"

def errorKind : String → Except String ErrorKind
  | "TypeError" => pure .type
  | "ReferenceError" => pure .reference
  | "SyntaxError" => pure .syntax
  | "RangeError" => pure .range
  | "URIError" => pure .uri
  | "EvalError" => pure .eval
  | name => throw s!"an error the model has no kind for: {name}"

/-- A call records a return, throw, engine error, or an unrepresentable host result. -/
def recorded (j : Json) : Except String Recorded := do
  let fn := SpecRealm.hostName (← j.getObjValAs? String "fn")
  let this ← j.getObjVal? "this" >>= primitive
  let args ← (← j.getObjVal? "args" >>= Json.getArr?).toList.mapM primitive
  let result ←
    match j.getObjVal? "ret", j.getObjVal? "throw", j.getObjVal? "error",
      j.getObjVal? "unknown" with
    | .ok v, _, _, _ =>
      .ret <$> primitive v
    | _, .ok v, _, _ =>
      .throw <$> primitive v
    | _, _, .ok (.str name), _ =>
      (.error · "") <$> errorKind name
    | _, _, _, .ok (.str why) =>
      pure (.unknown why)
    | _, _, _, _ =>
      throw s!"the recorded call of {fn} has no ending"
  pure { fn, this, args, result }

/-- A value in a script: a primitive as in a recording, `["r", k]` for register `k`, or `["h", name]` for the host
value `name` (an object of the world's own, such as one a host constructor made). -/
def wval (j : Json) : Except String WVal :=
  match j.getArr? with
  | .ok #[.str "r", k] => do
    pure (.handle (← k.getNat?))
  | .ok #[.str "h", .str name] =>
    pure (.host (SpecRealm.hostName name))
  | _ =>
    .prim <$> primitive j

def primName : String → Except String Prim
  | "log" => pure .log
  | "valueTypeof" => pure .valueTypeof
  | "isConcatSpreadable" => pure .isConcatSpreadable
  | "defineProperties" => pure .defineProperties
  | "defineProperty" => pure .defineProperty
  | "getOwnPropertyDescriptor" => pure .getOwnPropertyDescriptor
  | "hasOwnProperty" => pure .hasOwnProperty
  | "create" => pure .create
  | "getPrototypeOf" => pure .getPrototypeOf
  | "setPrototypeOf" => pure .setPrototypeOf
  | p => throw s!"not a standard function of the model: {p}"

/-- A request of a script: `[op, operand…]`. -/
def request (j : Json) : Except String Request := do
  match (← j.getArr?).toList with
  | [.str "done", x] =>
    .done <$> wval x
  | [.str "throw", x] =>
    .throw <$> wval x
  | [.str "unknown", .str why] =>
    pure (.unknown why)
  | [.str "readVar", i] =>
    .readVar <$> i.getNat?
  | [.str "writeVar", i, x] =>
    do
      pure (.writeVar (← i.getNat?) (← wval x))
  | [.str "initVar", i, x] =>
    do
      pure (.initVar (← i.getNat?) (← wval x))
  | [.str "get", o, k] =>
    do
      pure (.get (← wval o) (← wval k))
  | [.str "set", o, k, x] =>
    do
      pure (.set (← wval o) (← wval k) (← wval x))
  | [.str "delete", o, k] =>
    do
      pure (.delete (← wval o) (← wval k))
  | [.str "has", k, o] =>
    do
      pure (.has (← wval k) (← wval o))
  | [.str "keys", o] =>
    .keys <$> wval o
  | .str "call" :: f :: this :: args =>
    do
      pure (.call (← wval f) (← wval this) (← args.mapM wval))
  | .str "construct" :: f :: args =>
    do
      pure (.construct (← wval f) (← args.mapM wval))
  | [.str "newObject"] =>
    pure (.newObject none)
  | [.str "newObject", p] =>
    do
      pure (.newObject (some (← wval p)))
  | [.str "newFunction", part, .str name, length, .bool constructor] =>
    do
      pure (.newFunction (← part.getNat?) name (← length.getNat?) constructor)
  | .str "prim" :: .str p :: args =>
    do
      pure (.prim (← primName p) (← args.mapM wval))
  | _ =>
    throw s!"not a request of a script: {j.compress}"

/-- `{"steps": [request, …], "expectedKeys": [[key, …], …]}`; the expected keys are optional. -/
def script (s : Json) : Except String Script := do
  let expectedKeys ←
    match s.getObjVal? "expectedKeys" with
    | .ok j =>
      (← j.getArr?).toList.mapM fun keys => do
          (← keys.getArr?).toList.mapM Json.getStr?
    | .error _ =>
      pure []
  pure { steps := ← (← s.getObjVal? "steps" >>= Json.getArr?).toList.mapM request, expectedKeys }

/-- `"scripts": [{"code", "part", "steps": [request, …]}, …]`: what the world does for opaque code. -/
def scripts (j : Json) : Except String Scripts :=
  match j.getObjVal? "scripts" with
  | .ok all => do
    (← all.getArr?).toList.mapM fun s => do
        pure ({ code := ← s.getObjValAs? Nat "code", part := ← s.getObjValAs? Nat "part" }, ← script s)
  | .error _ => pure []

/-- `"hostScripts": [{"fn", "steps": [request, …]}, …]`: what the world does for each call of a host value that the
model hands to it (`Told.host`), in call order. Register 0 is the host value, 1 is `this`, then the arguments. -/
def hostScripts (j : Json) : Except String (List (HostIdentity × Script)) :=
  match j.getObjVal? "hostScripts" with
  | .ok all => do
    (← all.getArr?).toList.mapM fun s => do
        pure (SpecRealm.hostName (← s.getObjValAs? String "fn"), ← script s)
  | .error _ => pure []

/-- `"hostTypes": [[name, type], …]`: what `typeof` gives for each host value the world names. -/
def typeofTag (text : String) : Except String TypeofTag :=
  match TypeofTag.parse? text with
  | some tag => pure tag
  | none => throw s!"not a typeof result: {text}"

/-- `"hostTypes": [[name, type], …]`: what `typeof` gives for each host value the world names. -/
def hostTypes (j : Json) : Except String (List (HostIdentity × TypeofTag)) :=
  match j.getObjVal? "hostTypes" with
  | .ok all => do
    (← all.getArr?).toList.mapM fun t => do
        match (← t.getArr?).toList with
        | [.str name, .str type] => pure (SpecRealm.hostName name, ← typeofTag type)
        | _ => throw s!"not a host type: {t.compress}"
  | .error _ => pure []

/-- `"hostInObjects": [name, …]` classifies host identities whose `in` may be observed. -/
def hostInObjects (j : Json) : Except String (List HostIdentity) :=
  match j.getObjVal? "hostInObjects" with
  | .ok all => do
    return (← (← all.getArr?).toList.mapM Json.getStr?).map SpecRealm.hostName
  | .error _ => pure []

/-- `"hostIn": [[receiver, key, present], …]` records actual property presence, including absence. -/
def hostIn (j : Json) : Except String (List HostInObservation) :=
  match j.getObjVal? "hostIn" with
  | .ok all => do
    (← all.getArr?).toList.mapM fun item => do
      match (← item.getArr?).toList with
      | [receiver, key, present] =>
        let receiver := SpecRealm.hostName (← receiver.getStr?)
        let key ← key.getStr?
        let present ← present.getBool?
        pure { receiver, key, present }
      | _ => throw s!"not a host in observation: {item.compress}"
  | .error _ => pure []

/-- The recording that comes with a program, if one does. -/
def world (j : Json) : Except String (List Recorded) :=
  match j.getObjVal? "world" with
  | .ok calls => do
    (← calls.getArr?).toList.mapM recorded
  | .error _ => pure []

def hostRefs (j : Json) : Except String (List (HostRef × HostIdentity)) := do
  let observed key :=
    match j.getObjVal? key with
    | .ok value => value.getBool?
    | .error _ => pure false
  -- `symbolMember` observes only a well-known symbol that is not in every realm.
  let symbols ← (WellKnownSymbol.all.filter (!·.inEveryRealm)).filterM fun sym => observed s!"{sym.member}Symbol"
  let symbolRefs := symbols.map fun sym => (HostRef.property IntrinsicName.symbol sym.member, HostIdentity.intrinsic (.ofHandle sym.identity))
  let keyFor := if ← observed "keyForRegistry" then
      [(.property IntrinsicName.symbol "keyFor", IntrinsicName.symbolKeyFor)]
    else []
  -- `"hostMembers": [[receiver, key], …]`: a member of a host value that reads as the host value `receiver.key`.
  let members ←
    match j.getObjVal? "hostMembers" with
    | .ok all =>
      (← all.getArr?).toList.mapM fun m => do
        match (← m.getArr?).toList with
        | [.str receiver, .str key] =>
          pure (HostRef.property (SpecRealm.hostName receiver) key, SpecRealm.hostName s!"{receiver}.{key}")
        | _ => throw s!"not a host member: {m.compress}"
    | .error _ => pure []
  return symbolRefs ++ keyFor ++ members

/-- Decode a complete recording into a named value so its components cannot be reordered. -/
def replayInput (j : Json) (decode : Json → Scripts → Except String Program) : Except String ReplayInput := do
  let scripts ← Decode.scripts j
  let program ← decode j scripts
  return {
    program
    calls := ← Decode.world j
    scripts
    refs := ← Decode.hostRefs j
    hostScripts := ← Decode.hostScripts j
    hostTypes := ← Decode.hostTypes j
    hostInObjects := ← Decode.hostInObjects j
    hostIn := ← Decode.hostIn j
  }

end Decode

/-- Describe a thrown value for the Node comparison. Fresh symbols are identified by type here;
their identity is observable inside the program. -/
def describe {W : World} (s : State W) : Val → String
  | .undef => "undefined"
  | .null => "null"
  | .bool b => if b then "boolean:true" else "boolean:false"
  | .bigint n => "bigint:" ++ toString n
  | .num n => "number:" ++ Num.toString n
  | .str x => "string:" ++ toString x
  | .symbol (.wellKnown sym) => s!"symbol:Symbol({sym.description})"
  | .symbol (.fresh _) => "symbol"
  | .symbol (.registered key) => s!"symbol:Symbol({key})"
  | .obj a => if isCallable s (.obj a) then "function" else "object"
  | .error .type _ => "TypeError"
  | .error .reference _ => "ReferenceError"
  | .error .syntax _ => "SyntaxError"
  | .error .range _ => "RangeError"
  | .error .uri _ => "URIError"
  | .error .eval _ => "EvalError"
  | .host _ => "host"
  | .checkerSymbol _ _ => "checker-symbol"

/-- Only completed, thrown and unknown outcomes have a final state. -/
private def report {W : World} (order : List String) (s : State W) (world : Replay)
    (ending detail : String) (pendingJobs : Option Nat) (bound : Option ResourceLimit := none) : String :=
  (Json.mkObj <|
      [("out", Json.arr (s.out.map Json.str)), ("end", ending), ("detail", detail),
        ("region", s.region), ("order", Json.arr (order.toArray.map Json.str)),
        ("world", world.problem.getD ""), ("left", world.left.length),
        ("hostLeft", world.hostScripts.length), ("handed", s.world.handed.size),
        ("pendingJobs", Lean.toJson pendingJobs)] ++
        bound.toList.map fun limit => ("resource", limit.toJson)).compress

private def runAndReport (fuel : Nat) (program : Program) (W : World)
    (status : W.σ → Replay) : String :=
  let order := program.evalOrder
  let finish (s : State W) (ending detail : String) :=
    report order s (status s.world.state) ending detail (some s.jobs.size)
  let incomplete (ending detail : String) :=
    let s := initialState W 0 []
    report order s (status s.world.state) ending detail none
  match Machine.runProgram W [] fuel program with
  | .ok () s => finish s "normal" ""
  | .throw v s => finish s "throw" (describe s v)
  | .unknown why@(.resource bound) s =>
    report order s (status s.world.state) "unknown" why.message (some s.jobs.size) (some bound)
  | .unknown why s => finish s "unknown" why.message
  | .fuel => incomplete "fuel" ""
  | .violated promise => incomplete "violated" promise

def runLine (fuel : Nat) (line : String) (decode : Json → Scripts → Except String Program)
    (runtime : Option World := none) : String :=
  let malformed (msg : String) :=
    let state := initialState (replay [] []) 0 []
    report [] state state.world.state "malformed" msg none
  match Json.parse line >>= fun j => Decode.replayInput j decode with
  | .error msg => malformed msg
  | .ok input =>
    match runtime with
    | some W =>
      if input.calls.isEmpty && input.scripts.isEmpty && input.refs.isEmpty && input.hostScripts.isEmpty &&
          input.hostTypes.isEmpty && input.hostInObjects.isEmpty && input.hostIn.isEmpty then
        runAndReport fuel input.program (HostPremises.ecmascript.startupWorld W) (fun _ => { left := [] })
      else malformed "a standalone runtime cannot use a recording"
    | none =>
      let recorded := NodeGlobals.extend <| replay input.calls input.scripts input.refs input.hostScripts input.hostTypes
        input.hostInObjects input.hostIn
      runAndReport fuel input.program recorded fun (state : HostPremises.Realm (Replay × NodeGlobals.Talks)) => state.base.1

end CoreJS
