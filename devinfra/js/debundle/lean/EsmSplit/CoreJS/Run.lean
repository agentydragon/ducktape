module

public import EsmSplit.CoreJS.Decode
public import EsmSplit.CoreJS.Eval
public import EsmSplit.CoreJS.Fragment
public import EsmSplit.CoreJS.FromESTree
public import EsmSplit.CoreJS.Machine
public import EsmSplit.CoreJS.Runtime.ECMAScript.Premises
public import EsmSplit.ESTreeUnits

public section

/-!
# CoreJS: the `corejs` executable

`corejs programs.jsonl [--fuel N]` runs each line, a program as `to_core.mjs` writes it, and prints one line for it:
`{"out": […], "end": "normal" | "throw" | "unknown" | "fuel" | "malformed", "detail": …, "region": …, "order": […],
"world": …, "left": …, "hostLeft": …, "state": …}`. `out` has one entry for each `console.log`. `detail` describes a thrown value as
`differential.mjs` describes Node's, or says which unknown code the run reached; `region` is 1 + the identity of the
statement it ended in; `order` is the order in which the modules run; `state` is a hash of every object and binding
of the final state, with its address.

`corejs --ast dumps.jsonl` runs the same interpreter on annotated ESTree dumps. Each line is an entry module,
optionally with `"entry"`, its filename (default `main`), and `"providers"`: its relative dependencies by
resolved filename, which may import the entry back. The entry point in
`CoreJSMain.lean` lowers them through `LinkedInput.program`, the lowering that certification uses.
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
host values the world reads as host values, `"hostBindings"` the globals it reads as host values, and `"hostTypes"`
what `typeof` gives for host values. `"hostInObjects"` classifies identities whose property presence can be observed;
`"hostIn"` records the actual true or false result for each named string key, with missing pairs left unknown. A recording with
`"iteratorSymbol": true` supplies the stable, effect-free observation of the ambient `Symbol.iterator`.
`"symbolConstructor": true` supplies the stable, effect-free observation of the ambient `Symbol` intrinsic, and
`"forRegistry"`/`"keyForRegistry": true` that of its unreplaced `for`/`keyFor` method.

The runner applies the standard ECMAScript host premises before replaying recorded observations and calls. This maps
known built-in references to their modeled identities; other host reads and calls still use the recording.

`corejs --host-names` prints the members the model gives the host's prototypes, and the host functions it asks the
world about. `corejs --footprints` checks footprints against a program (`checkFootprints`).
-/

open Lean (Json)

namespace CoreJS

/-- A call of a host function in a recording, and how it ended. -/
structure Recorded where
  fn : String
  this : Primitive
  args : List Primitive
  result : HostResult

/-- Requests for one part of opaque code, with Node expectations for its own-key responses. -/
structure Script where
  steps : List Request
  expectedKeys : List (List String) := []

/-- A running script and its registers. Register 0 is the callee, 1 is `this`, then the arguments, then each answer. -/
structure Conversation extends Script where
  regs : Array WVal

/-- The scripted part of opaque code: `(code, part)` and its requests, in which `WVal.handle k` stands for register
`k`. -/
abbrev Scripts :=
  List ((Nat × Nat) × Script)

/-- Where a replay stands: the calls that are left, the first call of the model that was not the recorded one, and
the conversations about opaque code that are under way, innermost first. -/
structure Replay where
  left : List Recorded
  problem : Option String := none
  scripts : Scripts := []
  /-- What the world does for each call of a host value (`Told.host`), in the order of the calls. -/
  hostScripts : List (String × Script) := []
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
  | .readVar i => .readVar i
  | .writeVar i x => .writeVar i (v x)
  | .initVar i x => .initVar i (v x)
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
  | .newIntegerView name backing length target => .newIntegerView name backing length (v target)
  | .newFunction part name length constructor => .newFunction part name length constructor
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
    match st.scripts.lookup (code, part) with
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

def showCall (fn : String) (this : Primitive) (args : List Primitive) : String :=
  s!"{fn} on {showPrimitive this} with ({", ".intercalate (args.map showPrimitive)})"

/-- The world a recording describes. A call that is not the next recorded one stops the replay and throws. -/
def replay (calls : List Recorded) (scripts : Scripts := [])
    (refs : List (HostRef × String) := []) (hostScripts : List (String × Script) := [])
    (hostTypes : List (String × String) := []) (hostInObjects : List String := [])
    (hostIn : List ((String × String) × Bool) := []) : World
    where
  σ := Replay
  init := { left := calls, scripts, hostScripts }
  talk := Replay.told
  hostTypeof name := hostTypes.lookup name
  hostRef ref st := (refs.lookup ref).map fun identity => (.identity identity, st)
  hostInObject := hostInObjects.contains
  hostIn name key st := (hostIn.lookup (name, key)).map fun present => (present, st)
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

/-- A replay can supply its own host identity named, for example, "Object.assign".
Only prototype methods and cataloged namespace members use intrinsic handles here.
Scripted host values retain the names used by hostScripts and hostTypes. -/
private def recordedMemberHandle (owner key : String) : String :=
  if owner.endsWith ".prototype" || owner == "Reflect" ||
      ((hostNamespaces.lookup owner).getD []).contains key then
    (IntrinsicIdentity.member owner key).handle
  else owner ++ "." ++ key

/-- A call records a return, throw, engine error, or an unrepresentable host result. -/
def recorded (j : Json) : Except String Recorded := do
  let name ← j.getObjValAs? String "fn"
  let fn := match name.splitOn "." with
    | [owner, "prototype", key] => recordedMemberHandle (owner ++ ".prototype") key
    | [owner, key] => recordedMemberHandle owner key
    | _ => name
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
    pure (.host name)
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
        pure ((← s.getObjValAs? Nat "code", ← s.getObjValAs? Nat "part"), ← script s)
  | .error _ => pure []

/-- `"hostScripts": [{"fn", "steps": [request, …]}, …]`: what the world does for each call of a host value that the
model hands to it (`Told.host`), in call order. Register 0 is the host value, 1 is `this`, then the arguments. -/
def hostScripts (j : Json) : Except String (List (String × Script)) :=
  match j.getObjVal? "hostScripts" with
  | .ok all => do
    (← all.getArr?).toList.mapM fun s => do
        pure (← s.getObjValAs? String "fn", ← script s)
  | .error _ => pure []

/-- `"hostTypes": [[name, type], …]`: what `typeof` gives for each host value the world names. -/
def hostTypes (j : Json) : Except String (List (String × String)) :=
  match j.getObjVal? "hostTypes" with
  | .ok all => do
    (← all.getArr?).toList.mapM fun t => do
        match (← t.getArr?).toList with
        | [.str name, .str type] => pure (name, type)
        | _ => throw s!"not a host type: {t.compress}"
  | .error _ => pure []

/-- `"hostInObjects": [name, …]` classifies host identities whose `in` may be observed. -/
def hostInObjects (j : Json) : Except String (List String) :=
  match j.getObjVal? "hostInObjects" with
  | .ok all => do
    (← all.getArr?).toList.mapM Json.getStr?
  | .error _ => pure []

/-- `"hostIn": [[receiver, key, present], …]` records actual property presence, including absence. -/
def hostIn (j : Json) : Except String (List ((String × String) × Bool)) :=
  match j.getObjVal? "hostIn" with
  | .ok all => do
    (← all.getArr?).toList.mapM fun item => do
      match (← item.getArr?).toList with
      | [receiver, key, present] =>
        pure ((← receiver.getStr?, ← key.getStr?), ← present.getBool?)
      | _ => throw s!"not a host in observation: {item.compress}"
  | .error _ => pure []

/-- The recording that comes with a program, if one does. -/
def world (j : Json) : Except String (List Recorded) :=
  match j.getObjVal? "world" with
  | .ok calls => do
    (← calls.getArr?).toList.mapM recorded
  | .error _ => pure []

def hostRefs (j : Json) : Except String (List (HostRef × String)) := do
  let observed key :=
    match j.getObjVal? key with
    | .ok value => value.getBool?
    | .error _ => pure false
  let symbols ← WellKnownSymbol.all.filterM fun sym => observed s!"{sym.member}Symbol"
  let symbolConstructor ← observed "symbolConstructor"
  let registry ← ["for", "keyFor"].filterM fun key => observed s!"{key}Registry"
  -- `Prim.wellKnownSymbol` observes `Symbol.<member>`. `symbolMember` reads the intrinsic, and
  -- observes only a member that is not in every realm.
  let symbolRefs :=
    symbols.flatMap fun sym =>
      (.property "Symbol" sym.member, sym.description) ::
        (if sym.inEveryRealm then [] else [(.property IntrinsicName.symbol sym.member, sym.description)])
  -- `"hostMembers": [[receiver, key], …]`: a member of a host value that reads as the host value `receiver.key`.
  let members ←
    match j.getObjVal? "hostMembers" with
    | .ok all =>
      (← all.getArr?).toList.mapM fun m => do
        match (← m.getArr?).toList with
        | [.str receiver, .str key] =>
          let owner :=
            if receiver == "Math" && ((hostNamespaces.lookup receiver).getD []).contains key then
              IntrinsicName.math
            else if receiver == "Reflect" then IntrinsicName.reflect
            else receiver
          pure (HostRef.property owner key, recordedMemberHandle receiver key)
        | _ => throw s!"not a host member: {m.compress}"
    | .error _ => pure []
  -- `"hostBindings": [name, …]`: a global binding that reads as the host value `name`.
  let bindings ←
    match j.getObjVal? "hostBindings" with
    | .ok all => (← all.getArr?).toList.mapM fun b => do
        let name ← b.getStr?
        pure (HostRef.binding name, name)
    | .error _ => pure []
  return symbolRefs ++
      (if symbolConstructor then [(.binding "Symbol", IntrinsicName.symbol)] else []) ++
      registry.map (fun key => (.property IntrinsicName.symbol key, (IntrinsicIdentity.member "Symbol" key).handle)) ++ members ++ bindings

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

private def showSymbol (a : Addr) : String :=
  s!"symbol@{a.region}.{a.index}"

/-- A value as text, an object or a fresh symbol by its address. -/
def showVal : Val → String
  | .undef => "undefined"
  | .null => "null"
  | .bool b => toString b
  | .bigint n => s!"bigint:{n}"
  | .num n => s!"#{n.toBits}"
  | .str x => x.quote
  | .symbol (.wellKnown sym) => sym.description
  | .symbol (.fresh a) => showSymbol a
  | .symbol (.registered key) => s!"Symbol.for({key.quote})"
  | .obj a => s!"@{a.region}.{a.index}"
  | .error kind msg => s!"error {reprStr kind} {msg}"
  | .host name => s!"host {name}"

private def showKey : PropertyKey → String
  | .str k => (Json.str k).compress
  | .symbol (.wellKnown sym) => sym.description
  | .symbol (.fresh a) => showSymbol a
  | .symbol (.registered key) => s!"Symbol.for({key.quote})"

def showAddr (a : Addr) : String :=
  s!"@{a.region}.{a.index}"

def showProperty : Property → String
  | .data v w e c => s!"data {showVal v} {w} {e} {c}"
  | .accessor g st e c => s!"accessor {showVal g} {showVal st} {e} {c}"
  | .named key w e c => s!"named {key.unit} {(Json.str key.spelling).compress} {w} {e} {c}"

def showCode : Code → String
  | .derived => "derived"
  | .derivedFields env fields =>
    s!"derived fields {env.vars.map fun (x, a) => (x, showAddr a)} {fields.map fun (key, _) => showKey key}"
  | .derivedBody before args f env fields =>
    let argumentShape :=
      match args with
      | .forward => "forward"
      | .explicit es => toString es.length
      | .conditional _ yes no => s!"if({yes.length},{no.length})"
    let base :=
      s!"derived {f.name} {f.params} {before.length} {argumentShape} {env.vars.map fun (x, a) => (x, showAddr a)}"
    if fields.isEmpty then base else s!"{base} {fields.map fun (key, _) => showKey key}"
  | .closure f env fields =>
    s!"closure {f.name} {f.params} {env.vars.map fun (x, a) => (x, showAddr a)} {showVal env.this} {fields.map fun (k, _) => showKey k}"
  | .host name => s!"host {name}"
  | .opaque code part cells ctor => s!"opaque {code} {part} {cells.map (·.map showAddr)} {ctor}"
  | .awaitResume rest env _ promise rejected =>
    s!"await resume {rest.length} {env.vars.map fun (x, a) => (x, showAddr a)} {showAddr promise} {rejected}"

def showObj (o : Obj) : String :=
  let promise :=
    match o.promise with
    | none => ""
    | some (.pending reactions) => s!" promise: pending {reactions.length} reactions"
    | some (.fulfilled value) => s!" promise: fulfilled {showVal value}"
    | some (.rejected reason) => s!" promise: rejected {showVal reason}"
  s!"{o.proto.map showAddr} {o.props.map fun (k, p) => (showKey k, showProperty p)} {o.code.map showCode} {o.array} {repr o.integerView} {repr o.regexp}{promise}"

def showBinding (b : Binding) : String :=
  s!"{b.value.map showVal} {b.mutable}"

/-- Every object and every binding of a state as text, each at its address. Two states with the same text have the
same heap and the same bindings, up to the code of their functions, of which only the name, the parameters and the
kept bindings are written. -/
def showState {W : World} (s : State W) : String :=
  s!"{s.heap.map (·.map showObj)} {s.cells.map (·.map showBinding)}"

/-- `s`: the state the run ended in. Its region says where: 0 outside every statement, `i + 1` in the statement
with identity `i`. `state` is a hash of `showState`. -/
def report {W : World} (order : List String) (s : State W) (world : Replay)
    (ending detail : String) : String :=
  (Json.mkObj
      [("out", Json.arr (s.out.map Json.str)), ("end", ending), ("detail", detail),
        ("region", s.region), ("order", Json.arr (order.toArray.map Json.str)),
        ("world", world.problem.getD ""), ("left", world.left.length),
        ("hostLeft", world.hostScripts.length),
        ("handed", s.world.handed.size), ("state", toString (hash (showState s)))]).compress

/-- Which evaluator runs a program: `Eval.lean`'s, or the frame-stack machine (`Machine.lean`). -/
inductive Evaluator where
  | bigStep
  | machine

def Evaluator.runProgram : Evaluator → (W : World) → Display → Nat → Program → Res W Unit
  | .bigStep => CoreJS.runProgram
  | .machine => Machine.runProgram

private def runAndReport (evaluator : Evaluator) (fuel : Nat) (program : Program) (W : World)
    (status : W.σ → Replay) : String :=
  let order := program.evalOrder
  let finish (s : State W) := report order s (status s.world.state)
  match evaluator.runProgram W [] fuel program with
  | .ok () s => finish s "normal" ""
  | .throw v s => finish s "throw" (describe s v)
  | .unknown why s => finish s "unknown" why.message
  | .fuel => finish (initialState W 0 []) "fuel" ""
  | .violated promise => finish (initialState W 0 []) "violated" promise

def runLine (fuel : Nat) (line : String)
    (decode : Json → Scripts → Except String Program := fun j _ => Decode.program j)
    (runtime : Option World := none) (evaluator : Evaluator := .bigStep) : String :=
  let malformed (msg : String) :=
    let state := initialState (replay [] []) 0 []
    report [] state state.world.state "malformed" msg
  match
    Json.parse line >>= fun j => do
      let scripts ← Decode.scripts j
      pure
        (← decode j scripts, ← Decode.world j, scripts, ← Decode.hostRefs j, ← Decode.hostScripts j,
          ← Decode.hostTypes j, ← Decode.hostInObjects j, ← Decode.hostIn j) with
  | .error msg => malformed msg
  | .ok (program, calls, scripts, refs, hostScripts, hostTypes, hostInObjects, hostIn) =>
    match runtime with
    | some W =>
      if calls.isEmpty && scripts.isEmpty && refs.isEmpty && hostScripts.isEmpty &&
          hostTypes.isEmpty && hostInObjects.isEmpty && hostIn.isEmpty then
        runAndReport evaluator fuel program (HostPremises.ecmascript.specialize W) (fun _ => { left := [] })
      else malformed "a standalone runtime cannot use a recording"
    | none =>
      let recorded := HostPremises.ecmascript.specialize
        (replay calls scripts refs hostScripts hostTypes hostInObjects hostIn)
      runAndReport evaluator fuel program recorded (id (α := Replay))

def strings (names : List String) : Json :=
  Json.arr (names.toArray.map Json.str)

/-- **`FootprintsOfSyntax`, checked** (`Split.lean`): for the statement with identity `i`, the footprint on line `i`
names as `defs` what the statement declares (`Stmt.bindings`), and every name the statement mentions
(`Stmt.free`) is among its `defs`, `eager` or `lazy`. A line without a statement (an `export { … }`, which the model
keeps as the module's exports) has to declare nothing. One line of JSON: the counts, and the first few failures. -/
def checkFootprints (program : Program) (lines : List String) : Except String String := do
  let body := program.modules.flatMap (·.body)
  let names (j : Json) (k : String) : Except String (List String) := do
    (← j.getObjVal? k >>= Json.getArr?).toList.mapM Json.getStr?
  let mut checked := 0
  let mut opaques : Nat := 0
  let mut problems : Array String := #[]
  let mut failed := 0
  for (line, i) in lines.zipIdx do
    let fp ← Json.parse line
    let defs ← names fp "defs"
    let known := defs ++ (← names fp "eager") ++ (← names fp "lazy")
    let found : Option String :=
      match body.lookup i with
      | none =>
        if defs.isEmpty then none else some s!"declares {defs} and has no statement in the model"
      | some s =>
        let declared := s.bindings.map (·.1)
        if !(defs.all declared.contains && declared.all defs.contains) then
          some s!"the footprint declares {defs}, the statement {declared}"
        else
          match s.free.filter (!known.contains ·) with
          | [] => none
          | missing => some s!"mentions {missing.eraseDups}, which the footprint does not list"
    checked := checked + 1
    if let some (.opaque ..) := body.lookup i then
      opaques := opaques + 1
    if let some why := found then
      failed := failed + 1
      if problems.size < 20 then
        problems := problems.push s!"{i}: {why}"
  if body.any (·.1 ≥ lines.length) then
    throw "a statement has no footprint"
  pure
      (Json.mkObj
          [("checked", checked), ("opaque", opaques), ("failed", failed),
            ("problems", Json.arr (problems.map Json.str))]).compress

def main (args : List String) (evaluator : Evaluator := .bigStep) : IO UInt32 := do
  match args with
  | ["--host-names"] =>
    let ownStringNames (o : Obj) := strings (o.props.filterMap fun (k, _) => k.string?)
    let paths := qualifiedMembers fun owner key => s!"{owner}.{key}"
    IO.println
        (Json.mkObj
            [("prototypes",
                Json.mkObj
                  [("Object.prototype", strings ("__proto__" :: "constructor" :: objectProtoMethods)),
                    ("Function.prototype",
                      strings ["length", "name", "arguments", "caller", "apply", "bind", "call", "constructor", "toString"]),
                    ("Array.prototype", strings ("length" :: "constructor" :: arrayProtoMethods)),
                    ("ArrayIterator.prototype", ownStringNames arrayIteratorPrototype),
                    ("Iterator.prototype", ownStringNames iteratorPrototype),
                    ("Generator.prototype", ownStringNames generatorPrototype),
                    ("AsyncIterator.prototype", ownStringNames asyncIteratorPrototype),
                    ("AsyncGenerator.prototype", ownStringNames asyncGeneratorPrototype),
                    ("AsyncGeneratorFunction.prototype",
                      ownStringNames asyncGeneratorFunctionPrototype),
                    ("GeneratorFunction.prototype", ownStringNames generatorFunctionPrototype),
                    ("RegExp.prototype", ownStringNames regexpPrototype),
                    ("AsyncFunction.prototype", ownStringNames asyncFunctionPrototype),
                    ("String.prototype", strings stringProtoNames),
                    ("Number.prototype", strings numberProtoNames),
                    ("Boolean.prototype", strings booleanProtoNames)]),
              ("methods", strings (paths worldMethodNames)),
              ("functions", strings (hostFunctions ++ paths hostNamespaces)),
              ("globals", strings (hostFunctions ++ hostNamespaces.map (·.1)).eraseDups)]).compress
    pure 0
  | ["--footprints", programFile, footprintsFile] =>
    let lines := ((← IO.FS.readFile footprintsFile).splitOn "\n").filter (· != "")
    match
      Json.parse (← IO.FS.readFile programFile) >>= Decode.program >>=
        (checkFootprints · lines) with
    | .ok report =>
      IO.println report;
      pure 0
    | .error msg =>
      IO.eprintln msg;
      pure 1
  | [file] | [file, "--fuel", _] =>
    let fuel := (args[2]?.bind String.toNat?).getD 100000
    for line in (← IO.FS.lines file) do
      IO.println (runLine fuel line (evaluator := evaluator))
    pure 0
  | _ =>
    IO.eprintln
        "usage: corejs [--machine] programs.jsonl [--fuel N] | corejs [--machine] --ast dumps.jsonl | corejs --host-names | corejs --footprints program.json footprints.jsonl"
    pure 2

end CoreJS
