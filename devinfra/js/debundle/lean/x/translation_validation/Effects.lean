module

public import Effects.Domain
public import Intrinsics
public import EsmSplit.Lower
public import Std.Data.HashMap
public import Std.Data.HashSet

public section

/-!
# What each top-level statement does, found by running the bundle abstractly

The checker needs, for every statement, whether it touches *the world* (the environment, or code we cannot see) and
which names it may change (`UnitSummary.effect`, `UnitSummary.writes`). This file computes both from the code. It runs
the whole top level once, in order, over abstract values:

* a value is a set of codes: *some primitive*, *the world object* (`top`), or an object (an allocation site, in the
  context of the unit and the chain of calls that reached it);
* an object has its properties by constant key (`props`), a bucket for every other key (`any`), prototypes (`proto`),
  and the keys that have a getter or a setter (`acc`). A variable is an object too (a *cell*); so is a function (it
  holds the cells it captured);
* every update is weak (it only adds), so one pass over the units in order is a sound summary of the state before
  each unit, whichever valid order the units are run in (a valid order keeps every conflicting pair in place, so the
  cells a unit reads hold the same values).

A call to a function the analysis can see into is run, with the abstract arguments (the body is *inlined*, in a
frame of its own, up to a depth and a budget). A call to an intrinsic is applied from the summary table
(`Intrinsics.lean`). Everything else is a call into the world: the unit gets `effect` and `unk`, and every object passed
in *escapes*: the world may hold it, mutate it, and call any function reachable from it, at any later world call.
Escaped functions are not run again. The variables they assign are *tainted* (a read may return anything), and a unit
that runs unknown code writes every name that reaches an escaped object, which orders it against every unit that reads
or binds one of those names.

Code the language runs without a call expression is treated the same way: a getter or a setter (own or inherited), a
generator body (run when the iterator is advanced, in some later unit), a function called deeper than the analysis
follows or through more candidates than it follows, and a `then` of a thenable. A function that is run but not looked
into escapes, with its closure.

**Fail safe.** A construct this file does not understand, or a unit that exhausts its budget, is a call into the world
that also escapes everything the unit mentions. More precision is added by understanding a construct. A wrong
understanding is one way to get a wrong answer; another is a give-up that forgets what the code it skipped can reach.
The reordered programs of `effects` (checked against Node) and `translation/fuzz.mjs` hunt
for both.

**What is a footprint.** The writes of a unit are the objects its run assigned to or changed. They are reported as
*names*: every module-scope name from which the object can be reached (through contents, prototypes, the cells a
function captured, and the module-scope names a function mentions). A reader of the object holds one of those names,
so the ordinary name conflict of `UnitSummaries.conflict` sees it. A unit that touches the world writes every name
that can reach an escaped object, and reads them too.

Premises (assumed, not checked; `premiseLines` prints them with every verdict):
P1 and P3 (`Intrinsics.lean`);
P4 the bundle's evaluation completes, premise A6 of the retired Rust pipeline design (`rust_pipeline/docs/design.md` at `c9c6b1c577`). A `throw` statement that the
analysis reaches outside every `try` with a `catch` is not under this premise: its unit is unknown code. The premise is about the exceptions the language
raises itself in code that is otherwise pure (a property of `undefined`, a name in its dead zone, a call of something
that is not a function) and about evaluation that does not end;
P5 no other chunk runs while this top level runs, except through callbacks this chunk gave the world;
and the vendor table (`Premises`).
-/

open Lean ESTree Lower

namespace Effects

/-- The distinct names of `a`, in order of first occurrence. -/
def dedupeArr (a : Array String) : Array String :=
  Id.run do
    let mut seen : Std.HashSet String := {}
    let mut out : Array String := Array.mkEmpty a.size
    for x in a do
      unless seen.contains x do
        seen := seen.insert x
        out := out.push x
    return out

/-- The structural hash of a piece of code, computed once per node: hashing a function body again at every call and
every evaluation is what makes a big bundle slow. Only nodes of the units being analyzed are hashed, and those live as
long as the analysis does, so an address names one node. -/
unsafe def cachedHashImpl {α : Type} [Hashable α] (x : α) : M UInt64 := do
  let a := ptrAddrUnsafe x
  match (← get).codeHashes[a]? with
  | some h =>
    return h
  | none =>
    let h := hash x
    modify fun s => { s with codeHashes := s.codeHashes.insert a h }
    return h

@[implemented_by cachedHashImpl]
opaque cachedHash {α : Type} [Hashable α] (x : α) : M UInt64

/-- The hash of a function's or a class's code. The kind of function is part of it, as the node type was. -/
def codeHash : Code → M UInt64
  | .function kind f => return mixHash (hash kind) (← cachedHash f)
  | .class_ c => return mixHash 0x636c617373 (← cachedHash c)

/-- The node an object's code is. -/
def Code.node : Code → Node
  | .function .declaration f => .ofDeclaration (.function_ f)
  | .function .expression f => .expr (.function_ f)
  | .function .arrow f => .expr (.arrow f)
  | .class_ c => .expr (.class_ c)

/-- The address that names a piece of code in the caches. -/
unsafe def Code.addr : Code → USize
  | .function _ f => ptrAddrUnsafe f
  | .class_ c => ptrAddrUnsafe c

/-- What a piece of code mentions (reads or assigns, in its own text or in nested functions), and what it assigns. -/
unsafe def codeInfoImpl (code : Code) : M (Array String × Array String) := do
  let a := code.addr
  match (← get).codeInfos[a]? with
  | some r =>
    return r
  | none =>
    let run : Lower.M Unit :=
      match code with
      | .function kind f => visitFn [] (if kind == .expression then idBinders f.id else []) f
      | .class_ c => visitClass [] false c
    let acc := run.run {} |>.2
    let r := (acc.eager ++ acc.lazy, acc.assignedEager ++ acc.assignedLazy)
    modify fun s => { s with codeInfos := s.codeInfos.insert a r }
    return r

@[implemented_by codeInfoImpl]
opaque codeInfo (code : Code) : M (Array String × Array String)

/-- The expression inside an optional chain (`a?.b` is a `ChainExpression` around a member access): a `delete`, a call
and a tag look at the member access itself. -/
partial def unwrap : Expr → Expr
  | .chain e => unwrap e
  | e => e

def litStr : Expr → Option String
  | .literal l => l.string?
  | _ => none

/-- The constant key of a member access (`computed` false: the name; otherwise a string literal). -/
def memberKey (m : MemberExpression) : Option String :=
  match m.property with
  | .computed p => litStr p
  | .privateName n => some ("#" ++ n)
  | .identifier id => some id.name

/-- The root and the member names of a chain `a.b.c` (`*` for a computed name), or `none` for anything else. -/
partial def memberChain : Expr → Option (String × List String)
  | .identifier id => some (id.name, [])
  | .chain e => memberChain e
  | .member m => (memberChain m.object).map fun (r, ks) => (r, ks ++ [(memberKey m).getD "*"])
  | _ => none

private def patchNamespace (root : String) := root == "Object" || root == "Reflect"

private def globalObjectName (r : String) := ["globalThis", "window", "self"].contains r

/-- What a change of `r.ks…` is, by name: a member of an intrinsic (`Math.max`, which a read can name), a prototype or
anything deeper (a read can reach it without naming it), or a global that names an intrinsic. `key` is the member
changed, if the text names it. -/
def patchByName (r : String) (ks : List String) (key : Option String) :
    Option (String × Option String) :=
  if intrinsicGlobals.contains r then
    if ks.isEmpty then some (r, key) else some (r ++ ".prototype", none)
  else
    if globalObjectName r && ks.isEmpty then
      match key with
      | some k => if intrinsicGlobals.contains k then some ("global", some k) else none
      | none => none
    else none

/-- Both scans use the same mutating positions as applySummary (receiver
zero, first argument one). An unknown member might select any such row. -/
def patchingMethod (path : String) : Bool :=
  match path.splitOn "." with
  | [root, name] =>
    patchNamespace root && (name == "*" || table[path]?.any (·.muts.contains 1))
  | _ => false

/-- Only a literal before the first spread has a fixed position in the call. -/
private def secondLiteral (arguments : Array Element) : Option String :=
  match (arguments[0]? : Option Element), (arguments[1]? : Option Element) with
  | some (.expr _), some (.expr key) => litStr key
  | _, _ => none

/-- [Object.defineProperty](https://tc39.es/ecma262/#sec-object.defineproperty) and
[Reflect.defineProperty](https://tc39.es/ecma262/#sec-reflect.defineproperty)
both apply ToPropertyKey before inspecting the descriptor. A string literal
needs no conversion. This only records a possible write, even if conversion or
definition throws; it does not evaluate operands or skip descriptor effects. -/
def callPatch (method target : String) (literal : Option String) :
    Option (String × Option String) :=
  if (target.dropPrefix? "env:").any (fun r => globalObjectName r.toString) then
    if table[method]?.any (·.define) then
      match literal with
      | some k => patchByName "globalThis" [] (some k)
      | none => some ("global", none)
    else some ("global", none)
  else if target.startsWith "env:" || target.startsWith "vendor" then none
  else some (target, none)

private abbrev Patches := Array (String × Option String)

namespace Skipped

/-- Flow insensitive: a write in skipped code can precede a declaration in
the syntax tree. Keep every candidate even across shadowing or reassignment.
[BindingInitialization](https://tc39.es/ecma262/#sec-destructuring-binding-patterns-runtime-semantics-bindinginitialization):
an object binding selects the named member. These expressions describe
possible origins, never evaluations: getters, computed keys and defaults
are visited in the original tree, not executed or reordered here. -/
private abbrev Aliases := Std.HashMap String (List Expr)

private partial def bind (a : Aliases) (pattern : Pattern) (rhs : Expr) : Aliases :=
  match pattern with
  | .identifier id => a.insert id.name (rhs :: a.getD id.name [])
  | .assign p alt => bind (bind a p rhs) p alt
  | .object props =>
    props.foldl (fun acc prop =>
      match prop with
      | .property key value _ =>
        let field : MemberProperty := match key with
          | .identifier id => .identifier id
          | .computed e => .computed e
          | .literal l => .computed (.literal l)
          | .privateName n => .privateName n
        bind acc value (.member ⟨rhs, field, false⟩)
      | .rest rest => bind acc rest rhs) a
  | _ => a

private partial def collect (a : Aliases) (n : Node) : Aliases :=
  let a := match n with
    | .declarator { id, init := some rhs, .. } => bind a id rhs
    | .expr (.assign _ left right) => bind a left right
    | _ => a
  n.children.foldl collect a

/-- All paths and all forwarded arguments of one candidate share this
budget. In particular a cycle or an exponentially branching alias graph
fails closed, rather than keeping just the candidates seen so far. -/
private abbrev Scan := StateT Nat Option

private def step : Scan Unit := do
  let n + 1 ← get | failure
  set n

private partial def origins (a : Aliases) (e : Expr) : Scan (List Expr) := do
  step
  match unwrap e with
  | .identifier id =>
    let some values := a[id.name]? | return [e]
    let mut result := if intrinsicGlobals.contains id.name || globalObjectName id.name then [e] else []
    for v in values do
      result := (← origins a v) ++ result
    return result
  | .member m =>
    return (← origins a m.object).map fun obj => .member { m with object := obj }
  | .conditional _ l r | .logical _ l r =>
    return (← origins a l) ++ (← origins a r)
  | .assign _ _ v => origins a v
  | .sequence exprs =>
    let some v := exprs.back? | failure
    origins a v
  | v => return [v]


private def writes (a : Aliases) (obj : Expr) (key : Option String)
    (method : Option String := none) : Scan Patches := do
  let mut out := #[]
  for origin in ← origins a obj do
    match memberChain origin with
    | some (root, path) =>
      if let some name := method then
        if path.isEmpty && globalObjectName root then
          out := out ++ (callPatch name ("env:" ++ root) key).toArray
          continue
      out := out ++ (patchByName root path (if method.isSome then none else key)).toArray
    | none => pure ()
  return out

private def store (a : Aliases) : Pattern → Scan Patches
  | .identifier id => pure (if intrinsicGlobals.contains id.name then #[("global", some id.name)] else #[])
  | .member m => writes a m.object (memberKey m)
  | _ => pure #[]

/-- Keep spread elements intact until a caller actually demands their position. -/
def dense : List (Option Element) → Option (List Element)
  | [] => some []
  | none :: _ => none
  | some x :: xs => (dense xs).map (x :: ·)

/-- The scan can never silently slide a target over a missing receiver
or a hole. This also preserves the position of every nested spread. -/
theorem dense_iff {slots : List (Option Element)} {args : List Element} :
    dense slots = some args ↔ slots = args.map some := by
  induction slots generalizing args with
  | nil => cases args <;> simp [dense]
  | cons x xs ih =>
    cases x with
    | none => cases args <;> simp [dense]
    | some x =>
      cases args with
      | nil => cases h : dense xs <;> simp [dense, h]
      | cons y ys =>
        constructor
        · intro h
          change (dense xs).map (x :: ·) = some (y :: ys) at h
          obtain ⟨zs, hit, eq⟩ := Option.map_eq_some_iff.mp h
          cases eq
          rw [ih.mp hit]
          rfl
        · simp only [List.map_cons, List.cons.injEq, Option.some.injEq]
          rintro ⟨rfl, tail⟩
          rw [dense, ih.mpr tail]
          rfl

/-- [ArgumentListEvaluation](https://tc39.es/ecma262/#sec-argument-lists-runtime-semantics-argumentlistevaluation)
and [CreateListFromArrayLike](https://tc39.es/ecma262/#sec-createlistfromarraylike)
are distinct. Only dense fresh array expressions with fixed positions
are unpacked here, under P1 for normal Array iteration. Missing positions,
holes, aliases to mutable arrays and unknown spreads cannot prove a target
absent. This is only a may-write scan; all argument subtrees are visited
even if evaluation might throw before the call. -/
private def packed (e : Expr) : Scan (List Element) := do
  let .array es := unwrap e | failure
  let some args := dense es.toList | failure
  return args

private partial def takeArg (args : List Element) : Scan (Expr × List Element) := do
  step
  match args with
  | .expr e :: more => return (e, more)
  | .spread xs :: more => takeArg ((← packed xs) ++ more)
  | [] => failure

/-- After binding or forwarding the receiver, the *remaining* positions
are the target's arguments. See [bound [[Call]]](https://tc39.es/ecma262/#sec-bound-function-exotic-objects-call-thisargument-argumentslist),
[call](https://tc39.es/ecma262/#sec-function.prototype.call),
[apply](https://tc39.es/ecma262/#sec-function.prototype.apply) and
[Reflect.apply](https://tc39.es/ecma262/#sec-reflect.apply). -/
private partial def calls (a : Aliases) (callee : Expr) (args : List Element) : Scan Patches := do
  let mut out := #[]
  for fn in ← origins a callee do
    match fn with
    | .call binder bound _ =>
      if let .member b := unwrap binder then
        if memberKey b == some "bind" then
          let (_, held) ← takeArg bound.toList
          out := out ++ (← calls a b.object (held ++ args))
    | .member m =>
      let name := (memberKey m).getD "*"
      let receiver := match unwrap m.object with | .identifier id => id.name | _ => ""
      let method := receiver ++ "." ++ name
      if patchingMethod method then
        let (target, rest) ← takeArg args
        let key := match rest with | .expr k :: _ => litStr k | _ => none
        out := out ++ (← writes a target key (some method))
      else if method == "Reflect.apply" then
        let (target, more) ← takeArg args
        let (_, more) ← takeArg more
        let (xs, _) ← takeArg more
        out := out ++ (← calls a target (← packed xs))
      else if name == "call" || name == "apply" then
        let (_, more) ← takeArg args
        let forwarded ← if name == "apply" then do
            let (xs, _) ← takeArg more
            packed xs
          else pure more
        out := out ++ (← calls a m.object forwarded)
      else if table["Object.prototype." ++ name]?.any (!·.accessors.isEmpty) then
        out := out ++ (← writes a m.object none)
    | _ => pure ()
  return out


private def candidate (a : Aliases) : Node → Scan Patches
  | .expr (.assign _ left _) => store a left
  | .expr (.update _ _ e) | .expr (.unary .delete e) =>
    match unwrap e with
    | .member m => store a (.member m)
    | .identifier id => store a (.identifier id)
    | _ => pure #[]
  | .expr (.call fn args _) => calls a fn args.toList
  | _ => pure #[]

private partial def scan (a : Aliases) (n : Node) : Patches :=
  match candidate a n 64 with
  | none => #[("global", none)]
  | some (own, _) => n.children.foldl (fun acc c => acc ++ scan a c) own

end Skipped

def textPatches (n : Node) : Array (String × Option String) :=
  Skipped.scan (Skipped.collect {} n) n

/-- `textPatches`, once per piece of code. -/
unsafe def codePatchesImpl (code : Code) : M (Array (String × Option String)) := do
  let a := code.addr
  match (← get).codePatchInfos[a]? with
  | some r =>
    return r
  | none =>
    let r := textPatches code.node
    modify fun s => { s with codePatchInfos := s.codePatchInfos.insert a r }
    return r

@[implemented_by codePatchesImpl]
opaque codePatches (code : Code) : M (Array (String × Option String))

/-- How many nested calls are run. -/
def maxDepth : Nat :=
  8

/-- Abstract steps per unit. -/
def budget : Nat :=
  100000

def tick : M Unit :=
  modify fun s => if s.fuel == 0 then { s with broke := true } else { s with fuel := s.fuel - 1 }

def isBroke : M Bool :=
  return (← get).broke

def bump : M Unit :=
  modify fun s => { s with changes := s.changes + 1 }

/-- Unknown code: it may do anything, to anything the world holds. `why` is kept for the first reason a unit gets. -/
def setWorld (why : String := "") : M Unit :=
  modify fun s =>
    { s with
      world := true, unk := true, why := if s.why.isEmpty then why else s.why,
      whyUnk := if s.whyUnk.isEmpty then why else s.whyUnk }

/-- An effect on the environment only. -/
def setTrace (why : String := "") : M Unit :=
  modify fun s =>
    { s with
      world := true, why := if s.why.isEmpty then why else s.why }

def recWrite (o : Nat) : M Unit :=
  modify fun s => { s with writes := s.writes.insert o }

def getObj (o : Nat) : M Obj :=
  return (← get).objs[o]!

def modObj (o : Nat) (f : Obj → Obj) : M Unit :=
  modify fun s => { s with objs := s.objs.modify o f }

/-- The bundle changes an intrinsic, or replaces a global that names one: premise P1 does not hold for this program.
A unit that reads what was changed may read either value, so `footprints` orders it like a call into the world: the
units that read the member (`recBuiltinRead`), or, for a change that is not read by name (see `implicitKeys`), every
unit except hoisted declarations and independent literal constants. -/
def patchIntrinsic (path : String) (key : Option String) (what : String) : M Unit :=
  modify fun s =>
    let path := canonPath path
    if s.patches.any (fun p => p.path == path && p.key == key) then s
    else { s with patches := s.patches.push { unit := s.unit, path, key, what } }

/-- Whether every object among `v` is an intrinsic, and there is one. A change to it is then a change the bundle makes
by name (`Object.prototype.x = …`). A change through a value that may also be another object is not counted: the sets
of values the analysis computes are wide (`while (up !== proto) up = Object.getPrototypeOf(up)` may also end at
`Object.prototype`), and counting those would make every library a patch. Objects of the environment and of a vendor
library are the world's, and an effect already. -/
def onlyIntrinsics (v : AV) : M Bool := do
  let mut found := false
  for c in v do
    if c == 0 then
      continue
    if c == 1 then
      return false
    match (← get).objs[c - 1]!.kind with
    | .builtin p =>
      if p.startsWith "env:" || p.startsWith "vendor" then
        return false
      found := true
    | _ =>
      return false
  return found

/-- A change to the objects of `v`, whose keys are not known: a patch when they are all intrinsics. -/
def noteChange (v : AV) (what : String) : M Unit := do
  if ← onlyIntrinsics v then
    for c in v do
      if c ≥ 2 then
        if let .builtin p := (← get).objs[c - 1]!.kind then
          patchIntrinsic p none s!"{what} {p}"

/-- Possible patch targets in a single abstract argument. -/
def callPatches (heap : Array Obj) (method : String) (first : AV) (literal : Option String) :
    List (String × Option String) :=
  first.toList.filterMap fun c => do
    guard (c ≥ 2)
    let ob ← heap[c - 1]?
    let .builtin target := ob.kind | none
    callPatch method target literal

/-- Mixing non-intrinsics into the target (notably a rest array's key and
descriptor) never masks a possible patch. The claim is local to argument
sets the interpreter has computed; it does not assume a precise iterator. -/
theorem callPatches_mono {heap : Array Obj} {method literal} {xs ys : AV}
    (more : xs.toList ⊆ ys.toList) :
    callPatches heap method xs literal ⊆ callPatches heap method ys literal := by
  intro p hp
  obtain ⟨c, h, hc⟩ := List.mem_filterMap.mp hp
  exact List.mem_filterMap.mpr ⟨c, more h, hc⟩

theorem callPatches_contains {heap : Array Obj} {method literal target p} {xs : AV}
    {c : Nat} {ob : Obj} (mem : c ∈ xs.toList) (ref : c ≥ 2) (atCode : heap[c - 1]? = some ob)
    (builtin : ob.kind = .builtin target) (patch : callPatch method target literal = some p) :
    p ∈ callPatches heap method xs literal := by
  apply List.mem_filterMap.mpr
  refine ⟨c, mem, ?_⟩
  simp [guard, ref, atCode, builtin, patch]

/-- [ArgumentListEvaluation](https://tc39.es/ecma262/#sec-argument-lists-runtime-semantics-argumentlistevaluation):
evalArgs has already evaluated and iterated spreads in order. The first slot
can include *both* a prototype and a plain descriptor (including through
a forwarded rest array). Unlike onlyIntrinsics, visit each possible target
independently, but only for mutators, and never search the other slots. -/
def noteCallPatches (callee : AV) (args : List AV) (literal : Option String) : M Unit := do
  let first :: _ := args | return
  for fn in callee do
    if fn < 2 then continue
    let .builtin path := (← getObj (fn - 1)).kind | continue
    unless patchingMethod path do continue
    for (root, k) in callPatches (← get).objs path first literal do
      patchIntrinsic root k s!"{path} on {root}"

/-- A private access marker, carried with the ordinary per-unit reads so
memoized calls preserve it. No JS binding starts with %, and built-in
member reads include a dot. -/
def matchAttempt := "%[[RegExpMatch]]"

/-- A read of a member of an intrinsic (`Symbol.dispose`), or of all of them: `footprints` compares what a unit read with
what the bundle patches. The names start with `%`, which no variable does. -/
def recBuiltinRead (path : String) (key : Option String) : M Unit :=
  modify fun s => { s with reads := s.reads.insert ("%" ++ canonPath path ++ "." ++ key.getD "*") }

/-- Everything about the intrinsic objects among `v` is read: `Object.keys(Symbol)`, `for (k in Promise)`. -/
def recBuiltinsRead (v : AV) : M Unit := do
  for c in v do
    if c ≥ 2 then
      match (← get).objs[c - 1]!.kind with
      | .builtin p =>
        unless p.startsWith "env:" || p.startsWith "vendor" do
          recBuiltinRead p none
      | _ =>
        pure ()

def builtinObj (path : String) : M Nat := do
  match (← get).builtins[path]? with
  | some o =>
    return o
  | none =>
    modifyGet fun s =>
        let o := s.objs.size
        (o,
          { s with
            objs := s.objs.push { kind := .builtin path }, builtins := s.builtins.insert path o,
            changes := s.changes + 1 })

/-- The prototypes of a string, a number, a boolean, a symbol and a bigint. -/
def primitivePrototypeValue : M AV := do
  let mut r : AV := #[]
  for p in primitivePrototypes do
    r := r.join (AV.ofObj (← builtinObj p))
  return r

/-- What one allocation site yields twice: a closure keeps everything the calls gave it (`this`, a bound target and
arguments), and says whether that grew. -/
def joinKind (a b : Kind) : Kind × Bool :=
  match a, b with
  | .func kind code scope t1, .func _ _ _ t2 =>
    let t := t1.join t2
    (.func kind code scope t, t != t1)
  | .bound tg1 t1 as1, .bound tg2 t2 as2 =>
    let tg := tg1.join tg2
    let t := t1.join t2
    let as :=
      (List.range (max as1.length as2.length)).map fun i =>
        AV.join (as1[i]?.getD #[]) (as2[i]?.getD #[])
    (.bound tg t as, tg != tg1 || t != t1 || as != as1)
  | _, _ => (b, false)

/-- An object for an allocation site in the current unit. The same site yields the same object. Arrays, plain
objects and functions start with their intrinsic prototype. (The state is updated in place: `get` followed by `set`
would keep a second reference to the arrays and copy them on every allocation.) -/
def alloc (k : Kind) (key : Option UInt64) : M Nat := do
  let st ← get
  let hit := key.bind fun h => st.sites[(st.unit, h)]?
  match hit with
  | some o =>
    match k with
    | .func .. | .klass .. | .bound .. =>
      let (nw, grew) := joinKind (← getObj o).kind k
      modObj o ({ · with kind := nw })
      if grew then
        modify fun s => { s with changes := s.changes + 1 }
    | _ =>
      pure ()
    return o
  | none =>
    let protoPath :=
      match k with
      | .array => some "Array.prototype"
      | .plain => some "Object.prototype"
      | .func .. | .klass .. | .bound .. => some "Function.prototype"
      | _ => none
    let proto ←
      match protoPath with
      | some pp =>
        do
          pure (AV.ofObj (← builtinObj pp))
      | none =>
        pure #[]
    modifyGet fun s =>
        let o := s.objs.size
        (o,
          { s with
            objs := s.objs.push { kind := k, proto }, changes := s.changes + 1,
            sites :=
              match key with
              | some h => s.sites.insert (s.unit, h) o
              | none => s.sites })

/-- Module-scope names a piece of code mentions. -/
def mentions (n : Node) : Array String :=
  let acc := (visitNode [] false n).run {} |>.2
  acc.eager ++ acc.lazy

mutual
/-- Everything reachable from `o` may now be held, changed and called by the world. -/
partial def escapeObj (o : Nat) : M Unit := do
  let ob ← getObj o
  if ob.escaped || ob.kind matches .builtin _ then
    return
  modObj o ({ · with escaped := true })
  bump
  for v in ob.props.values do
    escapeAV v
  escapeAV ob.any
  escapeAV ob.proto
  match ob.kind with
  | .func kind code scope this =>
    escapeAV this
    escapeCode (.function kind code) scope
  | .klass code scope =>
    escapeCode (.class_ code) scope
  | .bound target this args =>
    escapeAV target
    escapeAV this
    for a in args do
      escapeAV a
  | _ =>
    pure ()
partial def escapeAV (v : AV) : M Unit := do
  for c in v do
    if c ≥ 1 then
      escapeObj (c - 1)
/-- The world may run the code at any time: what it can reach escapes, and what it assigns may be anything. (Code
the world runs is not run here: every variable it may assign reads as anything from now on.) Also for code that is
run but not looked into (a call deeper than the analysis follows, a generator that is advanced later). -/
partial def escapeCode (code : Code) (scope : Scope) : M Unit := do
  for fr in scope do
    for c in fr.values do
      escapeObj c
  -- the code is not run here, and it may be run at any time: a patch its text names is made
  for (p, k) in (← codePatches code) do
    patchIntrinsic p k "a patch in code that is not run here"
  let (mentioned, assigned) ← codeInfo code
  for n in mentioned do
    if let some c := (← get).mods[n]? then
      escapeObj c
  for n in assigned do
    let mods := (← get).mods
    let c? :=
      match scope.findSome? (·[n]?) with
      | some c => some c
      | none => mods[n]?
    if let some c := c? then
      modObj c ({ · with taint := true })
end

/-- How many values a set may hold before it is given up: it becomes the world's, and everything in it escapes. A
bucket of thousands of objects costs more to look at than it can tell. -/
def avCap : Nat :=
  256

/-- Calls through a set with more function values than this are calls into the world. -/
def fanOut : Nat :=
  20

/-- The parameters a spread or `apply` fills: its elements may land in any of them. -/
def spreadArity : Nat :=
  16

/-- Both spread and apply can put any of the joined elements in the first
position inspected by `noteCallPatches`. Later formals reuse the last slot. -/
def spreadArgs (elements : AV) := List.replicate spreadArity elements

theorem spreadArgs_patch {heap : Array Obj} {method target p} {elements : AV}
    {c : Nat} {ob : Obj} (mem : c ∈ elements.toList) (ref : c ≥ 2) (atCode : heap[c - 1]? = some ob)
    (builtin : ob.kind = .builtin target) (patch : callPatch method target none = some p) :
    p ∈ callPatches heap method ((spreadArgs elements).headD #[]) none := by
  change p ∈ callPatches heap method elements none
  exact callPatches_contains mem ref atCode builtin patch

def widen (v : AV) : M AV := do
  if v.size ≤ avCap then
    return v
  escapeAV v
  modify fun s => { s with unknown := s.unknown.push "wide set" }
  return AV.top

/-- Whether a value may be a function the program made. -/
def hasFunction (v : AV) : M Bool := do
  for c in v do
    if c ≥ 2 then
      match (← getObj (c - 1)).kind with
      | .func .. | .klass .. | .bound .. =>
        return true
      | _ =>
        pure ()
  return false

/-- Add `v` to a field of an object; count a change when it grew. What is stored into an object the world holds is the
world's too: `joinAny`, `joinProp` and `joinProto` are the only ways to store. -/
def joinAny (o : Nat) (v : AV) : M Unit := do
  let ob ← getObj o
  if ob.escaped then
    escapeAV v
  let nw ← widen (ob.any.join v)
  if nw != ob.any then
    modObj o ({ · with any := nw })
    bump
  unless ob.hook || ob.kind matches .array | .coll do
    if ← hasFunction v then
      modObj o ({ · with hook := true })

def joinProp (o : Nat) (k : String) (v : AV) : M Unit := do
  let ob ← getObj o
  if ob.escaped then
    escapeAV v
  let old := ob.props.getD k #[]
  let nw ← widen (old.join v)
  if nw != old then
    modObj o fun x => { x with props := x.props.insert k nw }
    bump
  if
      !ob.hook && !v.isEmpty &&
        (k.endsWith "valueOf" || k.endsWith "toString" || k.startsWith "@@") then
    modObj o ({ · with hook := true })

def joinProto (o : Nat) (v : AV) : M Unit := do
  let ob ← getObj o
  if ob.escaped then
    escapeAV v
  let nw := ob.proto.join v
  if nw.size != ob.proto.size then
    modObj o ({ · with proto := nw })
    bump
  -- a prototype the program or the world made may hold what an array or a collection does not have: a `Symbol.iterator`,
  -- a `toString`
  if ob.kind matches .array | .coll then
    for c in v do
      if c == 1 then
        modObj o ({ · with hook := true })
      else if c ≥ 2 then
        match (← getObj (c - 1)).kind with
        | .builtin _ =>
          pure ()
        | _ =>
          modObj o ({ · with hook := true })

/-- A property (not an element) set on an array or a collection: a function stored there may be a hook (`Symbol.iterator`,
`toString`). -/
def noteProps (target : AV) (v : AV) : M Unit := do
  -- Unlike an element store, a computed property store may replace the
  -- constructor. Array member reads deliberately skip the element bucket.
  if v.any (· ≥ 1) then
    for c in target do
      if c ≥ 2 && (← getObj (c - 1)).kind matches .array then
        joinProp (c - 1) "constructor" v
  if ← hasFunction v then
    for c in target do
      if c ≥ 2 && (← getObj (c - 1)).kind matches .array | .coll then
        modObj (c - 1) ({ · with hook := true })

/-- Mark everything the code mentions as escaped, and note the unit as touching the world. -/
def giveUp (why : String) (n : Node) : M Unit := do
  setWorld ("give up: " ++ why)
  modify fun s => { s with unknown := s.unknown.push why }
  for (p, k) in textPatches n do
    patchIntrinsic p k "a patch in code the analysis gave up on"
  for name in mentions n do
    if let some c := (← get).mods[name]? then
      escapeObj c

/-! ## Reading and writing properties -/

/-- The constant key of a property of an object literal, a class or a pattern. -/
def propKey : PropertyKey → Option String
  | .computed k => litStr k
  | .privateName n => some ("#" ++ n)
  | .literal l => l.string?
  | .identifier id => some id.name

/-- The accessor functions of kind `kind` (`"get"` or `"set"`) an object holds for `key` (any key if `none`): under the
key's own entry, and among the values of computed keys. -/
def accessorFns (ob : Obj) (key : Option String) (kind : String) : AV :=
  match key with
  | some k => (ob.props.getD (kind ++ ":" ++ k) #[]).join ob.any
  | none =>
    ob.props.fold (fun acc k v => if k.startsWith (kind ++ ":") then acc.join v else acc) ob.any

/-! ## Variables -/

def readVar (c : Nat) : M AV := do
  let ob ← getObj c
  if let some n := ob.name then
    modify fun s => { s with reads := s.reads.insert n }
  return if ob.taint then ob.any.join AV.top else ob.any

/-- Assign to a variable: weak, and a write of the cell. -/
def writeVar (c : Nat) (v : AV) : M Unit := do
  recWrite c
  joinAny c v

def lookup (fr : Fr) (n : String) : M (Option Nat) := do
  for f in fr.scope do
    if let some c := f[n]? then
      return some c
  return (← get).mods[n]?

/-- A cheap identity for a node: its type and the few scalars that tell two nodes of one kind apart. Two nodes may
share one; that only merges their objects, which is sound. -/
partial def shallow (n : Node) : UInt64 :=
  let t := hash n.type
  match n with
  | .identifier id => mixHash t (hash id.name)
  | .literal l => mixHash t (hash l.key)
  | .expr (.member m) => mixHash (mixHash t (shallow (.ofExpr m.object))) (hash (memberKey m))
  | .expr (.call callee arguments _) | .expr (.new callee arguments) =>
    mixHash (mixHash t (shallow (.ofExpr callee))) (UInt64.ofNat arguments.size)
  | .expr (.object members) => mixHash t (UInt64.ofNat members.size)
  | .expr (.array elements) => mixHash t (UInt64.ofNat elements.size)
  | _ => t

def siteOf (fr : Fr) (n : Node) : UInt64 :=
  mixHash fr.path (shallow n)

/-- A function or a class must not share its object with another: the object holds the code. -/
def codeSite (fr : Fr) (code : Code) : M UInt64 :=
  return mixHash fr.path (← codeHash code)

/-- A fresh frame holding cells for `names`, each starting as `undefined`. -/
def newFrame (fr : Fr) (names : List String) : M Fr := do
  let mut m : Std.HashMap String Nat := {}
  for n in names do
    let c ← alloc .cell (some (mixHash fr.path (hash ("cell:" ++ n))))
    m := m.insert n c
  return { fr with scope := m :: fr.scope }

/-! ## Calls into the world, and what the world may run -/

/-- Run `run` with the unit's footprint accumulators empty, merge them back, and remember the call. A call under a
`try` with a `catch` is remembered apart: a `throw` it reaches is caught there and ends the evaluation elsewhere. -/
def withMemo (key : UInt64 × UInt64) (run : M AV) : M AV := do
  let s ← get
  let key := if s.guarded == 0 then key else (key.1, mixHash key.2 0x67756172)
  match s.memo[key]? with
  | some (c, r, ws, rs, w, u, th) =>
    if c == s.changes then
      modify fun s =>
          { s with
            writes := ws.foldl (·.insert ·) s.writes, reads := rs.foldl (·.insert ·) s.reads,
            world := s.world || w, unk := s.unk || u, thrown := s.thrown.join th }
      return r
  | none =>
    pure ()
  let (w0, r0, wd0, u0) := (s.writes, s.reads, s.world, s.unk)
  modify fun s =>
      { s with
        writes := {}, reads := {}, world := false, unk := false }
  let res ← run
  let s2 ← get
  let (ws, rs, w, u) := (s2.writes, s2.reads, s2.world, s2.unk)
  modify fun s =>
      { s with
        writes := ws.fold (·.insert ·) w0, reads := rs.fold (·.insert ·) r0, world := wd0 || w,
        unk := u0 || u }
  -- a run that grew the heap is not a fixpoint: the same call may do more now, so it runs again before it is replayed
  unless s2.broke || s2.changes != s.changes do
    modify fun s =>
        { s with
          memo := s.memo.insert key (s.changes, res, ws.toArray, rs.toArray, w, u, s2.thrown) }
  return res

/-- Whether `k` names a member that arrays, collections or every object have (`push`, `get`, `size`, `length`,
`hasOwnProperty`): a read of it is not a read of an element. -/
def isStandardMember (k : String) : Bool :=
  k == "length" || k == "size" ||
    ["Array", "Map", "Set", "Object"].any fun p => members.contains (p ++ ".prototype." ++ k)

mutual
/-- Call functions that the language runs without a call expression (a getter, a setter, a conversion hook, a method a
standard function calls through its protocol) on the object `recv`. A standard function used as one can reach itself
without a level of the call chain in between: a getter that reads the property it is, `Array.prototype.toString` on an
array that holds itself, an `exec` that is `RegExp.prototype.test`. So these calls are counted, and past the limit the
functions are not run: they and the object are the world's. -/
partial def callHooks (recv : AV) (fns : AV) (args : List AV) (fr : Fr) (site : UInt64) : M AV := do
  tick
  if (← isBroke) then
    return AV.top
  if (← get).hookDepth ≥ maxDepth then
    escapeAV fns
    escapeAV recv
    setWorld "getters, setters and conversion hooks nested too deep"
    return AV.top
  modify fun s => { s with hookDepth := s.hookDepth + 1 }
  let r ← callAll fns recv args false fr site
  modify fun s => { s with hookDepth := s.hookDepth - 1 }
  return r
/-- Run the candidate accessors with the original receiver as `this` and the value as the setter's argument. The
receiver can differ from the object where the accessor was found. -/
partial def runAccessors (recv : AV) (fns : AV) (args : List AV) (tag : String) : M AV := do
  let mut programs : AV := #[]
  let mut unknown := false
  for d in fns do
    if d == 1 then
      unknown := true
    else if d ≥ 2 then
      match (← getObj (d - 1)).kind with
      | .func .. | .klass .. | .bound .. | .builtin _ =>
        programs := programs.join (AV.ofObj (d - 1))
      | _ =>
        pure ()
  if unknown then
    escapeAV fns
    escapeAV recv
    for v in args do
      escapeAV v
    setWorld "getter or setter the world made"
  if programs.isEmpty then
    return (if unknown then AV.top else #[])
  let cur := (← get).cur
  let r ← callHooks recv programs args cur (mixHash cur.site (hash tag))
  return if unknown then r.join AV.top else r
/-- Reading, assigning or converting an object the world holds: the world may have added accessors and hooks to it,
which run its code (unless the premise says it adds none). -/
partial def worldMayHaveAccessors (recv : Nat) : M Unit := do
  unless (← get).prem.noWorldHooks do
    escapeObj recv
    setWorld "a property of an object the world holds"
/-- An operation on a value the world made (a read of a property, a conversion, a query such as `in` or `Object.keys`)
is unknown code. The analysis has one value for everything the world returns, and that may be a `Proxy` with a handler
of the program, an object of the program with a getter or a `toString` that came back, or an instance the world made
of a class of the program. No premise covers these: the hooks are the program's own. What they can reach is held by
the world, which is what unknown code writes. -/
partial def worldValue (what : String) : M Unit :=
  setWorld (what ++ " a value the world made")
/-- Read properties of `c` and its prototypes. A getter runs with the original receiver, which `Reflect.get` can
supply separately from the lookup target. -/
partial def getVal (c : Nat) (key : Option String) (receiver : Option AV := none)
    (seen : List Nat := []) (arrayLike : Bool := false) : M AV := do
  let recv := receiver.getD #[c]
  if c == 0 then
    match key with
    | some "__proto__" =>
      return AV.top
    | some k =>
      let child := "prim." ++ k
      if table.contains child then
        return AV.prim.join (AV.ofObj (← builtinObj child))
      else if members.contains child then
        return AV.prim.join AV.top
      else
        return AV.prim
    | none =>
      return AV.prim.join AV.top
  let o := c - 1
  -- what the world holds may have been changed by the world's code, which only a unit that runs unknown code runs: such
  -- a unit writes every name that reaches the world's objects, including the names of the imports (see `footprints`)
  if o == 0 then
    escapeAV recv
    worldValue "a property of"
    return AV.top
  if seen.contains o then
    return #[]
  -- a chain of prototypes longer than is followed: a getter further up may run, on the object the read started from
  if seen.length > 10 then
    return ← runAccessors recv AV.top [] "get"
  let ob ← getObj o
  match ob.kind with
  | .builtin path =>
    unless path.startsWith "env:" || path.startsWith "vendor" do
      recBuiltinRead path key
    match key with
    | none =>
      -- The standard Array and Object prototypes have no numeric properties.
      -- Their reads are still recorded above for intrinsic invalidation.
      if arrayLike && (path == "Array.prototype" || path == "Object.prototype") then return #[]
      -- Keep the world alternative. The extra unknown builtin follows copies
      -- of a computed member and lets noteCallPatches see its possible targets.
      if patchNamespace path then
        return AV.top.join (AV.ofObj (← builtinObj (path ++ ".*")))
      return AV.top
    | some k =>
      -- [Array.prototype](https://tc39.es/ecma262/#sec-properties-of-the-array-prototype-object)
      -- has an own numeric length. Keep the read above, but it cannot
      -- introduce conversion hooks under the intrinsic premise.
      if arrayLike && path == "Array.prototype" && k == "length" then return AV.prim
      let child := path ++ "." ++ k
      if path.startsWith "vendor:" then
        if (← get).prem.vendor.contains (child.drop 7).toString then
          modify fun s => { s with usedVendor := s.usedVendor.insert (child.drop 7).toString }
          return AV.ofObj (← builtinObj child)
        else
          return AV.top
      else if k == "__proto__" && !path.startsWith "env:" then
        match builtinProto path with
        | some pp =>
          return AV.ofObj (← builtinObj pp)
        | none =>
          return #[]
      else if child == "Reflect.apply" || table.contains child then
        return AV.prim.join (AV.ofObj (← builtinObj child))
      -- the state of the environment: reading it is an effect, and the value is the world's
      else if path.startsWith "env:" then
        setTrace ("read of " ++ path)
        return AV.top
      -- a standard function is a function: it has `call`, `apply` and `bind`
      else if
        (k == "call" || k == "apply" || k == "bind") && !path.endsWith ".prototype" &&
          !namespaces.contains path then
        return AV.ofObj (← builtinObj ("Function.prototype." ++ k))
      -- a constructor's prototype and a prototype's constructor are intrinsic objects, which a store can patch
      else if k == "prototype" && members.contains child then
        return AV.ofObj (← builtinObj child)
      else if k == "constructor" && path.endsWith ".prototype" then
        return AV.ofObj (← builtinObj (path.toRawSubstring.dropRight 10).toString)
      -- the property exists but is not summarized: a call of it is a call into the world. A collection stands for its
      -- iterators, so it also has the helpers of an iterator (`map`, `some`, `toArray`, …), which run their callbacks
      -- at once or when the result is consumed
      else if
        members.contains child ||
          ((path == "Map.prototype" || path == "Set.prototype") &&
            members.contains ("Iterator.prototype." ++ k)) then
        return AV.top
      -- a prototype has only the members it has
      else if path.endsWith ".prototype" then
        return #[]
      -- an unlisted member of a namespace or a constructor
      else
        return AV.top
  | _ =>
    -- `any` of an array or a collection holds its elements and what was stored without a name; a member of the
    -- standard prototypes or `length` is neither
    let isElements := ob.kind matches .array | .coll
    let named :=
      match key with
      | some k => isElements && isStandardMember k
      | none => false
    let mut r : AV := if named then #[] else ob.any
    match key with
    | some k =>
      r := r.join (ob.props.getD k #[])
      if k == "length" && isElements then
        r := r.join AV.prim
      if k == "__proto__" then
        r := r.join ob.proto
      if ob.acc.contains k || ob.acc.contains "*" then
        r := r.join (← runAccessors recv (accessorFns ob key "get") [] ("get" ++ k))
      -- a function's own prototype object exists once someone asks for it
      if k == "prototype" && (ob.props.getD k #[]).isEmpty then
        match ob.kind with
        | .func kind .. =>
          if kind != .arrow then
            let p ← alloc .plain (some (mixHash 7 (UInt64.ofNat o)))
            joinProp o "prototype" (AV.ofObj p)
            joinProp p "constructor" (AV.ofObj o)
            r := r.join (AV.ofObj p)
        | _ =>
          pure ()
    | none =>
      for v in ob.props.values do
        r := r.join v
      unless ob.acc.isEmpty do
        r := r.join (← runAccessors recv (accessorFns ob key "get") [] "get*")
    -- what the world holds it may have changed, except the `prototype` of a class, which is not writable and not
    -- configurable
    if ob.escaped && !(key == some "prototype" && ob.kind matches .klass ..) then
      r := r.join AV.top
      unless (← get).prem.noWorldHooks do
        escapeAV recv
        setWorld "a property of an object the world holds"
    -- a member of a vendor object: a method the premise lists allocates, anything else is unknown
    match ob.fam, key with
    | some f, some k =>
      if ((← get).prem.members.getD f {}).contains k then
        r := r.join (AV.ofObj (← builtinObj s!"vendor-member:{f}"))
      else
        r := r.join AV.top
    | some _, none =>
      r := r.join AV.top
    | none, _ =>
      pure ()
    for p in ob.proto do
      r := r.join (← getVal p key (some recv) (o :: seen) arrayLike)
    return r
partial def getAV (a : AV) (key : Option String) (receiver : Option AV := none) : M AV := do
  -- a value that is a primitive for certain has the prototype of a string, a number, a boolean, a symbol or a bigint; one
  -- that only may be a primitive has an unknown one (it would patch all five)
  if key == some "__proto__" && a == AV.prim then
    return ← primitivePrototypeValue
  let mut parts : Array AV := #[]
  for c in a do
    parts := parts.push (← getVal c key receiver)
  let r := AV.joinMany parts
  modify fun s =>
      { s with
        dbg :=
          #[s.dbg[0]! + 1, max s.dbg[1]! a.size, s.dbg[2]! + (parts.foldl (· + ·.size) 0),
            max s.dbg[3]! (parts.foldl (· + ·.size) 0)] }
  return r
/-- Whether an assignment to `key` of the object `o` may run a setter (or a read a getter), found on the object and on
what it inherits, and the accessor functions of kind `kind` found. -/
partial def accessorsOn (o : Nat) (key : Option String) (kind : String) (seen : List Nat := []) :
    M (Bool × AV) := do
  if seen.contains o || o == 0 then
    return (false, #[])
  if seen.length > 10 then
    return (true, AV.top)
  let ob ← getObj o
  let mut found :=
    match key with
    | some k => ob.acc.contains k || ob.acc.contains "*"
    | none => !ob.acc.isEmpty
  let mut fns : AV := if found then accessorFns ob key kind else #[]
  for p in ob.proto do
    -- a prototype the world made may be a `Proxy` whose `set` trap runs
    if p == 1 then
      found := true
      fns := fns.join AV.top
    else if p ≥ 2 then
      let (f, a) ← accessorsOn (p - 1) key kind (o :: seen)
      found := found || f
      fns := fns.join a
  return (found, fns)
/-- Store `v` under `key` into every object of `target`. -/
partial def setAV (target : AV) (key : Option String) (v : AV) : M Unit := do
  let definite ← onlyIntrinsics target
  for c in target do
    if c == 0 then
      continue
    if c == 1 then
      setWorld "store into a value the world made";
      escapeAV v;
      continue
    let o := c - 1
    let ob ← getObj o
    match ob.kind with
    | .builtin p =>
      -- the environment: a global, a title, a handler the world keeps
      if p.startsWith "env:" then
        setTrace ("store into " ++ p)
        -- replacing a global that names an intrinsic changes what the name means to every unit
        if let some k := key then
          if intrinsicGlobals.contains k then
            patchIntrinsic "global" (some k) s!"store into {p}.{k}"
      else
        setWorld ("store into " ++ p)
        if definite then
          patchIntrinsic p key s!"store into {p}{key.elim "" ("." ++ ·)}"
      escapeAV v
    | .world =>
      setWorld "store into the world";
      escapeAV v
    | _ =>
      recWrite o
      -- an assignment runs a setter the object or what it inherits has for the key
      let (hit, fns) ← accessorsOn o key "set"
      if hit then
        let _ ← runAccessors (AV.ofObj o) fns [v] ("set" ++ key.getD "*")
      if ob.escaped then
        worldMayHaveAccessors o
      match key with
      | some "__proto__" =>
        joinProto o v
      | some k =>
        joinProp o k v
      | none =>
        joinAny o v
      if ob.escaped then
        escapeAV v
/-- Everything the objects of `a` hold: the values iterating them or copying their properties yields. -/
partial def contentsOf (a : AV) : M AV := do
  let mut parts : Array AV := #[]
  for c in a do
    if c == 0 then
      parts := parts.push AV.prim
    else if c == 1 then
      worldValue "the contents of"
      parts := parts.push AV.top
    else
      let ob ← getObj (c - 1)
      parts := parts.push ob.any
      for v in ob.props.values do
        parts := parts.push v
      unless ob.acc.isEmpty do
        parts := parts.push (← runAccessors #[c] (accessorFns ob none "get") [] "get*")
      if ob.escaped then
        parts := parts.push AV.top
        worldMayHaveAccessors (c - 1)
      match ob.kind with
      | .builtin p =>
        unless p.startsWith "env:" || p.startsWith "vendor" do
          recBuiltinRead p none
        parts := parts.push AV.top
      | _ =>
        pure ()
  return AV.joinMany parts
/-- What iterating the objects of `a` yields, as far as no code runs: what they hold, and for a collection also a pair
that holds it. The entries of a `Map` and of a `Set` are `[key, value]` arrays, and a collection stands for each of its
iterators (`keys`, `values`, `entries`), so any of them may be the one. -/
partial def yieldOf (a : AV) : M AV := do
  let mut r ← contentsOf a
  for c in a do
    if c ≥ 2 && (← getObj (c - 1)).kind matches .coll then
      let pair ← alloc .array (some (mixHash 101 (UInt64.ofNat c)))
      joinAny pair (← contentsOf #[c])
      r := r.join (AV.ofObj pair)
  return r
/-- The keys and values inside the entries an iterable yields (`new Map(entries)`, `Object.fromEntries`): an array
yields the pairs it holds, so they are in the contents of its contents; a collection yields its own keys and values. -/
partial def entryContents (a : AV) : M AV := do
  let mut parts : Array AV := #[]
  for c in a do
    parts := parts.push (← contentsOf (← contentsOf #[c]))
    if c ≥ 2 && (← getObj (c - 1)).kind matches .coll then
      parts := parts.push (← contentsOf #[c])
  return AV.joinMany parts
/-- A call into the world: it may do anything with what it is given, and keep it. -/
partial def worldCall (vals : List AV) : M AV := do
  setWorld ("call of " ++ (← get).callLabel)
  for v in vals do
    escapeAV v
  return AV.top
/-- Apply a call of any abstract value. -/
partial def callVal (c : Nat) (thisV : AV) (args : List AV) (isNew : Bool) (fr : Fr)
    (site : UInt64) : M AV := do
  if c == 0 then
    return #[]
  if c == 1 then
    return ← worldCall (thisV :: args)
  let ob ← getObj (c - 1)
  match ob.kind with
  | .func kind code scope cthis =>
    -- a generator object inherits from the `prototype` of its function: what the program puts there is found through a
    -- value the world made
    if code.generator then
      escapeObj (c - 1)
    if isNew then
      let inst ← alloc .plain (some (mixHash (mixHash fr.path site) 17))
      joinProto inst (← getVal c (some "prototype"))
      let r ← callFunc kind code scope cthis (AV.ofObj inst) args fr site
      return (AV.ofObj inst).join (if r.any (· ≥ 1) then r else #[])
    else
      callFunc kind code scope cthis thisV args fr site
  | .klass .. =>
    if isNew then
      let inst ← alloc .plain (some (mixHash (mixHash fr.path site) 19))
      joinProto inst (← getVal c (some "prototype"))
      construct (c - 1) inst args fr site
    else
      return #[]
  | .builtin path =>
    -- `new String(…)`, `new Number(…)` and `new Boolean(…)` make objects that hold what is stored into them; the rows of
    -- these functions describe the conversions, which return primitives
    if
        isNew &&
          (match table[path]? with
          | some { ret := .prim, .. } => true
          | _ => false) then
      worldCall (thisV :: args)
    else
      callBuiltin path thisV args fr site
  | .bound target bthis bargs =>
    tick
    if (← isBroke) then
      return AV.top
    if fr.depth ≥ maxDepth then
      -- the target may run later, at any time
      escapeAV target
      escapeAV bthis
      for a in bargs do
        escapeAV a
      return ← worldCall (thisV :: args)
    callAll target bthis (bargs ++ args) isNew { fr with depth := fr.depth + 1 } site
  | _ =>
    return #[]
partial def callAll (callee : AV) (thisV : AV) (args : List AV) (isNew : Bool) (fr : Fr)
    (site : UInt64) (literal : Option String := none) : M AV := do
  noteCallPatches callee args literal
  let mut candidates := 0
  for c in callee do
    if c ≥ 2 then
      match (← getObj (c - 1)).kind with
      | .func .. | .klass .. | .bound .. =>
        candidates := candidates + 1
      | _ =>
        pure ()
  if candidates > fanOut then
    modify fun s => { s with unknown := s.unknown.push "many callees" }
    escapeAV callee
    return ← worldCall (thisV :: args)
  let mut r : AV := #[]
  for c in callee do
    r := r.join (← callVal c thisV args isNew fr site)
  return r
/-- Run a function body in a frame of its own. -/
partial def callFunc (kind : FnKind) (code : Function) (scope : Scope) (cthis : AV) (thisV : AV)
    (args : List AV) (fr : Fr) (site : UInt64) : M AV := do
  let key :=
    (mixHash (← codeHash (.function kind code)) (hash (scope.flatMap (·.values))),
      mixHash site (hash (cthis, thisV, args)))
  withMemo key (callFuncRun kind code scope cthis thisV args fr site)
partial def callFuncRun (kind : FnKind) (code : Function) (scope : Scope) (cthis : AV) (thisV : AV)
    (args : List AV) (fr : Fr) (site : UInt64) : M AV := do
  tick
  if (← isBroke) then
    return AV.top
  if fr.depth ≥ maxDepth || code.generator then
    -- The body is not run here: the world may run it, at any time. (A generator's body runs when its iterator is
    -- advanced, in whichever unit does that.)
    escapeCode (.function kind code) scope
    escapeAV cthis
    return ← worldCall (thisV :: args)
  let isArrow := kind == .arrow
  let params := code.params
  let stmts := match code.body with | .block stmts => stmts | .expression _ => #[]
  let selfName := if kind == .expression then idBinders code.id else []
  let path := site
  let retCell ← alloc .cell (some (mixHash path 1))
  let argJoin := AV.joinAll args
  let fr0 : Fr :=
    { scope := scope, this := if isArrow then cthis else thisV, ret := some retCell, path, site,
      depth := fr.depth + 1, klass := fr.klass }
  let paramNames := params.toList.flatMap binders
  -- what the body declares; a name that is also a parameter is the parameter's binding
  let bodyNames :=
    ((stmts.toList.flatMap varNames) ++ lexicalNames stmts).filter (!paramNames.contains ·)
  -- `arguments` is a binding of the function, so an arrow function inside it reads it lexically
  let bindsArguments :=
    !isArrow && !(paramNames ++ bodyNames).contains "arguments" &&
      (← codeInfo (.function kind code)).1.contains "arguments"
  -- the parameters, and the defaults that run in their scope, do not see what the body declares
  let frP ← newFrame fr0 ((if bindsArguments then ["arguments"] else []) ++ selfName ++ paramNames)
  let outer := (← get).cur
  modify fun s => { s with cur := frP }
  if bindsArguments then
    if let some c := frP.scope.head!.get? "arguments" then
      let o ← alloc .array (some (mixHash path 67))
      joinAny o argJoin
      joinAny c (AV.ofObj o)
  if let some n := selfName.head? then
    -- a function expression's own name
    if let some c := frP.scope.head!.get? n then
      let f ← alloc (.func kind code scope cthis) (some (← codeSite fr (.function kind code)))
      joinAny c (AV.ofObj f)
  -- a call with a spread passes `spreadArity` positions, each holding whatever the spread may: a parameter past them too
  let past : AV := if args.length ≥ spreadArity then args.getLast?.getD #[] else #[]
  for (p, i) in params.toList.zipIdx do
    if let .rest argument := p then
      let arr ← alloc .array (some (mixHash path (hash p)))
      joinAny arr (AV.joinAll (args.drop i))
      bindPattern frP argument (AV.ofObj arr)
    else
      bindPattern frP p (args[i]?.getD past)
  let fr1 ←
    if bodyNames.isEmpty then
      pure frP
    else
      newFrame frP bodyNames
  modify fun s => { s with cur := fr1 }
  match code.body with
  | .block stmts =>
    hoistFns fr1 stmts
    for s in stmts do
      exec fr1 s
  | .expression body =>
    let v ← eval fr1 body
    writeVar retCell v
  modify fun s => { s with cur := outer }
  let r ← readVar retCell
  if code.async then
    callThenables r fr (mixHash site 71)
    let p ← alloc .plain (some (mixHash path 23))
    joinProto p (AV.ofObj (← builtinObj "Promise.prototype"))
    joinAny p (r.join AV.top)
    return AV.ofObj p
  return r
/-- The instance fields of a class, run on `inst`: before the constructor for a base class, once `super(…)` has returned for
a derived one. -/
partial def initFields (cls : Nat) (inst : Nat) (fr : Fr) : M Unit := do
  let .klass code scope := (← getObj cls).kind | return
  let fr0 : Fr :=
    { scope := scope, this := AV.ofObj inst, path := mixHash fr.path (hash (shallow (.expr (.class_ code)))),
      site := fr.site, depth := fr.depth, klass := some cls }
  for m in code.body do
    if let .property d := m then
      unless d.static do
        let v ←
          match d.value with
          | none => pure AV.prim
          | some e => eval fr0 e
        recWrite inst
        match propKey d.key with
        | some k =>
          joinProp inst k v
        | none =>
          joinAny inst v
  /-- `new C(args)`: instance fields, then the constructor chain. -/
  partial def construct (cls : Nat) (inst : Nat) (args : List AV) (fr : Fr) (site : UInt64) :
      M AV := do
    tick
    let ob ← getObj cls
    match ob.kind with
    | .klass code scope =>
      if fr.depth ≥ maxDepth then
        escapeObj cls
        return ← worldCall (AV.ofObj inst :: args)
      let path := mixHash site (hash (shallow (.expr (.class_ code))))
      let fr0 : Fr :=
        { scope := scope, this := AV.ofObj inst, path, site, depth := fr.depth + 1,
          klass := some cls }
      let derived := code.superClass.isSome
      -- the fields of a base class exist before its constructor runs; those of a derived class, once `super(…)` returned
      unless derived do
        initFields cls inst fr0
      let ctor :=
        code.body.findSome? fun
          | .method d => if d.kind == .constructor then some d else none
          | _ => none
      match ctor with
      | some m =>
        -- `new` yields the object the constructor returns, if it returns one
        let r ←
          callFunc .expression m.value scope AV.prim (AV.ofObj inst) args { fr0 with depth := fr.depth }
              (mixHash site 29)
        return (AV.ofObj inst).join r
      | none =>
        if derived then
          return (AV.ofObj inst).join (← superCall fr0 args)
      return AV.ofObj inst
    | _ =>
      return AV.ofObj inst
/-- `super(args)`: construct the parent on the same `this`. -/
partial def superCall (fr : Fr) (args : List AV) : M AV := do
  let some cls := fr.klass | return ← worldCall (fr.this :: args)
  let ob ← getObj cls
  let mut r : AV := #[]
  let inst := (fr.this.objs.head?).getD 0
  for c in ob.proto do
    if c == 0 then
      continue
    if c == 1 then
      r := r.join (← worldCall (fr.this :: args))
    else
      let pob ← getObj (c - 1)
      match pob.kind with
      | .klass .. =>
        r := r.join (← construct (c - 1) inst args fr 31)
      | .func kind code scope cthis =>
        r := r.join (← callFunc kind code scope cthis fr.this args fr 37)
      | .builtin path =>
        -- a class object inherits from `Function.prototype`, which is not its superclass. A standard constructor builds
        -- the object that is `this`: it holds what the constructor stored
        unless path == "Function.prototype" do
          setAV fr.this none (← contentsOf (← callBuiltin path fr.this args fr 41))
      | _ =>
        pure ()
  if ob.proto.isEmpty then
    r := r.join (← worldCall (fr.this :: args))
  -- a parent constructor that returns another object makes it `this`, and the rest of the constructor writes that
  -- object, which the analysis does not follow
  let others := r.filter fun c => c ≥ 2 && c - 1 != inst
  unless others.isEmpty do
    escapeAV others
    setWorld "a parent constructor returned another object"
  initFields cls inst fr
  return r
  /-- The descriptors `d` define properties of the objects of `target`: their contents become the target's contents. A
descriptor that may carry a getter or a setter makes the property an accessor: reading it runs code the analysis does
not see. -/
  partial def defineFrom (target : AV) (d : AV) : M Unit := do
    let v ← contentsOf d
    setAV target none v
    noteProps target v
    let mut accessor := false
    for c in d do
      if c == 1 then
        accessor := true
      else if c ≥ 2 then
        let dob ← getObj (c - 1)
        match dob.kind with
        | .plain =>
          if
              dob.props.contains "get" || dob.props.contains "set" || !dob.any.isEmpty ||
                dob.escaped then
            accessor := true
        | _ =>
          accessor := true
    if accessor then
      for c in target do
        if c ≥ 2 then
          modObj (c - 1) fun x => { x with acc := "*" :: x.acc }
/-- [ArraySpeciesCreate](https://tc39.es/ecma262/#sec-arrayspeciescreate)
reads constructor, then @@species, then may construct before copying or
mapping elements. Follow the first Get (including getters) even for a
possibly non-array receiver. Under P1 only the intrinsic Array constructor
is known to have the default species. A primitive cannot supply a custom
species: undefined defaults and the other primitives cause an abrupt exit.

[Array.from](https://tc39.es/ecma262/#sec-array.from) can construct its
receiver after getting the iterator method or array-like length and before
consuming elements. [Array.of](https://tc39.es/ecma262/#sec-array.of)
constructs before storing arguments. Neither reads @@species. Primitive
receivers, plain objects, arrays, collections and arrows cannot be
constructors and default to a fresh Array in these two algorithms.

For any other possible constructor, cover the whole operation as unknown
code, including captures, getters, abrupt exits and a non-fresh result.
This is an unordered footprint, not a simulation of successful completion. -/
partial def arrayConstructor (mode : ArrayConstruction) (thisV : AV) : M (Option AV) := do
  let candidates ← match mode with
    | .ordinary => return none
    | .receiver => pure thisV
    | .species => getAV thisV (some "constructor")
  for c in candidates do
    if c == 1 then return some candidates
    if c ≥ 2 then
      match (← getObj (c - 1)).kind with
      | .builtin "Array" =>
        if mode matches .species then recBuiltinRead "Array" none
      | .plain | .array | .coll | .func .arrow .. =>
        -- Even a non-constructor can own a species getter.
        if mode matches .species then return some candidates
      | _ => return some candidates
  return none
/-- Apply a summary from the table, or a vendor entry. -/
partial def callBuiltin (path : String) (thisV : AV) (args : List AV) (fr : Fr) (site : UInt64) :
    M AV := do
  if path.startsWith "vendor-member:" then
    -- a member the premise lists: allocates a new object of the family, holding the receiver and the arguments
    let fam := (path.drop 14).toString
    let o ← alloc .plain (some (mixHash (mixHash fr.path site) 43))
    modObj o ({ · with fam := some fam })
    joinAny o (AV.joinAll (thisV :: args))
    return AV.ofObj o
  if path.startsWith "vendor:" then
    let key := (path.drop 7).toString
    match (← get).prem.vendor[key]? with
    | some fam =>
      modify fun s => { s with usedVendor := s.usedVendor.insert key }
      let o ← alloc .plain (some (mixHash (mixHash fr.path site) 47))
      modObj o ({ · with fam := some fam })
      joinAny o (AV.joinAll args)
      return AV.ofObj o
    | none =>
      return ← worldCall (thisV :: args)
  -- [Reflect.apply](https://tc39.es/ecma262/#sec-reflect.apply) takes its target
  -- as the first argument; [Function.prototype.apply](https://tc39.es/ecma262/#sec-function.prototype.apply)
  -- takes it from the receiver. Both test callability before accessing the list.
  if path == "Function.prototype.call" || path == "Function.prototype.apply" || path == "Reflect.apply" then
    tick
    if (← isBroke) || fr.depth ≥ maxDepth then
      -- A forwarding chain can conceal an intrinsic store even when the
      -- immediate arguments are not themselves intrinsic objects.
      patchIntrinsic path none "unresolved forwarding at the call limit"
      return ← worldCall (thisV :: args)
    let deeper : Fr := { fr with depth := fr.depth + 1 }
    if path == "Function.prototype.call" then
      return ← callAll thisV (args[0]?.getD #[]) (args.drop 1) false deeper site
    let reflect := path == "Reflect.apply"
    let (target, rest) := if reflect then (args[0]?.getD #[], args.drop 1) else (thisV, args)
    let fns ← hookFns target
    if fns.isEmpty then
      setWorld "apply of a non-callable target"
      return #[]
    let receiver := rest[0]?.getD #[]
    let list := rest[1]?.getD #[]
    -- [CreateListFromArrayLike](https://tc39.es/ecma262/#sec-createlistfromarraylike)
    -- converts length before indexed Gets. As for spread, join all possible
    -- positions, including inherited getters called on the original list.
    -- Null/undefined contribute no object (empty list for Function.apply only).
    let objects := list.filter (· != 0)
    if objects.isEmpty then
      if reflect then
        setWorld "Reflect.apply requires an argument object"
        return #[]
      return ← callAll fns receiver [] false deeper site
    for c in objects do
      let length ← getVal c (some "length") (arrayLike := true)
      convert [length] deeper (mixHash site 89)
    let mut elements : AV := #[]
    for c in objects do
      elements := elements.join (← getVal c none (arrayLike := true))
    return ← callAll fns receiver (spreadArgs elements) false deeper site
  if path == "Function.prototype.bind" then
    let o ←
      alloc (.bound thisV (args[0]?.getD #[]) (args.drop 1))
          (some (mixHash (mixHash fr.path site) 71))
    return AV.ofObj o
  match table[path]? with
  | none =>
    worldCall (thisV :: args)
  | some s =>
    -- a standard function called on a value the world made (`hasOwnProperty.call(v, k)`) queries it
    if thisV.contains 1 then
      worldValue "a standard function called on"
    -- the standard functions convert their operands to numbers, strings and keys
    convert args fr (mixHash site 89)
    if path == "Reflect.get" then
      recBuiltinsRead (AV.joinAll (thisV :: args))
      let target : AV := args[0]?.getD #[]
      -- The argument abstraction can pad a spread even if it supplied no receiver.
      let recv := args[2]?.map (target.join ·)
      return ← getAV target none recv
    if path == "Reflect.set" then
      if let some recv := args[3]? then
        -- A setter or proxy trap on the target can run on the supplied receiver. A data property can instead be
        -- defined directly on that receiver. The ordinary store summary only covers a single object in both roles.
        recBuiltinsRead (AV.joinAll (thisV :: args))
        noteChange (args[0]?.getD #[]) "Reflect.set target"
        noteChange recv "Reflect.set receiver"
        -- A joined argument list can stand for both three and four arguments. A possible
        -- data write installs the value on the default or explicit receiver, even under P3.
        setAV (recv.join (args[0]?.getD #[])) none (args[2]?.getD #[])
        let _ ← worldCall (thisV :: args)
        return AV.prim
    applySummary s thisV args fr site
partial def applySummary (s : Summary) (thisV : AV) (args : List AV) (fr : Fr) (site : UInt64) :
    M AV := do
  let pos (i : Nat) : AV := if i == 0 then thisV else args[i - 1]?.getD #[]
  let all : AV := AV.joinAll (thisV :: args)
  recBuiltinsRead all
  if let some constructors ← arrayConstructor s.arrayConstruction thisV then
    return ← worldCall (constructors :: thisV :: args)
  if s.matchAttempt then
    modify fun st => { st with reads := st.reads.insert matchAttempt }
  if s.world then
    setTrace ("call of " ++ (← get).callLabel)
  for p in s.convertsContents do
    convert [← contentsOf (pos p)] fr (mixHash site (UInt64.ofNat p))
  for p in s.iterates do
    let _ ← iterate (pos p) false
  for p in s.optionalIterates do
    let _ ← iterate (pos p) true
  for p in s.retains do
    escapeAV (pos p)
  for p in s.readsContents do
    let _ ← contentsOf (pos p)
  for (p, m, as) in s.callsMethods do
    runProtocol (pos p) m (as.map pos) fr (mixHash site (hash m))
  for p in s.muts do
    noteChange (pos p) "mutation of"
    for c in pos p do
      if c == 1 then
        setWorld "mutation of a value the world made"
      else if c ≥ 2 then
        let o := c - 1
        recWrite o
        if (← getObj o).escaped then
          escapeAV all
  if s.storeArgs then
    setAV thisV none (AV.joinAll args)
  for (src, dst) in s.store do
    setAV (pos dst) none (pos src)
  -- copying a property reads it: a getter the source has runs
  if let some (first, dst) := s.copiesRest then
    for i in [first:args.length + 1] do
      let v ← contentsOf (pos i)
      setAV (pos dst) none v
      noteProps (pos dst) v
  for (dst, f) in s.accessors do
    setAV (pos dst) none (pos f)
    for c in pos dst do
      if c ≥ 2 then
        modObj (c - 1) fun x => { x with acc := "*" :: x.acc }
  if s.setProto then
    noteChange (pos 1) "prototype of"
    for c in pos 1 do
      if c == 1 then
        setWorld "prototype of a value the world made"
      else if c ≥ 2 then
        joinProto (c - 1) (pos 2)
  if s.define then
    defineFrom (pos 1) (pos 3)
  if let some m := s.defineMap then
    defineFrom (pos 1) (← contentsOf (pos m))
  let deeper : Fr := { fr with depth := fr.depth + 1 }
  -- callbacks that cannot be run from here may run later, at any time
  let tooDeep := fr.depth ≥ maxDepth && !(s.callsWithWorld.isEmpty && s.calls.isEmpty)
  if tooDeep then
    for p in s.callsWithWorld ++ s.calls do
      escapeAV (pos p)
    let _ ← worldCall (thisV :: args)
  for p in s.callsWithWorld do
    unless tooDeep do
      let _ ←
        callAll (pos p) AV.prim [AV.top, AV.top] false deeper
            (mixHash site (UInt64.ofNat (p + 100)))
  let mut calledRet : AV := #[]
  if !s.calls.isEmpty && !tooDeep then
    -- a callback gets elements, indexes, keys, the receiver, an accumulator and a `this`, in an order that depends on the
    -- function: each parameter may hold any of them
    let others : AV :=
      (thisV :: args).zipIdx.foldl
        (fun (acc : AV) (v, i) => if s.calls.contains i then acc else AV.join acc v) #[]
    let given : AV := AV.join (AV.join (← yieldOf others) others) AV.prim
    for round in [0:(if s.accumulates then 2 else 1)] do
      let all := given.join calledRet
      for p in s.calls do
        calledRet :=
          calledRet.join
            (←
              callAll (pos p) all [all, all, all, all] false deeper
                  (mixHash site (UInt64.ofNat (p + 1000 * round))))
  let mkArr (contents : AV) : M AV := do
    let o ← alloc .array (some (mixHash (mixHash fr.path site) 53))
    joinAny o contents
    return AV.ofObj o
  let shape : M AV := do
    match s.ret with
    | .prim =>
      return AV.prim
    | .thisV =>
      return thisV
    | .arg i =>
      return pos (i + 1)
    | .contents p =>
      contentsOf (pos p)
    | .freshOf p =>
      let held ←
        if s.iterates.contains p || s.optionalIterates.contains p then
          yieldOf (pos p)
        else
          contentsOf (pos p)
      mkArr (held.join (if s.returnsCalls then calledRet else #[]))
    | .freshOfCalls =>
      mkArr calledRet
    | .freshPrims =>
      mkArr AV.prim
    | .freshProto p =>
      let o ← alloc .plain (some (mixHash (mixHash fr.path site) 73))
      joinProto o (pos p)
      defineFrom (AV.ofObj o) (← contentsOf (pos 2))
      return AV.ofObj o
    | .protoOf p =>
      let mut r : AV := #[]
      -- a value that is a primitive for certain has the prototypes of the five wrappers; one that only may be has an unknown one
      if pos p == AV.prim then
        return ← primitivePrototypeValue
      for c in pos p do
        if c ≤ 1 then
          r := r.join AV.top
        else
          let ob ← getObj (c - 1)
          r := r.join ob.proto
          match ob.kind with
          | .builtin q =>
            if q.startsWith "env:" || q.startsWith "vendor" then
              r := r.join AV.top
            else
              match builtinProto q with
              | some pp =>
                r := r.join (AV.ofObj (← builtinObj pp))
              | none =>
                pure ()
          | _ =>
            pure ()
      return r
    | .freshOfEntries p =>
      let o ← alloc .plain (some (mixHash (mixHash fr.path site) 83))
      joinAny o (← entryContents (pos p))
      return AV.ofObj o
    | .iterResultOf p =>
      let o ← alloc .plain (some (mixHash (mixHash fr.path site) 91))
      joinProp o "value" (← yieldOf (pos p))
      joinProp o "done" AV.prim
      return AV.ofObj o
    | .descriptorOf p =>
      let o ← alloc .plain (some (mixHash (mixHash fr.path site) 79))
      joinProp o "value" (← contentsOf (pos p))
      -- the source may be an accessor: then the descriptor has a getter
      for c in pos p do
        if c == 1 then
          joinProp o "get" AV.top
        else if c ≥ 2 then
          let sob ← getObj (c - 1)
          if !sob.acc.isEmpty || sob.escaped then
            joinProp o "get" AV.top
      return AV.ofObj o
    | .freshArgs =>
      mkArr (AV.joinAll args)
    | .concatLike =>
      let given := AV.joinAll args
      mkArr (((← contentsOf thisV).join given).join (← contentsOf given))
    | .flatLike p =>
      -- arrays nest to any depth: until a level adds nothing
      let mut every ← contentsOf (pos p)
      repeat
        let more := every.join (← contentsOf every)
        if more == every then
          break
        every := more
      mkArr every
    | .entriesOf p =>
      mkArr (← mkArr ((← contentsOf (pos p)).join AV.prim))
    | .freshOfCallsFlat =>
      mkArr (calledRet.join (← contentsOf calledRet))
    | .inst proto =>
      let o ←
        alloc (if proto == "Map.prototype" || proto == "Set.prototype" then .coll else .plain)
            (some (mixHash (mixHash fr.path site) 61))
      joinProto o (AV.ofObj (← builtinObj proto))
      -- `new Map(entries)` holds the keys and values inside the entries, `new Set(items)` the items
      if proto == "Map.prototype" then
        joinAny o (← entryContents (pos 1))
      else if proto == "Set.prototype" then
        joinAny o (← yieldOf (pos 1))
      else
        joinAny o (AV.joinAll args)
      if proto == "Error.prototype" then
        joinProp o "message" AV.prim
        joinProp o "stack" AV.prim
      return AV.ofObj o
  let r ← shape
  -- what a callback returned (`reduce`) and the initial value may be what the call returns
  let extra : AV :=
    AV.join (s.alsoReturns.foldl (fun (acc : AV) p => AV.join acc (pos p)) #[])
      (if s.returnsCalls then calledRet else #[])
  return r.join extra
-- ## Expressions
/-- What an operator, a template string or a property key does to an operand: it converts it to a primitive, which runs
the operand's `valueOf` and `toString` (and `Symbol.toPrimitive`, which is a computed key and so is among the members
looked up). The lookups find what the program defines, and the calls are run; an object the world may hold has a
callee that is the world, and a value the world made is unknown code (`worldValue`). -/
partial def convert (vs : List AV) (fr : Fr) (site : UInt64) : M Unit := do
  -- each array is looked into once, however the arrays nest
  let mut seen : Std.HashSet Nat := {}
  let mut work : List AV := vs
  while true do
    let v :: rest := work | break
    work := rest
    for c in v do
      if c == 1 then
        worldValue "a conversion of"
      else if c ≥ 2 then
        let ob ← getObj (c - 1)
        if ob.escaped then
          worldMayHaveAccessors (c - 1)
        match ob.kind with
        | .builtin _ =>
          pure ()
        | .array | .coll =>
          -- `Array.prototype.toString` calls `join`, which converts the elements. (`any` holds the elements, not methods:
          -- unless the object has a hook, where a function stored without a name, and what it inherits, may be one.)
          unless seen.contains c do
            seen := seen.insert c
            for k in ["valueOf", "toString", "join"] do
              let f ←
                if ob.hook then
                  hookFns ((← getVal c (some k)).join ob.any)
                else
                  pure (ob.props.getD k #[])
              unless f.isEmpty do
                let _ ← callHooks #[c] f [] fr (mixHash site (hash k))
            if ob.kind matches .array then
              work := ob.any :: work
        | _ =>
          if ← chainHasHook (c - 1) then
            for k in ["valueOf", "toString"] do
              let f ← hookFns (← getVal c (some k))
              unless f.isEmpty do
                let _ ← callHooks #[c] f [] fr (mixHash site (hash k))
  /-- Whether converting the object may run a function: it or what it inherits has a hook. -/
  partial def chainHasHook (o : Nat) (seen : List Nat := []) : M Bool := do
    if seen.contains o then
      return false
    if seen.length > 10 then
      return true
    let ob ← getObj o
    if ob.hook || !ob.acc.isEmpty then
      return true
    for p in ob.proto do
      if p == 1 || (p ≥ 2 && (← chainHasHook (p - 1) (o :: seen))) then
        return true
    return false
/-- The candidates for a hook: the functions of the program and the standard ones (a standard function used as a hook
does what its row says: `valueOf: Array.prototype.shift` changes its receiver), and a value the world made, which may
be a function of the program that came back. -/
partial def hookFns (f : AV) : M AV := do
  let mut r : AV := #[]
  for d in f do
    if d == 1 then
      r := r.join AV.top
    else if d ≥ 2 then
      match (← getObj (d - 1)).kind with
      | .func .. | .klass .. | .bound .. | .builtin _ =>
        r := r.join (AV.ofObj (d - 1))
      | _ =>
        pure ()
  return r
/-- A standard function calls a method of an object through its protocol (`test` calls `exec`, `replace` calls the
`Symbol.replace` of its pattern): the functions the program defined under that name are called with `args`. -/
partial def runProtocol (target : AV) (name : String) (args : List AV) (fr : Fr) (site : UInt64) :
    M Unit := do
  for c in target do
    if c ≥ 2 then
      let fns ← hookFns (← getVal c (some name))
      unless fns.isEmpty do
        let _ ← callHooks #[c] fns args fr site
/-- A thenable the program defined has its `then` called when a promise is resolved with it (`await`, the value an async
function returns). -/
partial def callThenables (v : AV) (fr : Fr) (site : UInt64) : M Unit := do
  for c in v do
    if c == 1 then
      worldValue "the then of"
    else if c ≥ 2 then
      let mut fns : AV := #[]
      for d in ← getVal c (some "then") do
        if d ≥ 2 then
          match (← getObj (d - 1)).kind with
          | .func .. | .klass .. | .bound .. =>
            fns := fns.join (AV.ofObj (d - 1))
          | _ =>
            pure ()
      unless fns.isEmpty do
        let _ ← callAll fns (AV.ofObj (c - 1)) [AV.top, AV.top] false fr site
/-- `await v`, or one step of `for await`: the rest of the async function runs after the program, in the order the
awaits were reached, so the unit that awaits is an effect and two such units keep their order. -/
partial def awaitValue (v : AV) (fr : Fr) (site : UInt64) : M Unit := do
  setTrace "await"
  callThenables v fr site
partial def evalIdent (fr : Fr) (n : String) : M AV := do
  match ← lookup fr n with
  | some c =>
    readVar c
  | none =>
    if let some (src, imp) := (← get).imports[n]? then
      modify fun s => { s with reads := s.reads.insert n }
      let key := src ++ "#" ++ imp
      if (← get).prem.vendor.contains key then
        modify fun s => { s with usedVendor := s.usedVendor.insert key }
        return AV.ofObj (← builtinObj ("vendor:" ++ key))
      else
        return AV.top
    else if n == "undefined" then
      return #[]
    else if primGlobals.contains n then
      return AV.prim
    else if intrinsicGlobals.contains n then
      recBuiltinRead "global" (some n)
      return AV.ofObj (← builtinObj n)
    else if envGlobals.contains n then
      return AV.ofObj (← builtinObj ("env:" ++ n))
    else
      -- A host global can be an accessor that calls a previously escaped closure.
      setWorld ("read of host global " ++ n)
      return AV.top
partial def evalArgs (fr : Fr) (args : Array Element) : M (List AV) := do
  let mut out : List AV := []
  -- from the first spread on, a position may hold anything the spread or an argument after it holds
  let mut spread := false
  let mut rest : AV := #[]
  for a in args do
    match a with
    | .spread argument =>
      let v ← eval fr argument
      spread := true
      rest := rest.join (← iterate v)
    | .expr e =>
      let v ← eval fr e
      if spread then
        rest := rest.join v
      else
        out := out ++ [v]
  return if spread then out ++ spreadArgs rest else out
/-- Whether the object or what it inherits holds a value under a key the analysis does not know. -/
partial def mayHaveComputedKey (o : Nat) (seen : List Nat := []) : M Bool := do
  if seen.contains o then
    return false
  if seen.length > 10 then
    return true
  let ob ← getObj o
  if ob.kind matches .builtin _ then
    return false
  if !ob.any.isEmpty || !ob.acc.isEmpty || ob.escaped || ob.fam.isSome then
    return true
  for p in ob.proto do
    if p == 1 || (p ≥ 2 && (← mayHaveComputedKey (p - 1) (o :: seen))) then
      return true
  return false
/-- Whether a value the world made is among `v` or among what the objects of `v` inherit from: a query that walks the
prototypes (`in`, `instanceof`, `for…in`) then reaches it. -/
partial def reachesWorldValue (v : AV) (seen : List Nat := []) : M Bool := do
  for c in v do
    if c == 1 then
      return true
    if c ≥ 2 && !seen.contains (c - 1) then
      if seen.length > 10 then
        return true
      if ← reachesWorldValue (← getObj (c - 1)).proto ((c - 1) :: seen) then
        return true
  return false
/-- The values iterating `v` yields (spread, `for … of`, array destructuring). -/
partial def iterate (v : AV) (optional : Bool := false) : M AV := do
  let mut r : AV := #[]
  for c in v do
    if c == 0 then
      r := r.join AV.prim
    else if c == 1 then
      r := r.join (← worldCall [AV.top])
    else
      let ob ← getObj (c - 1)
      match ob.kind with
      | .array | .coll =>
        -- unless the program stored a function under a key the analysis does not know: that may be a `Symbol.iterator`
        if ob.hook then
          r := r.join (← worldCall [AV.ofObj (c - 1)])
        else
          r := r.join (← yieldOf (AV.ofObj (c - 1)))
      | _ =>
        -- another object is iterable only through a `Symbol.iterator` the program defined, which is a computed key
        if optional && !(← mayHaveComputedKey (c - 1)) then
          r := r.join (← contentsOf (AV.ofObj (c - 1)))
        else
          r := r.join (← worldCall [AV.ofObj (c - 1)])
  return r
partial def eval (fr : Fr) (e : Expr) : M AV := do
  if (← isBroke) then
    return AV.top
  tick
  let node := Node.ofExpr e
  match e with
  | .literal l =>
    if
        l.key == some "null" ||
          (l.key.isNone && l.regex.isNone && l.value == some .null && l.raw == some "null") then
      return #[]
    if l.key.any (·.startsWith "r:") || l.regex.isSome then
      let o ← alloc .plain (some (siteOf fr node))
      joinProto o (AV.ofObj (← builtinObj "RegExp.prototype"))
      return AV.ofObj o
    return AV.prim
  | .identifier id =>
    evalIdent fr id.name
  | .this_ =>
    return fr.this
  -- `import.meta` is the module's record of its environment; `new.target` is the function being constructed, or nothing
  | .metaProperty meta_ _ =>
    if meta_.name == "import" then
      return AV.ofObj (← builtinObj "env:import.meta")
    else
      return AV.top
  | .chain inner =>
    eval fr inner
  | .template t =>
    let vs ← t.expressions.toList.mapM (eval fr)
    convert vs fr (shallow node)
    return AV.prim
  | .taggedTemplate tag quasi =>
    let (callee, thisV) ← evalCallee fr tag
    let vs ← quasi.expressions.toList.mapM (eval fr)
    let strs ← alloc .array (some (siteOf fr node))
    callAll callee thisV (AV.ofObj strs :: vs) false fr (shallow node)
  | .array elements =>
    let o ← alloc .array (some (siteOf fr node))
    for el in elements do
      match el with
      | none => continue
      | some (.spread argument) => joinAny o (← iterate (← eval fr argument))
      | some (.expr x) => joinAny o (← eval fr x)
    return AV.ofObj o
  | .object members =>
    evalObject fr node members
  | .function_ f =>
    return AV.ofObj (← alloc (.func .expression f fr.scope fr.this) (some (← codeSite fr (.function .expression f))))
  | .arrow f =>
    return AV.ofObj (← alloc (.func .arrow f fr.scope fr.this) (some (← codeSite fr (.function .arrow f))))
  | .class_ c =>
    evalClass fr c
  | .unary op argument =>
    let arg := if op == .delete then unwrap argument else argument
    if op == .delete then
      if let .member m := arg then
        let o ← eval fr m.object
        if let .computed p := m.property then
          convert [← eval fr p] fr (shallow (.expr arg))
        setAV o (memberKey m) AV.prim
        return AV.prim
    let v ← eval fr arg
    unless [.typeof, .void, .not, .delete].contains op do
      convert [v] fr (shallow node)
    return if op == .void then #[] else AV.prim
  | .binary op left right =>
    let a ← eval fr left
    let b ← eval fr right
    binaryEffects fr node op a b
  | .privateIn name right =>
    -- the left operand is a private name, which the analysis gives up on as an expression
    let a ←
      if (← isBroke) then pure AV.top
      else
        tick
        giveUp "PrivateIdentifier" (.privateName name)
        pure AV.top
    let b ← eval fr right
    binaryEffects fr node .in_ a b
  | .logical _ left right =>
    let a ← eval fr left
    let b ← eval fr right
    return a.join b
  | .conditional test consequent alternate =>
    let _ ← eval fr test
    let a ← eval fr consequent
    let b ← eval fr alternate
    return a.join b
  | .sequence expressions =>
    let mut r : AV := AV.prim
    for x in expressions do
      r ← eval fr x
    return r
  | .member m =>
    if m.object matches .super then
      -- the method it names is not looked up: what `this` inherits may run, at any time
      escapeAV fr.this
      giveUp "super member" node
      return AV.top
    let o ← eval fr m.object
    if let .computed p := m.property then
      convert [← eval fr p] fr (shallow node)
    getAV o (memberKey m)
  | .assign op left right =>
    evalAssign fr node op left right
  | .update _ _ t =>
    -- reads the target, converts what it read to a number, and assigns
    if let .member m := t then
      let o ← eval fr m.object
      if let .computed p := m.property then
        convert [← eval fr p] fr (shallow node)
      convert [← getAV o (memberKey m)] fr (shallow node)
      setAV o (memberKey m) AV.prim
    else
      convert [← eval fr t] fr (shallow node)
      assignToExpr fr t AV.prim
    return AV.prim
  | .call callee arguments _ =>
    evalCall fr node callee arguments false
  | .new callee arguments =>
    evalCall fr node callee arguments true
  | .await argument =>
    awaitValue (← eval fr argument) fr (shallow node)
    return AV.top.join AV.prim
  | .importCall source _ =>
    let v ← eval fr source
    worldCall [v]
  | .super | .yield .. | .unknown .. =>
    giveUp node.type node
    return AV.top
/-- What a binary operator does to its operands, once they are evaluated. -/
partial def binaryEffects (fr : Fr) (node : Node) (op : BinaryOperator) (a b : AV) : M AV := do
  if op == .in_ then
    recBuiltinsRead b
    if ← reachesWorldValue b then
      worldValue "in on"
  if op == .instanceof then
    runProtocol b "@@hasInstance" [a] fr (shallow node)
    if ← reachesWorldValue a then
      worldValue "instanceof on"
  unless op == .strictEq || op == .strictNe do
    convert [a, b] fr (shallow node)
  return AV.prim
partial def evalObject (fr : Fr) (node : Node) (members : Array ObjectMember) : M AV := do
  let o ← alloc .plain (some (siteOf fr node))
  for member in members do
    match member with
    | .spread argument =>
      let src ← eval fr argument
      for c in src do
        if c ≥ 2 then
          let sob ← getObj (c - 1)
          unless sob.acc.isEmpty do
            setWorld "getter or setter"
      joinAny o (← contentsOf src)
    | .property p =>
      if let .computed k := p.key then
        convert [← eval fr k] fr (shallow (.property p))
      let key := propKey p.key
      let v ← eval fr p.value
      match p.kind with
      | .get | .set =>
        let kind := if p.kind == .get then "get" else "set"
        -- the function is kept under its own key so that escaping finds it; reads of the key are a world call
        modObj o fun x => { x with acc := (key.getD "*") :: x.acc }
        match key with
        | some k =>
          joinProp o (kind ++ ":" ++ k) v
        | none =>
          joinAny o v
      | .init =>
        match key with
        -- `__proto__: v` in a literal sets the prototype
        | some "__proto__" =>
          if p.key matches .computed _ || p.shorthand || p.method then
            joinProp o "__proto__" v
          else
            joinProto o v
        | some k =>
          joinProp o k v
        | none =>
          joinAny o v
  return AV.ofObj o
partial def evalClass (fr : Fr) (c : Class) : M AV := do
  let superAV ←
    match c.superClass with
    | some s => eval fr s
    | none => pure #[]
  let site ← codeSite fr (.class_ c)
  let cname := idBinders c.id
  let innerCell ← alloc .cell (some (mixHash site 2))
  let scope' :=
    match cname.head? with
    | some n => (({} : Std.HashMap String Nat).insert n innerCell) :: fr.scope
    | none => fr.scope
  let C ← alloc (.klass c scope') (some site)
  let P ← alloc .plain (some (mixHash site 3))
  joinAny innerCell (AV.ofObj C)
  joinProp C "prototype" (AV.ofObj P)
  joinProp P "constructor" (AV.ofObj C)
  joinProto C superAV
  let objProto := AV.ofObj (← builtinObj "Object.prototype")
  let superProto ←
    if c.superClass.isSome then
      getAV superAV (some "prototype")
    else
      pure objProto
  joinProto P superProto
  let fr' : Fr :=
    { fr with
      scope := scope', this := AV.ofObj C }
  -- every method and accessor is defined, and every computed key evaluated, in order; then the static fields and
  -- blocks run, in order
  for m in c.body do
    match m with
    | .method d =>
      let target := if d.static then C else P
      if let .computed k := d.key then
        convert [← eval fr' k] fr' (shallow (.classMember m))
      let key := propKey d.key
      let f ← alloc (.func .expression d.value scope' AV.prim) (some (mixHash site (← cachedHash d)))
      match d.kind with
      | .constructor =>
        pure ()
      | .get | .set =>
        let kind := if d.kind == .get then "get" else "set"
        modObj target fun x => { x with acc := (key.getD "*") :: x.acc }
        match key with
        | some k =>
          joinProp target (kind ++ ":" ++ k) (AV.ofObj f)
        | none =>
          joinAny target (AV.ofObj f)
      | .method =>
        match key with
        | some k =>
          joinProp target k (AV.ofObj f)
        | none =>
          joinAny target (AV.ofObj f)
    | .property d =>
      if let .computed k := d.key then
        convert [← eval fr' k] fr' (shallow (.classMember m))
    | .staticBlock _ =>
      pure ()
  for m in c.body do
    match m with
    | .property d =>
      if d.static then
        if let some value := d.value then
          let v ← eval fr' value
          recWrite C
          match propKey d.key with
          | some k =>
            joinProp C k v
          | none =>
            joinAny C v
    | .staticBlock stmts =>
      let fr'' ← newFrame fr' (lexicalNames stmts ++ stmts.toList.flatMap varNames)
      hoistFns fr'' stmts
      for s in stmts do
        exec fr'' s
    | .method _ =>
      pure ()
  return AV.ofObj C
/-- How a callee is written, for the reason a call is a call into the world. -/
partial def calleeLabel (fr : Fr) (e : Expr) : M String := do
  match e with
  | .identifier id =>
    let n := id.name
    match ← lookup fr n with
    | some c =>
      return (match (← getObj c).name with
        | some m => "variable " ++ m
        | none => "local " ++ n)
    | none =>
      match (← get).imports[n]? with
      | some (src, imp) =>
        return s!"import {src}#{imp}"
      | none =>
        return "global " ++ n
  | .member m =>
    return (← calleeLabel fr m.object) ++ "." ++ ((memberKey m).getD "[]")
  | .call callee .. =>
    return (← calleeLabel fr callee) ++ "()"
  | .chain inner =>
    calleeLabel fr inner
  | .this_ =>
    return "this"
  | e =>
    return (Node.ofExpr e).type
/-- The function a call or a tagged template calls, and its `this`: the object of a member access, also through an
optional chain (`(a?.b)()` calls with `a` as `this`, like `a.b()`). -/
partial def evalCallee (fr : Fr) (callee : Expr) : M (AV × AV) := do
  match unwrap callee with
  | .member m =>
    if m.object matches .super then
      return (← eval fr callee, AV.prim)
    let o ← eval fr m.object
    if let .computed p := m.property then
      convert [← eval fr p] fr (shallow (.expr (.member m)))
    return (← getAV o (memberKey m), o)
  | _ =>
    return (← eval fr callee, AV.prim)
partial def evalCall (fr : Fr) (node : Node) (callee : Expr) (arguments : Array Element) (isNew : Bool) :
    M AV := do
  let site := shallow node
  if callee matches .super then
    let args ← evalArgs fr arguments
    return ← superCall fr args
  if (unwrap callee) matches .identifier { name := "eval", .. } && !isNew then
    -- a direct eval reads any name in scope by its spelling: everything this unit can see escapes
    giveUp "direct eval" node
    return AV.top
  let (calleeV, thisV) ← evalCallee fr callee
  let args ← evalArgs fr arguments
  let label ← calleeLabel fr callee
  modify fun s => { s with callLabel := label }
  callAll calleeV thisV args isNew fr site (secondLiteral arguments)
/-- Assign `v` to an identifier or a pattern. -/
partial def assignTo (fr : Fr) (t : Pattern) (v : AV) : M Unit := do
  match t with
  | .identifier id =>
    let n := id.name
    match ← lookup fr n with
    | some c =>
      writeVar c v
    | none =>
      setWorld ("assignment to the global " ++ n);
      escapeAV v
      -- replacing a global that names an intrinsic changes what the name means to every unit
      if intrinsicGlobals.contains n then
        patchIntrinsic "global" (some n) s!"assignment to {n}"
  | .member m =>
    let o ← eval fr m.object
    if let .computed p := m.property then
      convert [← eval fr p] fr (shallow (.expr (.member m)))
    setAV o (memberKey m) v
    -- a function under a key the analysis does not know may be a `Symbol.iterator` or a conversion hook
    if (memberKey m).isNone then
      noteProps o v
  | _ =>
    bindPattern fr t v
/-- Assign to the argument of `++` or `--`. -/
partial def assignToExpr (fr : Fr) (t : Expr) (v : AV) : M Unit := do
  match t with
  | .identifier id => assignTo fr (.identifier id) v
  | .member m => assignTo fr (.member m) v
  | e => giveUp (Node.ofExpr e).type (.ofExpr e)
/-- Bind a pattern (declaration, parameter, assignment target) to a value. -/
partial def bindPattern (fr : Fr) (p : Pattern) (v : AV) : M Unit := do
  match p with
  | .identifier _ | .member _ =>
    assignTo fr p v
  | .object properties =>
    for q in properties do
      match q with
      | .rest argument =>
        let rest ← alloc .plain (some (siteOf fr (.pattern (.rest argument))))
        joinAny rest (← contentsOf v)
        bindPattern fr argument (AV.ofObj rest)
      | .property key value shorthand =>
        if let .computed k := key then
          convert [← eval fr k] fr (shallow (.patternProperty key value shorthand))
        bindPattern fr value (← getAV v (propKey key))
  | .array elements =>
    let elems ← iterate v
    for e in elements do
      match e with
      | none => pure ()
      | some (.rest argument) =>
        let rest ← alloc .array (some (siteOf fr (.pattern (.rest argument))))
        joinAny rest elems
        bindPattern fr argument (AV.ofObj rest)
      | some e =>
        bindPattern fr e elems
  | .assign left right =>
    let d ← eval fr right
    bindPattern fr left (v.join d)
  | .rest argument =>
    bindPattern fr argument v
partial def evalAssign (fr : Fr) (node : Node) (op : AssignmentOperator) (l : Pattern) (right : Expr) :
    M AV := do
  let r ← eval fr right
  if op == .assign then
    assignTo fr l r
    return r
  -- compound: read the target, combine, assign
  let cur ←
    match l with
    | .identifier id => eval fr (.identifier id)
    | .member m => eval fr (.member m)
    | _ => pure AV.top
  let isLogical := op matches .logical _
  if !isLogical then
    convert [cur, r] fr (shallow node)
  let nw := if isLogical then cur.join r else AV.prim
  assignTo fr l nw
  return nw
-- ## Statements
/-- A function declaration is bound when its scope is entered. -/
partial def hoistFn (fr : Fr) (f : Function) : M Unit := do
  let o ← alloc (.func .declaration f fr.scope AV.prim) (some (← codeSite fr (.function .declaration f)))
  for n in idBinders f.id do
    if let some c ← lookup fr n then
      joinAny c (AV.ofObj o)
/-- Function declarations are bound when their scope is entered. -/
partial def hoistFns (fr : Fr) (stmts : Array Stmt) : M Unit := do
  for s in stmts do
    if let .declaration (.function_ f) := s then
      hoistFn fr f
/-- A module's function declarations, also exported ones, are bound before any code runs. -/
partial def hoistItem (fr : Fr) : ModuleItem → M Unit
  | .statement s => hoistFns fr #[s]
  | .exportNamed { declaration := some (.function_ f), .. } | .exportDefault (.function_ f) => hoistFn fr f
  | _ => pure ()
/-- Repeat `body` until a pass changes nothing. -/
partial def fixLoop (body : M Unit) : M Unit := do
  let mut n := 0
  repeat
    let c0 := (← get).changes
    body
    n := n + 1
    if (← get).changes == c0 then
      break
    if n ≥ 6 then
      modify fun s => { s with broke := true }
      break
partial def exec (fr : Fr) (s : Stmt) : M Unit := do
  if (← isBroke) then
    return
  tick
  let node := Node.stmt s
  match s with
  | .expression e _ =>
    let _ ← eval fr e
  | .declaration (.variable d) =>
    -- `using` calls `[Symbol.dispose]` when the scope ends
    if d.kind == .using || d.kind == .awaitUsing then
      giveUp "using" node
    for v in d.declarations do
      let value ←
        match v.init with
        | none => pure AV.prim
        | some i => eval fr i
      bindPattern fr v.id value
  | .declaration (.function_ _) | .empty | .debugger | .break_ _ | .continue_ _ =>
    pure ()
  | .declaration (.class_ c) =>
    let v ← evalClass fr c
    for n in idBinders c.id do
      if let some cell ← lookup fr n then
        writeVar cell v
  | .return_ argument =>
    let v ←
      match argument with
      | none => pure AV.prim
      | some a => eval fr a
    if let some r := fr.ret then
      writeVar r v
  | .throw argument =>
    let v ← eval fr argument
    modify fun st => { st with thrown := st.thrown.join v }
    -- a `throw` that no `catch` around it takes may end the evaluation of the bundle: what ran before it is all that
    -- ran, so the unit keeps its place among the effects, and among the units that declare what the world can still
    -- see afterwards
    if (← get).guarded == 0 then
      setWorld "a throw"
  | .if_ test consequent alternate =>
    let _ ← eval fr test
    exec fr consequent
    if let some a := alternate then
      exec fr a
  | .block stmts =>
    let names := lexicalNames stmts
    let fr' ←
      if names.isEmpty then
        pure fr
      else
        newFrame fr names
    hoistFns fr' stmts
    for t in stmts do
      exec fr' t
  | .labeled _ body =>
    exec fr body
  | .for_ init test update body =>
    let fr' ←
      newFrame fr (match init with | some (.variable d) => lexicalNames #[.declaration (.variable d)] | _ => [])
    match init with
    | some (.variable d) => exec fr' (.declaration (.variable d))
    | some (.expr e) => let _ ← eval fr' e
    | none => pure ()
    fixLoop do
        if let some t := test then
          let _ ← eval fr' t
        exec fr' body
        if let some u := update then
          let _ ← eval fr' u
  | .forIn left right body | .forOf _ left right body =>
    if let .variable d := left then
      if d.kind == .using || d.kind == .awaitUsing then
        giveUp "using" node
    let fr' ←
      newFrame fr (match left with | .variable d => lexicalNames #[.declaration (.variable d)] | .pattern _ => [])
    let rightV ← eval fr right
    let isForOf := s matches .forOf ..
    if !isForOf then
      recBuiltinsRead rightV
      if ← reachesWorldValue rightV then
        worldValue "for-in over"
    let elems ←
      if isForOf then
        iterate rightV
      else
        pure AV.prim
    if s matches .forOf true .. then
      awaitValue elems fr (shallow node)
    fixLoop do
        match left with
        | .variable d =>
          for v in d.declarations do
            bindPattern fr' v.id elems
        | .pattern p =>
          bindPattern fr' p elems
        exec fr' body
  | .while_ test body | .doWhile body test =>
    fixLoop do
        let _ ← eval fr test
        exec fr body
  | .try_ block handler finalizer =>
    match handler with
    | none =>
      exec fr (.block block)
    | some _ =>
      modify fun st => { st with guarded := st.guarded + 1 }
      exec fr (.block block)
      modify fun st => { st with guarded := st.guarded - 1 }
    if let some h := handler then
      let fr' ← newFrame fr (h.param.toList.flatMap binders)
      let err ← alloc .plain (some 83)
      joinProto err (AV.ofObj (← builtinObj "Error.prototype"))
      joinProp err "message" AV.prim
      joinProp err "stack" AV.prim
      -- code that was not run here may have thrown anything the world holds
      let foreign : AV := if (← get).unk then AV.top else #[]
      if let some param := h.param then
        bindPattern fr' param (((← get).thrown.join (AV.ofObj err)).join foreign)
      exec fr' (.block h.body)
    if let some f := finalizer then
      exec fr (.block f)
  | .switch discriminant cases =>
    let _ ← eval fr discriminant
    let bodies := cases.flatMap (·.consequent)
    let fr' ← newFrame fr (lexicalNames bodies)
    hoistFns fr' bodies
    for c in cases do
      if let some t := c.test then
        let _ ← eval fr' t
      for t in c.consequent do
        exec fr' t
  | .unknown .. =>
    giveUp node.type node
/-- Run a top-level statement. A module declaration is a step of its own, around its declaration. -/
partial def execItem (fr : Fr) (item : ModuleItem) : M Unit := do
  if let .statement s := item then
    return ← exec fr s
  if (← isBroke) then
    return
  tick
  match item with
  | .exportNamed { declaration := some decl, .. } =>
    exec fr (.declaration decl)
  | .exportNamed _ =>
    pure ()
  | .exportDefault (.function_ f) =>
    exec fr (.declaration (.function_ f))
  | .exportDefault (.class_ c) =>
    exec fr (.declaration (.class_ c))
  | .exportDefault (.expression e) =>
    let _ ← eval fr e
  | _ =>
    let node := Node.ofModuleItem item
    giveUp node.type node
end

/-! ## The whole bundle -/

/-- The objects that hold each object: through contents, prototypes and the cells a function captured. A module-scope
variable is a stop of `namesReaching`, so the functions that mention it are not parents of its cell. -/
def parentsOf (s : St) : Array (Array Nat) :=
  Id.run do
    let n := s.objs.size
    let mut par : Array (Array Nat) := Array.replicate n #[]
    for o in [0:n] do
      let ob := s.objs[o]!
      let mut kids : List Nat := []
      for v in ob.props.values do
        kids := kids ++ AV.objs v
      kids := kids ++ AV.objs ob.any ++ AV.objs ob.proto
      match ob.kind with
      | .func _ _ scope this =>
        kids := kids ++ AV.objs this
        for fr in scope do
          kids := kids ++ fr.values
      | .klass _ scope =>
        for fr in scope do
          kids := kids ++ fr.values
      | .bound target this args =>
        kids := kids ++ AV.objs target ++ AV.objs this ++ (args.flatMap AV.objs)
      | _ =>
        pure ()
      for k in kids do
        unless s.objs[k]!.kind matches .builtin _ do
          par := par.modify k (·.push o)
    return par

/-- The module-scope names from which something in `starts` can be reached: through what an object holds, what a
prototype holds, and the variables a closure captured. -/
partial def namesReaching (s : St) (par : Array (Array Nat)) (starts : List Nat) : Array String :=
  Id.run do
    let mut seen : Std.HashSet Nat := {}
    let mut work := starts
    let mut out : Array String := #[]
    while !work.isEmpty do
      match work with
      | [] =>
        break
      | o :: rest =>
        work := rest
        if seen.contains o then
          continue
        seen := seen.insert o
        -- a module-scope variable is read by mentioning it: the search stops there, it does not go on to the functions
        -- that mention the variable
        if let some n := s.objs[o]!.name then
          out := out.push n
        else
          work := par[o]!.toList ++ work
    return dedupeArr out

structure UnitEff where
  /-- touches the environment or runs code that is not seen -/
  world : Bool
  /-- runs code that is not seen -/
  unk : Bool
  /-- the first reason it touches the world, and the first reason it runs unknown code -/
  why : String
  whyUnk : String
  /-- module-scope names the run read -/
  reads : Array String
  /-- the module-scope names whose objects it may have changed -/
  writes : Array String

structure Result where
  units : Array UnitEff
  /-- names from which an object the world may hold can be reached -/
  escaped : Array String
  /-- vendor entries the verdict relied on -/
  used : Array String
  /-- node types the interpreter did not understand -/
  unknown : Array String
  /-- units that exhausted the budget -/
  gaveUp : Nat
  objects : Nat
  /-- a line per escaped object, for debugging -/
  escapedObjs : Array String
  /-- abstract steps each unit took -/
  steps : Array Nat
  /-- the biggest abstract values: (size, object) -/
  biggest : Array (Nat × String)
  dbg : Array Nat
  /-- what the bundle changes in the intrinsics -/
  patches : Array Patch

def analyze (units : Array ModuleItem) (imports : Std.HashMap String (String × String)) (prem : Premises)
    (exported : Array String) : Result :=
  let act : M (Array (Bool × Bool × String × String × Array Nat × Array String) × Nat × Array Nat) := do
    modify fun s => { s with imports, prem }
    for u in units do
      for n in topDefs u do
        let c ← alloc .cell none
        modObj c ({ · with name := some n })
        modify fun s => { s with mods := s.mods.insert n c }
    -- what other modules can observe while this one runs is held by the world from the start
    for n in exported do
      if let some c := (← get).mods[n]? then escapeObj c
    -- a module's function declarations exist before any code runs
    for (u, i) in units.toList.zipIdx do
      modify fun s => { s with unit := i }
      hoistItem { path := UInt64.ofNat (i + 1) } u
    let mut out : Array (Bool × Bool × String × String × Array Nat × Array String) := #[]
    let mut steps : Array Nat := #[]
    let mut gaveUp := 0
    for (u, i) in units.toList.zipIdx do
      modify fun s => { s with unit := i, writes := {}, reads := {}, world := false, unk := false, why := "", whyUnk := "", callLabel := "", fuel := budget, broke := false, thrown := #[], guarded := 0, cur := { path := UInt64.ofNat (i + 1) } }
      execItem { path := UInt64.ofNat (i + 1) } u
      if (← get).broke then
        gaveUp := gaveUp + 1
        modify fun s => { s with broke := false }
        giveUp "budget" (.ofModuleItem u)
      let s ← get
      out := out.push (s.world, s.unk, s.why, s.whyUnk, s.writes.toArray, s.reads.toArray)
      steps := steps.push (budget - s.fuel)
    return (out, gaveUp, steps)
  let ((raw, gaveUp, steps), s) := act.run {}
  let par := parentsOf s
  Id.run do
    let mut memo : Std.HashMap Nat (Array String) := {}
    let mut units : Array UnitEff := #[]
    for (w, u, why, whyUnk, ws, rs) in raw do
      let mut names : Array String := #[]
      for o in ws do
        match memo[o]? with
        | some ns => names := names ++ ns
        | none =>
          let ns := namesReaching s par [o]
          memo := memo.insert o ns
          names := names ++ ns
      units := units.push { world := w, unk := u, why, whyUnk, writes := dedupeArr names, reads := rs }
    let escapedObjs := (List.range s.objs.size).filter fun o => s.objs[o]!.escaped
    let describe (o : Nat) : String :=
      let ob := s.objs[o]!
      let k := match ob.kind with
        | .world => "world" | .cell => "cell" | .plain => "plain" | .array => "array" | .coll => "coll"
        | .func .. => "func" | .klass .. => "class" | .bound .. => "bound" | .builtin p => "builtin " ++ p
      s!"#{o} {k}{match ob.name with | some n => " " ++ n | none => ""} any={ob.any.size} props={ob.props.size} keys={(ob.props.toList.take 6).map (·.1)} sizes={(ob.props.toList.take 6).map (·.2.size)}"
    return { units, escaped := namesReaching s par escapedObjs, used := s.usedVendor.toArray, unknown := s.unknown,
             gaveUp, objects := s.objs.size, escapedObjs := (escapedObjs.map describe).toArray, steps,
             dbg := s.dbg, patches := s.patches,
             biggest := ((List.range s.objs.size).toArray.map fun o =>
               let ob := s.objs[o]!
               (ob.any.size + ob.props.fold (fun n _ v => n + v.size) 0, describe o)).qsort (fun a b => a.1 > b.1) |>.extract 0 6 }

def declaredNames (tops : Array Top) : Std.HashSet String :=
  tops.foldl (fun names t => t.defs.foldl (·.insert ·) names) {}

/-- Only assignments to module bindings constrain which module may contain the statement. -/
def assignedNames (t : Top) (declared : Std.HashSet String) : List String :=
  (dedupeArr ((t.assignedEager ++ t.assignedLazy).filter declared.contains)).toList

/-- [LexicalBinding evaluation](https://tc39.es/ecma262/#sec-let-and-const-declarations-runtime-semantics-evaluation)
of a single module `const x = 3`: evaluating a primitive literal and
initializing the already-created binding do not consult any prototype,
convert an operand or invoke code. No patterns, regex literals or exported
or captured bindings here. Direct eval is outside the model. Readers
still depend on the definition through the ordinary footprint edges. -/
private def independentLiteral (hidden : Std.HashSet String) : ModuleItem → Bool
  | .statement (.declaration (.variable d)) =>
    match d.kind, d.declarations.toList with
    | .const, [{ id := .identifier id, init := some (.literal l), .. }] =>
      !hidden.contains id.name && l.regex.isNone && !l.key.any (·.startsWith "r:")
    | _, _ => false
  | _ => false

/-- [RegExpBuiltinExec](https://tc39.es/ecma262/#sec-regexpbuiltinexec)
can update Node's realm-local legacy RegExp statics on a successful match
(https://tc39.es/proposal-regexp-legacy-features/). On this host a whole
object read or a read of any capture/context alias may observe that change.
Keep every potential writer, including failed attempts, in source order
with observers; no prediction of the match, or change to receiver lookup,
argument conversion, custom exec, replacement callbacks or throw handling.
The guard is over the whole input, including reads *before* the first match. -/
def legacyMatchRead (e : UnitEff) : Bool :=
  e.reads.any fun name =>
    name.startsWith "%RegExp.$" ||
      ["%RegExp.*", "%RegExp.input", "%RegExp.lastMatch", "%RegExp.lastParen",
        "%RegExp.leftContext", "%RegExp.rightContext"].contains name

def legacyMatchAccess (observed : Bool) (e : UnitEff) : Bool :=
  legacyMatchRead e || (e.reads.contains matchAttempt && observed)

/-- Once the interpreter has recorded the two accesses, their relative
position in the input cannot hide the dependency. -/
theorem legacyMatch_pair {units : Array UnitEff} {reader writer : UnitEff}
    (present : reader ∈ units) (reads : legacyMatchRead reader = true)
    (writes : writer.reads.contains matchAttempt = true) :
    legacyMatchAccess (units.any legacyMatchRead) reader = true ∧
      legacyMatchAccess (units.any legacyMatchRead) writer = true := by
  have observed : units.any legacyMatchRead = true := by
    cases h : units.any legacyMatchRead with
    | true => rfl
    | false =>
      obtain ⟨i, hi, rfl⟩ := Array.mem_iff_getElem.mp present
      have miss := (Array.any_eq_false.mp h) i hi
      simp [reads] at miss
  unfold legacyMatchAccess
  rw [reads, writes, observed]
  simp

/-- What the checker needs from each statement. Reads are the names it mentions (`Lower`) and the names the run read
through functions it called (`deps`); a unit that touches the world also counts what its own closures mention. Writes
come from the run, and a unit that runs code the analysis cannot see writes every name that can reach an object the
world holds, which also orders it against every reader of one.

`exported` are the names other modules can observe while this one evaluates (a cycle): they start out held by the
world. -/
def footprints (units : Array ModuleItem) (imports : Std.HashMap String (String × String)) (prem : Premises)
    (exported : Array String := #[]) : Array Footprint × Result :=
  let tops := units.map analyzeTop
  let r := analyze units imports prem exported
  let wide := r.patches.any (!·.tracked)
  let tracked := r.patches.filter (·.tracked)
  let named : Std.HashSet String := tracked.foldl (fun s p => s.insert ("%" ++ p.path ++ "." ++ p.key.getD "*")) {}
  let any : Std.HashSet String := tracked.foldl (fun s p => s.insert ("%" ++ p.path ++ ".*")) {}
  let declared := declaredNames tops
  -- what an import stands for is held by the world: unknown code may have changed it
  let importNames := imports.toArray.map (·.1)
  let hidden := if wide then
      tops.foldl (fun names t => t.rawLazy.foldl (·.insert ·) names)
        (Std.HashSet.ofList exported.toList)
    else {}
  let matchObserved := r.units.any legacyMatchRead
  let fps := (units.zip (tops.zip r.units)).map fun (unit, t, e) =>
    -- P1 does not hold when the bundle changes an intrinsic: a unit that reads what it changed may read either value
    let patched := !t.hoisted && ((wide && !independentLiteral hidden unit) ||
      e.reads.any fun rd => rd.startsWith "%" && (named.contains rd || any.contains rd))
    let world := e.world || patched || legacyMatchAccess matchObserved e
    -- the member it read may now be a function of the program, which the analysis did not run here: any code may have run
    let unk := e.unk || patched
    let eager := if world then (dedupeArr (t.rawEager ++ t.rawLazy)).toList else (dedupeArr t.rawEager).toList
    let seeds : Std.HashSet String := Std.HashSet.ofList eager
    { defs := t.defs, eager, lazy := (dedupeArr t.rawLazy).toList,
      deps := (dedupeArr e.reads).toList.filter (fun n => !n.startsWith "%" && !seeds.contains n),
      hoisted := t.hoisted, effect := world,
      writes := (dedupeArr (if unk then e.writes ++ r.escaped ++ importNames else e.writes)).toList,
      assigns := assignedNames t declared,
      fallback := (dedupeArr t.fallback).toList, rawEager := (dedupeArr t.rawEager).toList,
      rawLazy := (dedupeArr t.rawLazy).toList }
  (fps, r)

/-- `{"vendor": {"from#imported": "family"}, "members": {"family": ["m", …]}, "noWorldHooks": true}`. Every key is
optional (omitting one assumes nothing); an unknown key or a value of the wrong shape is an error. -/
def Premises.ofJson (j : Json) : Except String Premises := do
  let .obj kvs := j | throw "premises: expected a JSON object"
  let mut p : Premises := {}
  for (k, v) in (kvs.foldl (fun acc k v => (k, v) :: acc) []).reverse do
    match k with
    | "vendor" =>
      let .obj entries := v | throw "premises.vendor: expected an object of `from#imported` -> family"
      for (e, f) in (entries.foldl (fun acc k v => (k, v) :: acc) []).reverse do
        let .str fam := f | throw s!"premises.vendor.{e}: expected a family name"
        p := { p with vendor := p.vendor.insert e fam }
    | "members" =>
      let .obj fams := v | throw "premises.members: expected an object of family -> [member, …]"
      for (fam, ms) in (fams.foldl (fun acc k v => (k, v) :: acc) []).reverse do
        let .arr xs := ms | throw s!"premises.members.{fam}: expected an array of member names"
        let mut names : Std.HashSet String := {}
        for x in xs do
          let .str m := x | throw s!"premises.members.{fam}: expected member names"
          names := names.insert m
        p := { p with members := p.members.insert fam names }
    | "noWorldHooks" =>
      let .bool b := v | throw "premises.noWorldHooks: expected a boolean"
      p := { p with noWorldHooks := b }
    | _ => throw s!"premises: unknown key `{k}`"
  return p

/-- The premises file named by `--premises`, or no premises at all. -/
def loadPremises (path? : Option String) : IO Premises := do
  let some path := path? | return {}
  IO.ofExcept (Premises.ofJson (← IO.ofExcept (Json.parse (← IO.FS.readFile path))))

/-- Map each imported local binding to its source module and exported name. -/
def importsOf (asts : Array ModuleItem) : Std.HashMap String (String × String) :=
  asts.foldl (fun acc item =>
    match item with
    | .import_ d =>
      d.specifiers.foldl (fun acc sp =>
        let (imported, l) := match sp with
          | .default l => ("default", l)
          | .namespace l => ("*", l)
          | .named imported l => (specName imported, l)
        acc.insert l.name (specName (.string d.source), imported)) acc
    | _ => acc) {}

/-- An import has a source ordinal, but no executable statement. -/
def footprintUnits (asts : Array ModuleItem) : Array ModuleItem :=
  asts.map fun
    | .import_ _ => .statement .empty
    | item => item

/-- What a verdict rests on, one line each: the premises of this analysis and what it did not understand. -/
def premiseLines (prem : Premises) (r : Result) : List String :=
  ["  analysis premises (assumed, not checked):",
   "    P1 nothing the analysis cannot see patches the intrinsics (`Object`, `Array`, `Map`, `Promise`, …)",
   s!"    P3 the world defines no accessors or conversion hooks on program objects: {prem.noWorldHooks}",
   "    P4 evaluation completes (no exception that the language raises itself in pure code, no hang)",
   "    P5 no other chunk runs during evaluation except through callbacks this chunk gave the world",
   s!"    vendor: {r.used.size} imports assumed to only allocate{if r.used.isEmpty then "" else ": " ++ ", ".intercalate r.used.toList}"]
  ++ (if r.patches.isEmpty then [] else
        [s!"  P1 does not hold: the bundle changes an intrinsic ({", ".intercalate (r.patches.toList.take 4 |>.map fun p => s!"unit {p.unit}: {p.what}")}); " ++ (if r.patches.any (!·.tracked) then "all units except hoisted functions and independent literal constants count as touching the world" else "the units that read what it changes count as touching the world")])
  ++ (if r.unknown.isEmpty then [] else
        [s!"  node types the analysis did not understand (each made its unit touch the world): {", ".intercalate (dedupeArr r.unknown).toList}"])
  ++ [s!"  {r.objects} abstract objects; {r.gaveUp} units out of budget"]

end Effects

end
