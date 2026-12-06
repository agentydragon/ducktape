import OrderedPlan.CoreJS.Declaration.Certificate
import EsmSplit.CoreJS.LinkedBehavior
import EsmSplit.CoreJS.ModuleInput
import EsmSplit.Fast

/-! Decode the output ESTree of a closed declaration split. An output declaration gets its
original allocation-region identity from the placement, after checking its position, name, kind
and initializer. The parser and scope/literal annotations are shared frontend premises. -/

namespace CoreJS.DeclarationArtifacts

/-- Imports precede declarations and the optional glue export follows them. The AST supplies
all requests, aliases, binder names and initializers. Only the region labels come from the plan. -/
private def readModule (file : ESTree.Program) (md : EsmSplit.Module) : Except String Module := do
  unless file.sourceType == .module do
    throw "expected a module Program"
  let mut imports := #[]
  let mut body := #[]
  let mut published := #[]
  let mut glue := #[]
  for node in file.body do
    if !glue.isEmpty then
      throw "expected the glue export at the end of the module"
    let mut declaration := none
    match node.item with
    | .import_ d =>
      unless body.isEmpty do
        throw "unexpected import after a declaration"
      imports := imports.push (← ModuleInput.importDecl md.name d)
    | .statement (.declaration (.variable d)) => declaration := some (d, false)
    | .exportNamed e =>
      ModuleInput.noAttributes e.attributes
      if e.source.isSome then
        throw "unsupported re-export from another module"
      match e.declaration with
      | none =>
        if e.specifiers.isEmpty then
          throw "unexpected empty export"
        glue ← e.specifiers.mapM ESTreeName.exportSpecifier
      | some (.variable d) =>
        unless e.specifiers.isEmpty do
          throw "expected an inline export"
        declaration := some (d, true)
      | some _ => throw "expected a variable declaration"
    | item => throw s!"unsupported output statement {(ESTree.Node.ofModuleItem item).type}"
    if let some (decl, exported) := declaration then
      let (name, stmt) ← FromESTree.declaration (imports.toList.flatMap fun i => i.names.map Prod.snd) decl
      let some id := md.stmts[body.size]? | throw "additional declaration"
      body := body.push (id, stmt)
      if exported then
        published := published.push (name, name)
  unless body.size == md.stmts.length do
    throw "missing declaration"
  unless glue.toList == md.exports do
    throw "glue export table differs from the plan"
  return { name := md.name, imports := imports.toList, body := body.toList,
           exports := glue.toList ++ published.toList }

/-- Each key names a module, and each value supplies its ESTree with annotations on declarations.
Require the complete file set, including empty modules. -/
def decode (files : ESTree.Files) (P : EsmSplit.Plan) : Except String Program := do
  let names := files.keys
  unless names.all ModuleInput.supportedFilename do
    throw "unsupported module filename"
  unless names.Perm (P.mods.map (·.name)) do
    throw "output filenames differ from the plan"
  let modules ←
    P.mods.mapM fun m => do
        let some file := files.get? m.name | throw s!"{m.name}: missing output module"
        (readModule file m).mapError fun why => s!"{m.name}: {why}"
  return { entry := P.entry, modules }

private def checkEq {α : Type} [DecidableEq α] (a b : α) (why : String) :
    Except String (PLift (a = b)) :=
  if h : a = b then .ok ⟨h⟩ else .error why

private def checkList {α : Type} (f : (a b : α) → Except String (PLift (a = b))) :
    (as bs : List α) → Except String (PLift (as = bs))
  | [], [] => .ok ⟨rfl⟩
  | a :: as, b :: bs => do
    let ⟨head⟩ ← f a b
    let ⟨tail⟩ ← checkList f as bs
    return ⟨head ▸ tail ▸ rfl⟩
  | _, _ => .error "list length differs from the plan"

private def checkUnit (a b : Nat × Stmt) : Except String (PLift (a = b)) := do
  let ⟨id⟩ ← checkEq a.1 b.1 "declaration identity differs from the plan"
  if h : DeclarationInput.stmtMatches a.2 b.2 then
    return ⟨Prod.ext id (DeclarationInput.stmtMatches_sound h)⟩
  throw s!"declaration {a.1} differs from the source"

private def checkModule (a b : Module) : Except String (PLift (a = b)) := do
  let ⟨name⟩ ← checkEq a.name b.name "module name differs from the plan"
  let ⟨imports⟩ ← checkEq a.imports b.imports s!"{a.name}: ordered imports differ from the plan"
  let ⟨body⟩ ← (checkList checkUnit a.body b.body).mapError fun why => s!"{a.name}: {why}"
  let ⟨exports⟩ ← checkEq a.exports b.exports s!"{a.name}: exports differ from the plan"
  return ⟨by
      cases a; cases b; congr⟩

/-- The entry publishes exactly the source's public names under the same local bindings.
The closed declaration slice has unique definitions and inline named exports. -/
def SameSurface (source : ESTree.Program) (actual : Program) : Prop :=
  ∃ groups entry,
    DeclarationInput.decode source = .ok groups ∧
      actual.find actual.entry = some entry ∧
      entry.exports.Perm (groups.flatMap DeclarationGroup.exports)

private def checkSurface (source : ESTree.Program) (actual : Program) :
    Except String (PLift (SameSurface source actual)) :=
  match h : DeclarationInput.decode source, e : actual.find actual.entry with
  | .error err, _ => .error err
  | _, none => .error "missing entry module"
  | .ok groups, some entry =>
    if p : entry.exports.Perm (groups.flatMap DeclarationGroup.exports) then
      .ok ⟨⟨groups, entry, h, e, p⟩⟩
    else .error "entry public exports differ from the source"

structure Corresponds (source : ESTree.Program) (files : ESTree.Files) (ss : List Stmt) (B : EsmSplit.Bundle)
    (P : EsmSplit.Plan) : Prop where
  covered : DeclarationCertificate.covers source ss = true
  decoded : decode files P = .ok (splitProgram ss B P)
  surface : SameSurface source (splitProgram ss B P)

private theorem program_eq {a b : Program} (entry : a.entry = b.entry)
    (modules : a.modules = b.modules) : a = b := by
  cases a; cases b; congr

private def verify (source : ESTree.Program) (files : ESTree.Files) (ss : List Stmt) (B : EsmSplit.Bundle)
    (P : EsmSplit.Plan) : Except String (PLift (Corresponds source files ss B P)) := do
  let ⟨covered⟩ ←
    checkEq (DeclarationCertificate.covers source ss) true "source declaration units differ"
  match h : decode files P with
  | .error why =>
    throw why
  | .ok actual =>
    let expected := splitProgram ss B P
    let ⟨entry⟩ ← checkEq actual.entry expected.entry "entry module differs from the plan"
    let ⟨modules⟩ ← checkList checkModule actual.modules expected.modules
    have same : actual = splitProgram ss B P := program_eq entry modules
    let ⟨surface⟩ ← checkSurface source actual
    return ⟨⟨covered, h.trans (congrArg Except.ok same), same ▸ surface⟩⟩

def check (source : ESTree.Program) (files : ESTree.Files) (ss : List Stmt) (B : EsmSplit.Bundle) (P : EsmSplit.Plan) :
    Except String Unit :=
  (verify source files ss B P).map fun _ => ()

theorem check_sound {source files ss B P} (ok : check source files ss B P = .ok ()) :
    Corresponds source files ss B P := by
  cases h : verify source files ss B P with
  | error _ => simp [check, h, Except.map] at ok
  | ok proof => exact proof.down

/-- Evaluation of the independently decoded output modules, including module instantiation,
allocations, and initialization, in the model's original declaration regions. -/
def eval (W : World) (display : Display) (fuel : Nat) (files : ESTree.Files) (P : EsmSplit.Plan) :
    Except String (Res W Unit) :=
  (decode files P).map (runProgram W display fuel)

theorem order_kept {W : World} {source files ss B S P}
    (accepted : check source files ss B P = .ok ()) (valid : EsmSplit.Valid B S P)
    (footprints : FootprintsOfSyntax ss B) (order : OrderKept ss P) (fuel : Nat) :
    DeclarationCertificate.eval W display fuel source = eval W display fuel files P := by
  have h := check_sound accepted
  rw [DeclarationCertificate.order_kept h.covered valid footprints order, eval, h.decoded]
  rfl

theorem moves {W : World} {source files ss B S P} (accepted : check source files ss B P = .ok ())
    (valid : EsmSplit.Valid B S P) (footprints : FootprintsOfSyntax ss B)
    (order : movesOk ss.toArray P.execOrder = true ∨ certifiedMovesOk ss B P.execOrder = true)
    (fuel : Nat) (s : State W) :
    DeclarationCertificate.eval W display fuel source = .ok (.ok () s) ↔
      eval W display fuel files P = .ok (.ok () s) := by
  have h := check_sound accepted
  rw [DeclarationCertificate.moves h.covered valid footprints order, eval, h.decoded]
  simp [Except.map]

/-- The level determines what can be observed about initialization of the decoded output. -/
private def holds (level : Guarantee) (source : ESTree.Program) (actual : Program) : Prop :=
  match level with
  | .allOutcomes => ∀ w display n, DeclarationCertificate.eval w display n source = .ok (runProgram w display n actual)
  | .normalCompletion =>
    ∀ w display n (s : State w),
      DeclarationCertificate.eval w display n source = .ok (.ok () s) ↔ runProgram w display n actual = .ok () s

/-- Prepare the placement before emission. Only a successful check of the supplied module
ASTs can produce the execution proof at the advertised level for those modules. -/
structure Prepared (source : ESTree.Program) (P : EsmSplit.Plan) where
  level : Guarantee
  certify :
    (files : ESTree.Files) →
      Except String
        (PLift
          (∃ actual,
            decode files P = .ok actual ∧ SameSurface source actual ∧ holds level source actual))

def prepare? (source : ESTree.Program) (ss : List Stmt) (B : EsmSplit.Bundle) (S : EsmSplit.Spec)
    (P : EsmSplit.Plan) : Option (Prepared source P) := do
  if fp : FootprintsOfSyntax ss B then
    if valid : EsmSplit.Valid B S P then
      let finish (level : Guarantee)
        (rule :
          DeclarationCertificate.covers source ss = true →
            holds level source (splitProgram ss B P)) :
        Prepared source P :=
        ⟨level, fun files => do
          let ⟨matched⟩ ← verify source files ss B P
          return ⟨⟨_, matched.decoded, matched.surface, rule matched.covered⟩⟩⟩
      if kept : OrderKept ss P then
        return finish .allOutcomes fun covered w _display n =>
            DeclarationCertificate.order_kept (W := w) covered valid fp kept n
      if moved :
          movesOk ss.toArray P.execOrder = true ∨ certifiedMovesOk ss B P.execOrder = true then
        return finish .normalCompletion fun covered _ _ n s =>
            DeclarationCertificate.moves covered valid fp moved n s
  none

end CoreJS.DeclarationArtifacts
