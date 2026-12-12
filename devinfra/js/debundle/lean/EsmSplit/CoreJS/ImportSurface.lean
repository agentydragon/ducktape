module

public import EsmSplit.CoreJS.ModuleInput
public import EsmSplit.ESTree.OutputCheck

public section

namespace CoreJS.ImportSurface

open ESTree

/-- Literal text preceding one parsed relative import request, its native token,
and the file to which this module resolves it. -/
structure Token where
  preceding : String
  raw : String
  request : String
  target : String

structure Callable where
  tokens : List Token
  trailing : String

abbrev Form := List (String × String) × String

def Callable.form (c : Callable) : Form :=
  (c.tokens.map (fun t => (t.preceding, t.target)), c.trailing)

/-- A shared presentation chooses a spelling for this callable's nth import
of the given target. Every other code unit of reflected source is literal. -/
def render (spelling : Nat → String → String) (form : Form) : String :=
  form.1.zipIdx.foldl (fun acc ((preceding, target), i) => acc ++ preceding ++ spelling i target) "" ++ form.2

def Callable.nativeText (c : Callable) : String :=
  c.tokens.foldl (fun acc t => acc ++ t.preceding ++ t.raw) "" ++ c.trailing

private structure Located where
  span : Span
  raw : String
  request : String
  target : String

/-- Only the actual argument token of a literal import without options can
supply a slot. A string elsewhere is ordinary source, even if it names a file. -/
private partial def imports (path : String) (node : Node) (acc : Array Located) :
    Except String (Array Located) := do
  if let .expr (.importCall (.literal l) none) := node then
    if let .ok request := ESTreeName.stringLiteral l then
      if let .dynamicImport target := (ModuleInput.Location.mk path false).importInstruction request then
        let some span := l.span | throw "missing dynamic import argument range"
        let some raw := l.raw | throw "missing dynamic import argument token"
        return acc.push ⟨span, raw, request, target⟩
  node.children.foldlM (fun a n => imports path n a) acc

private def fromNode (source : OutputCheck.Original) (path : String) (node : Node) (span : Span) :
    Except String Callable := do
  unless span.start < span.stop do throw "empty callable source range"
  let mut tokens := #[]
  let mut pos := span.start
  for use in (← imports path node #[]).qsort (fun a b => a.span.start < b.span.start) do
    unless pos ≤ use.span.start && use.span.start < use.span.stop && use.span.stop ≤ span.stop do
      throw "dynamic import argument overlaps or leaves its callable"
    unless (← source.slice use.span.start use.span.stop) == use.raw do
      throw "dynamic import range does not cover exactly its parsed token"
    tokens := tokens.push ⟨← source.slice pos use.span.start, use.raw, use.request, use.target⟩
    pos := use.span.stop
  let c : Callable := ⟨tokens.toList, ← source.slice pos span.stop⟩
  unless c.nativeText == (← source.slice span.start span.stop) do throw "callable text does not round trip"
  return c

/-- The ESTree method and its synthetic function-valued child represent one
callable. The method owns the source range, and the child owns its body and
parameters. Computed property keys can contain other callable expressions. -/
private def callableChildren (node : Node) : Array Node :=
  match node with
  | .property p =>
    if p.method || p.kind != .init then #[Node.ofKey p.key] ++ (Node.ofExpr p.value).children
    else node.children
  | .classMember (.method m) => #[Node.ofKey m.key] ++ (Node.expr (.function_ m.value)).children
  | _ => node.children

private partial def callables (source : OutputCheck.Original) (path : String) (node : Node)
    (acc : Array Callable) : Except String (Array Callable) := do
  let mut found := acc
  if let some range := OutputCheck.callableRange node then
    let some span := range | throw "missing callable source range"
    found := found.push (← fromNode source path node span)
  match node with
  | .expr (.unknown kind ..) | .stmt (.unknown kind ..) => throw s!"cannot identify callables in {kind}"
  | _ => (callableChildren node).foldlM (fun a n => callables source path n a) found

structure File where
  path : String
  bytes : String

structure Parsed where
  source : OutputCheck.Original
  units : Array TopLevel

def parse (file : File) : Except String Parsed := do
  EsmSplit.validateModulePaths [file.path]
  let resolved ← OutputCheck.parseOriginal file.bytes
  let units ← ESTreeUnits.checkedNodes resolved.program file.bytes
  return ⟨OutputCheck.unedited file.bytes, units⟩

/-- Extract each parsed callable range, including independently accessible
nested callables, from this physical source ordinal. -/
def Parsed.observe (parsed : Parsed) (path : String) (ordinal : Nat) : Except String (List Callable) := do
  let some node := parsed.units[ordinal]? | throw s!"missing unit {ordinal} in {path}"
  return (← callables parsed.source path (Node.ofModuleItem node.item) #[]).toList

def observe (file : File) (ordinal : Nat) : Except String (List Callable) := do
  (← parse file).observe file.path ordinal

private def checkedValue {α : Type} (result : Except String α) : Except String { a // result = .ok a } :=
  match result with
  | .error why => .error why
  | .ok a => .ok ⟨a, rfl⟩

/-- A reusable parse tied to the exact file. Checking many moved units shares
the parse and UTF-16 index on each side. -/
structure Indexed (file : File) where
  parsed : Parsed
  equation : parse file = .ok parsed

def index (file : File) : Except String (Indexed file) := do
  let ⟨p, h⟩ ← checkedValue (parse file)
  return ⟨p, h⟩

/-- Readback accepts changes of spelling only where the old literal would
resolve differently from the new home and the emitter used its canonical
relative path. Both native requests must still identify the same module. -/
def permitted (path : String) (before after : Token) : Bool :=
  before.target == after.target && (before.raw == after.raw ||
    ((ModuleInput.resolve path before.request).toOption != some before.target &&
      after.request == EsmSplit.relativeUrlSpecifier path before.target &&
      after.raw == "\"" ++ after.request ++ "\""))

structure Corresponds (original : File) (oldOrdinal : Nat) (output : File) (newOrdinal : Nat) : Prop where
  observed : ∃ a b, observe original oldOrdinal = .ok a ∧ observe output newOrdinal = .ok b ∧
    a.map Callable.form = b.map Callable.form ∧
    (a.zip b).all (fun (left, right) => (left.tokens.zip right.tokens).all
      (fun (x, y) => permitted output.path x y)) = true

/-- The first index identifies the callable in this unit. The second
identifies its request, so different sites may display the same target differently. -/
def renderAll (presentation : Nat → Nat → String → String) (forms : List Form) : List String :=
  forms.zipIdx.map fun (form, i) => render (presentation i) form

theorem Corresponds.uniform {original oldOrdinal output newOrdinal}
    (same : Corresponds original oldOrdinal output newOrdinal) (presentation : Nat → Nat → String → String) :
    (observe original oldOrdinal).map (fun cs => renderAll presentation (cs.map Callable.form)) =
    (observe output newOrdinal).map (fun cs => renderAll presentation (cs.map Callable.form)) := by
  obtain ⟨⟨a, b, ha, hb, forms, _⟩⟩ := same
  rw [ha, hb]
  exact congrArg Except.ok (congrArg (renderAll presentation) forms)

def check {original output : File} (before : Indexed original) (oldOrdinal : Nat)
    (after : Indexed output) (newOrdinal : Nat) :
    Except String (PLift (Corresponds original oldOrdinal output newOrdinal)) := do
  let ⟨a, ha⟩ ← checkedValue (before.parsed.observe original.path oldOrdinal)
  let ⟨b, hb⟩ ← checkedValue (after.parsed.observe output.path newOrdinal)
  if forms : a.map Callable.form = b.map Callable.form then
    if edits : (a.zip b).all (fun (left, right) => (left.tokens.zip right.tokens).all
        (fun (x, y) => permitted output.path x y)) then
      have oldRead : observe original oldOrdinal = .ok a := by
        unfold observe
        rw [before.equation]
        exact ha
      have newRead : observe output newOrdinal = .ok b := by
        unfold observe
        rw [after.equation]
        exact hb
      return ⟨⟨a, b, oldRead, newRead, forms, edits⟩⟩
    else throw "unnecessary or noncanonical import edit"
  else throw "callable text or import target changed"

end CoreJS.ImportSurface

end
