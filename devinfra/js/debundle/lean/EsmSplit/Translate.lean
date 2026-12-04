import EsmSplit.Cli
import EsmSplit.Correct
import EsmSplit.ESTree.Decode
import EsmSplit.Effects
import EsmSplit.TranslateInput
import Lean.Data.Json
import Std.Data.HashMap
import Std.Data.HashSet

/-!
# Is this output tree the bundle, renamed and reshuffled?

    translate <bundle.json> <output.json> <cert.json> [--table <file>]

`bundle.json` and `output.json` come from `translation/frontend.mjs`: the bundle's ESTree Program and
one Program per output module, with identifier scope annotations (`k`: local, module scope, import from outside
the tree, global). Lean derives the units and the module linkage from these Programs.
`cert.json` pairs every output unit with a bundle unit. It is untrusted: a wrong pairing is rejected here.

Checked:

1. The pairing is a bijection between bundle units and output units.
2. Paired units are equal up to renaming. Same shape, same literals and property names. Locals correspond by a
   bijection, globals are equal, module-scope names pair up. An import from outside the tree may stand for a
   member chain of another import (`ut(…)` against `Mobx.runInAction(…)`).
3. Links: the name a bundle declaration pairs with is the name the output module declares; every reference to a
   module-scope name resolves, through the output's imports and exports, to the declaration of the bundle name
   it pairs with.
4. The output entry exports every name the bundle exports, each meaning the same declaration. Extra exports are
   counted, not rejected.
5. The plan the output describes, written in the bundle's own names, passes `Sound`: unique definitions, linkable,
   hygienic, every unit once, conflicting units keep their order. A failure of the last is an *obligation* list.
6. ES imports are read-only: a unit assigns only names that its own module declares (`AssignsHome`, part of `Sound`).
7. Refused, because moving or renaming the unit changes what it does: `import.meta` (its value is the module's own;
   only `new URL("/absolute", import.meta.url)` is accepted, and listed as a premise), a direct `eval` (it reads
   module-scope names by their spelling) and a top-level `await` (module evaluation stops being a plain sequence).

Not checked here, and printed as premises: that an outside import and the member chain it was swapped for are the
same value, that a dynamic import's new path names the same chunk, and that `new Worker("/p")` and
`new Worker(new URL("/p", import.meta.url))` start the same worker (an absolute path on the same origin).
`new URL("/absolute", import.meta.url)` is accepted as it stands and listed as a premise: it resolves against the origin
only, and every module of the tree is assumed to be served from the bundle's origin.
These four are the only things the checker accepts besides renaming.
-/

open Lean EsmSplit ESTree

namespace Translate

def fld (j : Json) (k : String) : Json :=
  j.getObjValD k

def str (j : Json) : String :=
  (j.getStr?).toOption.getD ""

def arr (j : Json) : Array Json :=
  (j.getArr?).toOption.getD #[]

def nat (j : Json) : Nat :=
  (j.getNat?).toOption.getD 0

/-- What the lockstep comparison collects while it runs. -/
structure Ctx where
  /-- the output module being compared -/
  cur : Nat := 0
  loc : Std.HashMap Nat Nat := {}
  locRev : Std.HashMap Nat Nat := {}
  /-- (module, bundle name, output name, is a declaration) -/
  tops : Array (Nat × String × String × Bool) := #[]
  /-- (module, bundle import, output root name, members) -/
  vends : Array (Nat × String × String × Array String) := #[]
  /-- (module, path in the bundle, path in the output) of dynamic imports -/
  dyns : Array (Nat × String × String) := #[]
  /-- paths of `new Worker("/p")` rewritten to `new Worker(new URL("/p", import.meta.url))` -/
  workers : Array String := #[]
  /-- paths of `new URL("/p", import.meta.url)` that stand unchanged -/
  metaUrls : Array String := #[]
  /-- how many functions enclose the node being compared -/
  depth : Nat := 0

abbrev M :=
  ExceptT String (StateM Ctx)

/-- The outside import at the root of a chain of plain member accesses, and the members. -/
partial def chainRoot : Expr → Option (String × Array String)
  | .member { object, property := .identifier p, optional := false } =>
    if p.binding.isSome then none
    else
      match object with
      | .identifier o => if o.binding == some .imported then some (o.name, #[p.name]) else none
      | .member _ => (chainRoot object).map fun (r, ms) => (r, ms.push p.name)
      | _ => none
  | _ => none

def lastSegment (s : String) : String :=
  (s.splitOn "/").getLast!

/-- The path `spec` names from a module at `path`, relative to the same root; `..` may leave the root. -/
def normalizeFrom (path spec : String) : String :=
  let segments := (path.splitOn "/").dropLast ++ spec.splitOn "/"
  let stack :=
    segments.foldl
      (fun (acc : List String) seg =>
        if seg == "." || seg == "" then acc
        else
          if seg == ".." then
            (match acc with
            | [] => [".."]
            | ".." :: _ => ".." :: acc
            | _ :: rest => rest)
          else seg :: acc)
      []
  "/".intercalate stack.reverse

def isGlobal (e : Expr) (name : String) : Bool :=
  match e with
  | .identifier id => id.binding == some .global && id.name == name
  | _ => false

/-- The `lit` key of a literal argument. -/
def literalKey : Element → Option String
  | .expr (.literal l) => l.key
  | _ => none

/-- `new URL(lit, import.meta.url)` -/
def isUrlOfMetaUrl (e : Expr) (lit : String) : Bool :=
  match e with
  | .new callee #[first, .expr (.member { object := .metaProperty .., property := .identifier p, .. })] =>
    isGlobal callee "URL" && literalKey first == some lit && p.name == "url"
  | _ => false

/-- The node type an identifier has to the comparison: an identifier without a scope annotation is a name. -/
def identifierType (id : Identifier) : String :=
  if id.binding.isSome then "Identifier" else "Name"

def resolutionLetter : Resolution → String
  | .module => "T"
  | .nested => "L"
  | .global => "G"
  | .imported => "V"

def same {α : Type} [BEq α] [ToString α] (what : String) (a b : α) : M Unit := do
  unless a == b do
    throw s!"{what}: {a} against {b}"

def lists {α : Type} (xs ys : Array α) (f : α → α → M Unit) : M Unit := do
  unless xs.size == ys.size do
    throw s!"lists of {xs.size} and {ys.size} elements"
  for (x, y) in xs.zip ys do
    f x y

def unifyOpt {α : Type} (what : String) (a b : Option α) (f : α → α → M Unit) : M Unit := do
  match a, b with
  | none, none => pure ()
  | some x, some y => f x y
  | some _, none => throw s!"{what} against null"
  | none, some _ => throw s!"null against {what}"

def unifyIdent (a b : Identifier) : M Unit := do
  match a.binding, b.binding with
  | none, none => same "name" a.name b.name
  | some ka, some kb =>
    let na := a.name
    let nb := b.name
    unless ka == kb do
      throw s!"`{na}` is {resolutionLetter ka} but `{nb}` is {resolutionLetter kb}"
    unless a.declares == b.declares do
      throw s!"`{na}` and `{nb}` differ in being a declaration"
    match ka with
    | .global =>
      unless na == nb do
        throw s!"globals `{na}` and `{nb}`"
    | .nested =>
      let (some ia, some ib) := (a.binder, b.binder) | throw s!"local `{na}` / `{nb}` has no binder"
      let c ← get
      match c.loc[ia]?, c.locRev[ib]? with
      | some x, some y =>
        unless x == ib && y == ia do
          throw s!"local `{na}` / `{nb}` bound differently"
      | none, none =>
        set
            { c with
              loc := c.loc.insert ia ib, locRev := c.locRev.insert ib ia }
      | _, _ =>
        throw s!"local `{na}` / `{nb}` bound differently"
    | .module =>
      modify fun c => { c with tops := c.tops.push (c.cur, na, nb, a.declares) }
    | .imported =>
      modify fun c => { c with vends := c.vends.push (c.cur, na, nb, #[]) }
  | _, _ => throw s!"{identifierType a} against {identifierType b}"

def unifyLiteral (a b : Literal) : M Unit :=
  same "lit" (a.key.getD "null") (b.key.getD "null")

def unifyTemplateElement (a b : TemplateElement) : M Unit := do
  same "cooked" a.cooked b.cooked
  same "raw" a.raw b.raw
  same "tail" a.tail b.tail

def unifyExportName (a b : ModuleExportName) : M Unit := do
  match a, b with
  | .identifier x, .identifier y => unifyIdent x y
  | .string x, .string y => unifyLiteral x y
  | .identifier x, .string _ => throw s!"{identifierType x} against Literal"
  | .string _, .identifier y => throw s!"Literal against {identifierType y}"

/-- Inside a function a top-level `await` is not top level. -/
def inFunction (body : M Unit) : M Unit := do
  modify fun c => { c with depth := c.depth + 1 }
  body
  modify fun c => { c with depth := c.depth - 1 }

mutual
/-- `a` (bundle) and `b` (output) are equal up to renaming; the renamings are recorded in the state. Fields are compared
in the order of their ESTree names. -/
partial def unifyExpr (a b : Expr) : M Unit := do
  let ta := (Node.ofExpr a).type
  let tb := (Node.ofExpr b).type
  match a, b with
  | .identifier ia, .member _ =>
    unless ia.binding.isSome do
      throw s!"Name against MemberExpression"
    match chainRoot b with
    | some (root, ms) =>
      unless ia.binding == some .imported do
        throw s!"`{ia.name}` is not an import, the output has a member chain"
      modify fun c => { c with vends := c.vends.push (c.cur, ia.name, root, ms) }
    | none =>
      throw s!"identifier `{ia.name}` against a member expression"
  | .identifier x, .identifier y => unifyIdent x y
  | .literal x, .literal y => unifyLiteral x y
  | .this_, .this_ | .super, .super => pure ()
  | .array xs, .array ys => lists xs ys fun x y => unifyOpt "element" x y unifyElement
  | .object xs, .object ys => lists xs ys unifyObjectMember
  | .function_ f, .function_ g | .arrow f, .arrow g => unifyFunction f g
  | .class_ c, .class_ d => unifyClass c d
  | .template t, .template u => unifyTemplate t u
  | .taggedTemplate tag quasi, .taggedTemplate tag' quasi' =>
    unifyTemplate quasi quasi'
    unifyExpr tag tag'
  | .member m, .member n => unifyMember m n
  | .call callee args optional, .call callee' args' optional' =>
    if isGlobal callee "eval" then
      throw "a direct `eval` reads module-scope names by their spelling"
    lists args args' unifyElement
    unifyExpr callee callee'
    same "optional" optional optional'
  | .new callee args, .new callee' args' =>
    let lit := (args[0]?.bind literalKey).getD ""
    if isGlobal callee "URL" && args.size == 2 && isUrlOfMetaUrl a lit && lit.startsWith "s:/" &&
        isUrlOfMetaUrl b lit then
      modify fun c => { c with metaUrls := c.metaUrls.push lit }
    else if isGlobal callee "Worker" && isGlobal callee' "Worker" then
      let first := args[0]? >>= fun
        | .expr (.literal l) => l.key
        | _ => none
      let target := args'[0]? >>= fun
        | .expr e => some e
        | .spread _ => none
      match first, target with
      | some lit, some target =>
        if args.size == args'.size && lit.startsWith "s:/" && isUrlOfMetaUrl target lit then
          modify fun c => { c with workers := c.workers.push (lit.drop 2).toString }
          for (x, y) in (args.zip args').extract 1 args.size do
            unifyElement x y
        else
          lists args args' unifyElement
          unifyExpr callee callee'
      | _, _ =>
        lists args args' unifyElement
        unifyExpr callee callee'
    else
      lists args args' unifyElement
      unifyExpr callee callee'
  | .unary op x, .unary op' y =>
    unifyExpr x y
    same "operator" op.toString op'.toString
  | .update op p x, .update op' p' y =>
    unifyExpr x y
    same "operator" (op == .increment) (op' == .increment)
    same "prefix" p p'
  | .binary op l r, .binary op' l' r' | .logical op l r, .logical op' l' r' =>
    unifyExpr l l'
    same "operator" op.toString op'.toString
    unifyExpr r r'
  | .privateIn name r, .privateIn name' r' =>
    same "private name" name name'
    unifyExpr r r'
  | .assign op l r, .assign op' l' r' =>
    unifyPattern l l'
    same "operator" op.toString op'.toString
    unifyExpr r r'
  | .conditional t c a, .conditional t' c' a' =>
    unifyExpr a a'
    unifyExpr c c'
    unifyExpr t t'
  | .sequence xs, .sequence ys => lists xs ys unifyExpr
  | .yield x d, .yield y d' =>
    unifyOpt "argument" x y unifyExpr
    same "delegate" d d'
  | .await x, .await y =>
    if (← get).depth == 0 then
      throw "top-level `await` is not modeled: module evaluation is no longer a plain sequence"
    unifyExpr x y
  | .chain x, .chain y => unifyExpr x y
  | .importCall source options, .importCall source' options' =>
    match source, source' with
    | .literal sa, .literal sb =>
      let la := sa.key.getD ""
      let lb := sb.key.getD ""
      unless la.startsWith "s:" && lb.startsWith "s:" do
        throw "dynamic import of something that is not a string"
      unless lastSegment la == lastSegment lb do
        throw s!"dynamic imports of different files: {la} against {lb}"
      modify fun c => { c with dyns := c.dyns.push (c.cur, (la.drop 2).toString, (lb.drop 2).toString) }
      unifyOpt "options" options options' unifyExpr
    | _, _ =>
      unifyOpt "options" options options' unifyExpr
      unifyExpr source source'
  | .metaProperty m p, .metaProperty m' p' =>
    if m.name == "import" then
      throw "`import.meta` is module-relative: a unit that uses it changes meaning when it moves"
    unifyIdent m m'
    unifyIdent p p'
  | .unknown t _ ids, .unknown t' _ ids' =>
    same "type" t t'
    lists ids ids' unifyIdent
  | _, _ => throw s!"{ta} against {tb}"
partial def unifyElement (a b : Element) : M Unit := do
  match a, b with
  | .expr x, .expr y => unifyExpr x y
  | .spread x, .spread y => unifyExpr x y
  | .spread _, .expr y => throw s!"SpreadElement against {(Node.ofExpr y).type}"
  | .expr x, .spread _ => throw s!"{(Node.ofExpr x).type} against SpreadElement"
partial def unifyMember (a b : MemberExpression) : M Unit := do
  let computed := fun (m : MemberExpression) => m.property matches .computed _
  same "computed" (computed a) (computed b)
  unifyExpr a.object b.object
  same "optional" a.optional b.optional
  match a.property, b.property with
  | .identifier x, .identifier y => unifyIdent x y
  | .privateName x, .privateName y => same "private name" x y
  | .computed x, .computed y => unifyExpr x y
  | _, _ => throw "member name against private name"
partial def unifyKey (a b : PropertyKey) : M Unit := do
  let computed := fun (k : PropertyKey) => k matches .computed _
  same "computed" (computed a) (computed b)
  match a, b with
  | .identifier x, .identifier y => unifyIdent x y
  | .literal x, .literal y => unifyLiteral x y
  | .privateName x, .privateName y => same "private name" x y
  | .computed x, .computed y => unifyExpr x y
  | _, _ => throw "property names of different kinds"
partial def unifyObjectMember (a b : ObjectMember) : M Unit := do
  match a, b with
  | .property p, .property q =>
    unifyKey p.key q.key
    same "kind" (reprStr p.kind) (reprStr q.kind)
    same "method" p.method q.method
    unifyExpr p.value q.value
  | .spread x, .spread y => unifyExpr x y
  | .property _, .spread _ => throw "Property against SpreadElement"
  | .spread _, .property _ => throw "SpreadElement against Property"
partial def unifyTemplate (a b : TemplateLiteral) : M Unit := do
  lists a.expressions b.expressions unifyExpr
  lists a.quasis b.quasis unifyTemplateElement
partial def unifyFunction (a b : Function) : M Unit := inFunction do
  same "async" a.async b.async
  match a.body, b.body with
  | .block x, .block y => lists x y unifyStmt
  | .expression x, .expression y => unifyExpr x y
  | _, _ => throw "BlockStatement against an expression body"
  same "generator" a.generator b.generator
  unifyOpt "id" a.id b.id unifyIdent
  lists a.params b.params unifyPattern
  same "opaqueCaptures" a.opaqueCaptures b.opaqueCaptures
partial def unifyClass (a b : Class) : M Unit := do
  lists a.body b.body unifyClassMember
  unifyOpt "id" a.id b.id unifyIdent
  unifyOpt "superClass" a.superClass b.superClass unifyExpr
partial def unifyClassMember (a b : ClassMember) : M Unit := do
  match a, b with
  | .method m, .method n =>
    unifyKey m.key n.key
    same "kind" (reprStr m.kind) (reprStr n.kind)
    same "static" m.static n.static
    unifyFunction m.value n.value
  | .property p, .property q =>
    unifyKey p.key q.key
    same "static" p.static q.static
    unifyOpt "value" p.value q.value unifyExpr
  | .staticBlock x, .staticBlock y => lists x y unifyStmt
  | _, _ => throw s!"{(Node.classMember a).type} against {(Node.classMember b).type}"
partial def unifyPattern (a b : Pattern) : M Unit := do
  match a, b with
  | .identifier x, .identifier y => unifyIdent x y
  | .identifier x, .member m => unifyExpr (.identifier x) (.member m)
  | .member m, .member n => unifyMember m n
  | .object xs, .object ys =>
    lists xs ys fun
      | .property k v _, .property k' v' _ => do
        unifyKey k k'
        unifyPattern v v'
      | .rest x, .rest y => unifyPattern x y
      | .property .., .rest _ => throw "Property against RestElement"
      | .rest _, .property .. => throw "RestElement against Property"
  | .array xs, .array ys => lists xs ys fun x y => unifyOpt "element" x y unifyPattern
  | .rest x, .rest y => unifyPattern x y
  | .assign l r, .assign l' r' =>
    unifyPattern l l'
    unifyExpr r r'
  | _, _ => throw s!"{(Node.ofPattern a).type} against {(Node.ofPattern b).type}"
partial def unifyVariable (a b : VariableDeclaration) : M Unit := do
  lists a.declarations b.declarations fun d e => do
    unifyPattern d.id e.id
    unifyOpt "init" d.init e.init unifyExpr
  same "kind" (reprStr a.kind) (reprStr b.kind)
partial def unifyDeclaration (a b : Declaration) : M Unit := do
  match a, b with
  | .variable d, .variable e => unifyVariable d e
  | .function_ f, .function_ g => unifyFunction f g
  | .class_ c, .class_ d => unifyClass c d
  | _, _ => throw s!"{(Node.ofDeclaration a).type} against {(Node.ofDeclaration b).type}"
partial def unifyForLeft (a b : ForLeft) : M Unit := do
  match a, b with
  | .variable d, .variable e => unifyVariable d e
  | .pattern p, .pattern q => unifyPattern p q
  | .variable _, .pattern p => throw s!"VariableDeclaration against {(Node.ofPattern p).type}"
  | .pattern p, .variable _ => throw s!"{(Node.ofPattern p).type} against VariableDeclaration"
partial def unifyStmt (a b : ESTree.Stmt) : M Unit := do
  let ta := (Node.stmt a).type
  let tb := (Node.stmt b).type
  match a, b with
  | .expression x d, .expression y d' =>
    same "directive" d d'
    unifyExpr x y
  | .block x, .block y => lists x y unifyStmt
  | .empty, .empty | .debugger, .debugger => pure ()
  | .declaration d, .declaration e => unifyDeclaration d e
  | .return_ x, .return_ y => unifyOpt "argument" x y unifyExpr
  | .labeled l x, .labeled l' y =>
    unifyStmt x y
    unifyIdent l l'
  | .break_ x, .break_ y | .continue_ x, .continue_ y => unifyOpt "label" x y unifyIdent
  | .if_ t c a, .if_ t' c' a' =>
    unifyOpt "alternate" a a' unifyStmt
    unifyStmt c c'
    unifyExpr t t'
  | .switch d cs, .switch d' cs' =>
    lists cs cs' fun c c' => do
      lists c.consequent c'.consequent unifyStmt
      unifyOpt "test" c.test c'.test unifyExpr
    unifyExpr d d'
  | .throw x, .throw y => unifyExpr x y
  | .try_ blk h f, .try_ blk' h' f' =>
    lists blk blk' unifyStmt
    unifyOpt "finalizer" f f' fun x y => lists x y unifyStmt
    unifyOpt "handler" h h' fun x y => do
      lists x.body y.body unifyStmt
      unifyOpt "param" x.param y.param unifyPattern
  | .while_ t x, .while_ t' y | .doWhile x t, .doWhile y t' =>
    unifyStmt x y
    unifyExpr t t'
  | .for_ i t u x, .for_ i' t' u' y =>
    unifyStmt x y
    unifyOpt "init" i i' fun
      | .variable d, .variable e => unifyVariable d e
      | .expr p, .expr q => unifyExpr p q
      | .variable _, .expr q => throw s!"VariableDeclaration against {(Node.ofExpr q).type}"
      | .expr p, .variable _ => throw s!"{(Node.ofExpr p).type} against VariableDeclaration"
    unifyOpt "test" t t' unifyExpr
    unifyOpt "update" u u' unifyExpr
  | .forIn l r x, .forIn l' r' y =>
    unifyStmt x y
    unifyForLeft l l'
    unifyExpr r r'
  | .forOf aw l r x, .forOf aw' l' r' y =>
    if aw && (← get).depth == 0 then
      throw "top-level `await` is not modeled: module evaluation is no longer a plain sequence"
    same "await" aw aw'
    unifyStmt x y
    unifyForLeft l l'
    unifyExpr r r'
  | .unknown t _ ids, .unknown t' _ ids' =>
    same "type" t t'
    lists ids ids' unifyIdent
  | _, _ => throw s!"{ta} against {tb}"
end

/-- What one output module says about its names. -/
structure ModInfo where
  path : String
  decls : Std.HashSet String := {}
  /-- local name -> (source, imported name) -/
  imports : Std.HashMap String (String × String) := {}
  /-- exported name -> local name -/
  exports : Std.HashMap String String := {}
  deriving Inhabited

/-- The declaration, as (module index, name in that module), that `y` means inside module `m`. -/
def resolveIn (mods : Array ModInfo) (index : Std.HashMap String Nat) (m : Nat) (y : String) :
    Except String (Nat × String) := do
  let mi := mods[m]!
  if mi.decls.contains y then
    return (m, y)
  match mi.imports[y]? with
  | none =>
    throw s!"{mi.path}: `{y}` is neither declared nor imported"
  | some (src, imported) =>
    if src.startsWith "ext:" then
      throw s!"{mi.path}: `{y}` is imported from outside the tree ({src})"
    match index[src]? with
    | none =>
      throw s!"{mi.path}: imports from {src}, which is not in the tree"
    | some s =>
      match mods[s]!.exports[imported]? with
      | none =>
        throw s!"{src} does not export `{imported}`, imported by {mi.path}"
      | some z =>
        if mods[s]!.decls.contains z then
          return (s, z)
        else
          throw s!"{src} exports `{imported}` as `{z}`, which it does not declare"

structure Result where
  plan : Plan
  names : Nat
  /-- bundle import (from, name) -> output (module, imported name, members) -/
  vendor : Array (String × String × String × String × Array String)
  dynamic : Array (String × String)
  workers : Array String
  metaUrls : Array String
  /-- exports of the output entry beyond the bundle's -/
  extraExports : Nat

private structure OutputModule extends TranslateInput.Module where
  path : String
  deriving Inhabited

private def resolveSource (paths : Std.HashSet String) (path spec : String) : String :=
  if !spec.startsWith "." then "ext:" ++ spec
  else
    let target := normalizeFrom path spec
    let target := if target.isEmpty then "." else target
    let target := if spec.endsWith "/" then target ++ "/" else target
    if paths.contains target then target else "ext:" ++ target

def translate (bundle : TranslateInput.Bundle) (outJ certJ : Json) : Except String Result := do
  let bUnits := bundle.units
  let moduleJson ← (fld outJ "modules").getArr?
  let mut mods : Array OutputModule := #[]
  let mut paths : Std.HashSet String := {}
  for mj in moduleJson do
    let path ← (fld mj "path").getStr?
    if paths.contains path then
      throw s!"output contains module `{path}` twice"
    paths := paths.insert path
    let data ←
      (ESTree.Decode.program (fld mj "program") >>= TranslateInput.readModule).mapError (s!"{path}: " ++ ·)
    mods := mods.push { toModule := data, path }
  mods :=
    mods.map fun m =>
      { m with
        imports := m.imports.map fun d => { d with source := resolveSource paths m.path d.source } }
  -- 1. the pairing
  let mut triples : Array (Nat × Nat × Nat) := #[]
  let mut pairOf : Array (Option (Nat × Nat)) := Array.replicate bUnits.size none
  let mut usedOut : Std.HashSet (Nat × Nat) := {}
  for p in arr (fld certJ "pairs") do
    let pa := arr p
    let m := nat pa[0]!
    let u := nat pa[1]!
    let i := nat pa[2]!
    unless i < bUnits.size do
      throw s!"certificate names bundle unit {i}, the bundle has {bUnits.size}"
    unless m < mods.size && u < mods[m]!.units.size do
      throw s!"certificate names output unit {m}/{u}, which does not exist"
    if pairOf[i]!.isSome then
      throw s!"bundle unit {i} is paired twice"
    if usedOut.contains (m, u) then
      throw s!"output unit {m}/{u} is paired twice"
    pairOf := pairOf.set! i (some (m, u))
    usedOut := usedOut.insert (m, u)
    triples := triples.push (m, u, i)
  for i in [0:bUnits.size] do
    if pairOf[i]!.isNone then
      throw s!"bundle unit {i} has no unit in the output"
  let outCount := mods.foldl (fun n m => n + m.units.size) 0
  unless outCount == bUnits.size do
    throw s!"the output has {outCount} units, the bundle {bUnits.size}"
  -- 2. equal up to renaming
  let step : M Unit := do
    for (m, u, i) in triples do
      modify fun c =>
          { c with
            cur := m, loc := {}, locRev := {} }
      let a := bUnits[i]!
      let b := mods[m]!.units[u]!
      try
        unifyStmt a b
      catch e =>
        throw s!"bundle unit {i} against {mods[m]!.path} unit {u}: {e}"
  let (r, ctx) := (step.run).run {}
  match r with
  | .error e =>
    throw e
  | .ok _ =>
    pure ()
  -- the output's symbol tables
  let mut infos : Array ModInfo := #[]
  let mut index : Std.HashMap String Nat := {}
  for mj in mods do
    let path := mj.path
    let mut mi : ModInfo := { path }
    for d in mj.imports do
      for (localName, imported) in d.specs do
        mi := { mi with imports := mi.imports.insert localName (d.source, imported) }
    for (exported, localName) in mj.exports do
      mi := { mi with exports := mi.exports.insert exported localName }
    index := index.insert path infos.size
    infos := infos.push mi
  -- 3. links. Declarations first: they say which output name each bundle name became.
  let mut entity : Std.HashMap String (Nat × String) := {}
  let mut nameOf : Std.HashMap (Nat × String) String := {}
  for (m, x, y, isDecl) in ctx.tops do
    if isDecl then
      match entity[x]? with
      | some e =>
        unless e == (m, y) do
          throw s!"`{x}` is declared as {infos[e.1]!.path}:{e.2} and as {infos[m]!.path}:{y}"
      | none =>
        match nameOf[(m, y)]? with
        | some x' =>
          unless x' == x do
            throw s!"{infos[m]!.path}:{y} stands for both `{x}` and `{x'}`"
        | none =>
          pure ()
        entity := entity.insert x (m, y)
        nameOf := nameOf.insert (m, y) x
        infos := infos.set! m { infos[m]! with decls := infos[m]!.decls.insert y }
  for (m, x, y, isDecl) in ctx.tops do
    unless isDecl do
      let some want := entity[x]? | throw s!"`{x}` is used but no bundle unit declares it"
      let got ← resolveIn infos index m y
      unless got == want do
        throw
            s!"{infos[m]!.path}: `{y}` means {infos[got.1]!.path}:{got.2}, but it stands for `{x}`, declared as {infos[want.1]!.path}:{want.2}"
  -- the imports from outside the tree: a function from bundle imports to output expressions
  let mut vendor : Std.HashMap (String × String) (String × String × Array String) := {}
  for (m, alias, root, ms) in ctx.vends do
    let some bi := bundle.imports[alias]? | throw s!"`{alias}` is not an import of the bundle"
    let some (src, imported) :=
      infos[m]!.imports[root]? | throw s!"{infos[m]!.path}: `{root}` is not an import"
    unless src.startsWith "ext:" do
      throw
          s!"{infos[m]!.path}: `{root}` stands for the import `{alias}` but comes from the tree ({src})"
    let want := (src, imported, ms)
    match vendor[bi]? with
    | some w =>
      unless w == want do
        throw s!"the import `{alias}` ({bi.1}#{bi.2}) stands for two different things in the output"
    | none =>
      vendor := vendor.insert bi want
  -- the output's paths are relative to each module, so compare where they lead
  let mut dyn : Std.HashMap String String := {}
  for (m, x, y) in ctx.dyns do
    let y := normalizeFrom infos[m]!.path y
    match dyn[x]? with
    | some y' =>
      unless y' == y do
        throw s!"dynamic import of {x} is rewritten to both {y'} and {y}"
    | none =>
      dyn := dyn.insert x y
  -- the entry's export list is the chunk's public surface: every name the bundle exports must be exported under the
  -- same name and mean the same declaration. Extra exports (aliases under new names) only widen the surface.
  let some entryIdx :=
    index[str
        (fld outJ "entry")]? | throw s!"the entry {str (fld outJ "entry")} is not in the output"
  for (ex, x) in bundle.exports do
    let some want :=
      entity[x]? | throw s!"the bundle exports `{ex}` = `{x}`, which no unit declares"
    let some z :=
      infos[entryIdx]!.exports[ex]? | throw s!"the output entry does not export `{ex}`, which the bundle exports"
    let got ← resolveIn infos index entryIdx z
    unless got == want do
      throw
          s!"the output entry exports `{ex}` as {infos[got.1]!.path}:{got.2}, but the bundle exports `{x}`, declared as {infos[want.1]!.path}:{want.2}"
  for (_, z) in infos[entryIdx]!.exports.toList do
    let _ ← resolveIn infos index entryIdx z
  let extraExports := infos[entryIdx]!.exports.size - bundle.exports.size
  -- 4. the plan, in the bundle's names
  let mut planMods : Array EsmSplit.Module := #[]
  for mi in [0:mods.size] do
    let mj := mods[mi]!
    let stmts :=
      (triples.filter fun (m, _, _) => m == mi).map (fun (_, u, i) => (u, i)) |>.qsort
          (fun a b => a.1 < b.1) |>.map
        (·.2)
    let mut imps : List (ModName × List EsmSplit.Name) := []
    for d in mj.imports do
      let src := d.source
      unless src.startsWith "ext:" do
        let mut names : List EsmSplit.Name := []
        for (_, imported) in d.specs do
          let some si :=
            index[src]? | throw s!"{infos[mi]!.path}: imports from {src}, which is not in the tree"
          let some z := infos[si]!.exports[imported]? | throw s!"{src} does not export `{imported}`"
          let some x := nameOf[(si, z)]? | throw s!"{src}:{z} stands for no bundle name"
          names := names ++ [x]
        imps := imps ++ [(src, names)]
    let mut exps : List (EsmSplit.Name × EsmSplit.Name) := []
    for (_, z) in mj.exports do
      -- the entry may re-export what it imports; that is checked against the bundle's exports above
      unless mi == entryIdx && !(infos[mi]!.decls.contains z) do
        let some x :=
          nameOf[(mi,
              z)]? | throw s!"{infos[mi]!.path} exports `{z}`, which stands for no bundle name"
        exps := exps ++ [(x, x)]
    planMods :=
      planMods.push
        { name := infos[mi]!.path, stmts := stmts.toList, imports := imps, exports := exps }
  return {
      plan := { entry := str (fld outJ "entry"), mods := planMods.toList }
      names := entity.size
      vendor := vendor.fold (fun acc k v => acc.push (k.1, k.2, v.1, v.2.1, v.2.2)) #[]
      dynamic := dyn.fold (fun acc k v => acc.push (k, v)) #[]
      workers := ctx.workers
      metaUrls := ctx.metaUrls
      extraExports := extraExports }

/-- The bundle as the checker sees it: one statement per unit, footprints from `Effects`. -/
def bundleOfFootprints (fps : Array Lower.Footprint) : Bundle :=
  fps.toList.map fun f =>
    { src := "", defs := f.defs, writes := f.writes, assigns := f.assigns, deps := f.deps,
      eager := f.eager, lazy := f.lazy, hoisted := f.hoisted, effect := f.effect }

/-- `translate <bundle.json> <output.json> <cert.json> [--table <file>] [--premises <file>] [--obligations <file>]` -/
def main (args : List String) : IO UInt32 := do
  let (table?, args) := EsmSplit.takeFlag "--table" args
  let (premPath?, args) := EsmSplit.takeFlag "--premises" args
  let (obligationsPath?, args) := EsmSplit.takeFlag "--obligations" args
  let [bundlePath, outPath, certPath] := args |
    IO.eprintln
        "usage: translate <bundle.json> <output.json> <cert.json> [--table <file>] [--premises <file>] [--obligations <file>]";
    return 2
  let prem ← Effects.loadPremises premPath?
  let t0 ← IO.monoMsNow
  let read (p : String) : IO Json := do
    IO.ofExcept (Json.parse (← IO.FS.readFile p))
  let bundleJ ← read bundlePath
  let outJ ← read outPath
  let certJ ← read certPath
  IO.println s!"  [time] read + parse JSON: {(← IO.monoMsNow) - t0} ms"
  let t1 ← IO.monoMsNow
  let r ←
    IO.lazyPure fun _ => do
        let bundle ← bundleJ.getObjVal? "program" >>= ESTree.Decode.program >>= TranslateInput.bundle
        let res ← translate bundle outJ certJ
        return (bundle, res)
  match r with
  | .error e =>
    IO.println s!"TRANSLATION REJECT: {e}";
    return 1
  | .ok (bundle, res) =>
    IO.println s!"  [time] pairing, equality, links: {(← IO.monoMsNow) - t1} ms"
    let units := bundle.units
    IO.println
        s!"TRANSLATION OK: {units.size} units, {res.plan.mods.length} modules, {res.names} module-scope names linked"
    IO.println
        s!"  premises: {res.vendor.size} outside imports stand for member chains or other imports; {res.dynamic.size} dynamic-import paths moved; {res.workers.size} worker paths made relative to import.meta.url; {res.metaUrls.size} absolute URLs against import.meta.url left as they are; {res.extraExports} extra exported aliases"
    if let some t := table? then
      let rows :=
        res.vendor.map fun (bf, bi, os, oi, ms) =>
          Json.mkObj
            [("bundle", s!"{bf}#{bi}"), ("output", s!"{os}#{oi}{ms.foldl (· ++ "." ++ ·) ""}")]
      IO.FS.writeFile t
          (Json.mkObj
              [("vendor", Json.arr rows),
                ("dynamic",
                  Json.arr (res.dynamic.map fun (a, b) => Json.mkObj [("from", a), ("to", b)])),
                ("workers", Json.arr (res.workers.map Json.str)),
                ("urls", Json.arr (res.metaUrls.map Json.str)),
                ("extraExports", Json.num res.extraExports)]).pretty
      IO.println s!"  wrote the premise table to {t}"
    let t2 ← IO.monoMsNow
    let exported := bundle.exports.map (·.2)
    let (fps, analysis) ←
      IO.lazyPure fun _ => Effects.footprints (units.map .statement) bundle.imports prem exported
    for line in Effects.premiseLines prem analysis do
      IO.println line
    let B := bundleOfFootprints fps
    IO.println
        s!"  [time] footprints: {(← IO.monoMsNow) - t2} ms; {(B.filter (·.effect)).length} of {B.length} units touch the world"
    let P := res.plan
    let order ← IO.lazyPure fun _ => P.evalOrder
    IO.println s!"  modules evaluated from the entry: {order.length} of {P.mods.length}"
    let layout ← checkLayout B P none true
    let ordered ← timedCheck "OrderOk" fun _ => decide (OrderOk B P)
    if layout && ordered then
      IO.println "PLAN SOUND";
      return 0
    if !layout then
      IO.println "PLAN NOT SOUND: a structural check failed";
      return 1
    let (n, sample, every) ← IO.lazyPure fun _ => conflictInversions B P obligationsPath?.isSome
    IO.println
        s!"OBLIGATIONS: {n} pairs of conflicting units run in the opposite order from the bundle"
    for (a, b) in sample do
      IO.println s!"    unit {b} came first in the bundle; the output runs unit {a} before it"
    if let some path := obligationsPath? then
      let h ← IO.FS.Handle.mk path .write
      for (a, b, r) in every do
        h.putStrLn s!"[{a},{b},{r}]"
      h.flush
      let by_ :=
        [(1, "both touch the world"), (2, "the later binds a name the earlier reads"),
              (4, "the earlier binds a name the later reads"), (8, "both bind a name")].map
          fun (bit, what) => s!"{(every.filter fun (_, _, r) => r / bit % 2 == 1).size} {what}"
      IO.println s!"  by reason (a pair can have several): {", ".intercalate by_}"
      IO.println
          s!"  wrote every pair to {path} as [runs first in the output, runs first in the bundle, reasons]"
    return 4

end Translate
