module

public import EsmSplit.CoreJS.Modules.DeploymentPlacement
public import EsmSplit.CoreJS.Modules.LinkWorld
public import EsmSplit.CoreJS.PrimitiveRhs
public import EsmSplit.CoreJS.SplitFootprints
public import EsmSplit.CoreJS.Equivalence.StateMatch
public import EsmSplit.CoreJS.StatementSummary
public import EsmSplit.CoreJS.Equivalence.SyntaxMatch
public import EsmSplit.Split
public import Operations.Ordered.Placement

@[expose] public section

/-! Construct a CoreJS split for an order-preserving placement of simple
declarations. The caller supplies the original program and authored spec. -/

namespace CoreJS.OrderPreservingSplit

open LinkedBehavior EsmSplit.Approaches.Operations

inductive Guarantee where
  | allOutcomes
  | normalCompletion
  deriving DecidableEq

def Guarantee.Holds (requested : Guarantee) (source output : Program) : Prop :=
  match requested with
  | .allOutcomes => Machine.Suspending.Equivalent .allOutcomes (fun _ => True) source output
  | .normalCompletion => Machine.Suspending.SameNormal (fun _ => True) source output

/-- Check both actual links, including the first transition before inert rows
are filtered. An ordered placement alone need not have a scope transfer. -/
def checkExecution (source output : Program) :
    Except String (PLift (SameExports source output ∧ Guarantee.allOutcomes.Holds source output)) := do
  let pair ← checkProbePair source output
  let some ⟨ready⟩ := StateMatch.probe pair.before.ready pair.after.ready
    | throw "linked initial states differ"
  let saved ← (checkOrderedPlacement pair (OrderedMachine.scheduleRows pair) ready true).mapError (·.reason)
  let some ⟨ev⟩ := saved.machine | throw "unsupported ordered scope transfer"
  if start : OrderedMachine.linkedStart pair = true then
    return ⟨saved.links.sameExports, fun w _ d n =>
      MachineCheckpoint.transfer (ev.beforeLinked pair n (fun _ => start) w d)⟩
  else
    throw "cannot match the first machine transition"

theorem Guarantee.ofExact (requested : Guarantee) {source output : Program}
    (runs : Guarantee.allOutcomes.Holds source output) : requested.Holds source output := by
  cases requested with
  | allOutcomes => exact runs
  | normalCompletion => exact (Machine.Suspending.Equivalent.of_runs .endings
      (worlds := fun _ => True) (p := source) (q := output) runs).1

def simpleValue : Expr → Bool
  | .undef | .null | .bool _ | .num _ | .str _ | .var _ => true
  | _ => false

def initializedValue : Expr → Bool
  | .undef => false
  | _ => true

def supportedUnit : Stmt → Bool
  | .funDecl (.mk _ .normal false [] [.ret value] _) => simpleValue value
  | .decl .const _ (.call (.var _) []) => true
  | .decl .const _ value => (PrimitiveRhs.check (fun _ => true) value).isSome
  | .decl .let_ _ value =>
    (PrimitiveRhs.check (fun _ => true) value).isSome && initializedValue value
  | _ => false

/-- The source-derived bundle used by the checked constructor. -/
def summarize (source : Program) : EsmSplit.UnitSummaries :=
  match source.modules with
  | [m] => m.body.map fun (_, stmt) => summarizeStmt m.exports stmt
  | _ => []

def placementOf (bundle : EsmSplit.UnitSummaries) (spec : EsmSplit.ModuleAssignment) : List UnitPlacement :=
  (spec.picked bundle.length).flatMap fun (owner, units) => units.map (·, owner)

/-- Resolve selectors against source units to obtain the requested owners. -/
def requestedPlacement (source : Program) (spec : EsmSplit.ModuleAssignment) : List UnitPlacement :=
  placementOf (summarize source) spec

def Sound (source : Program) (spec : EsmSplit.ModuleAssignment) (requested : Guarantee) (output : Program) :
    Prop :=
  Places (requestedPlacement source spec) source output ∧
    SameExports source output ∧ requested.Holds source output

/-- Executable statements from the single original module, in original order.
Other source shapes are rejected by the constructor. -/
def sourceStatements (source : Program) : List Stmt :=
  match source.modules with
  | [m] => m.body.map Prod.snd
  | _ => []

/-- The layout used to construct the program is also available to an artifact
writer. The guarantee is tied to the CoreJS program. -/
structure Construction (source : Program) (spec : EsmSplit.ModuleAssignment) (requested : Guarantee)
    (makePlan : EsmSplit.UnitSummaries → EsmSplit.ModulePlan := (EsmSplit.mkPlan · spec)) where
  bundle : EsmSplit.UnitSummaries
  plan : EsmSplit.ModulePlan
  program : Program
  sound : Sound source spec requested program
  footprints : FootprintsOfSyntax (sourceStatements source) bundle
  planned : plan = makePlan bundle
  constructed : program = splitProgram (sourceStatements source) bundle plan

/-- Check the source and plan, then construct the sole candidate. Successful
results carry the requested guarantee for every CoreJS world. -/
def checkedSplit (source : Program) (spec : EsmSplit.ModuleAssignment) (requested : Guarantee) :
    Except String (Construction source spec requested) := do
  unless !spec.privateEntryBody && (spec.sequential || spec.order.isEmpty) do
    throw
        "checked split requires no private entry body and an explicit sequential order when an order is supplied"
  EsmSplit.validateModulePaths (spec.modules.map Prod.fst)
  let [m] := source.modules | throw "checked split requires a single source module"
  let stmts := m.body.map Prod.snd
  let body := (List.range stmts.length).zip stmts
  let some ⟨sourceShape⟩ :=
    SyntaxMatch.programEq source
      { entry := m.name,
        modules :=
          [{ name := m.name, imports := [], body,
             exports :=
               m.exports }] } | throw "source must be an import-free entry with consecutive unit identities starting at zero"
  if spec.sequential then
    unless
      m.body.all
        (fun (_, stmt) =>
          match stmt with
          | .decl .const _ value => (PrimitiveRhs.check (fun _ => true) value).isSome
          | .decl .let_ _ value =>
            (PrimitiveRhs.check (fun _ => true) value).isSome && initializedValue value
          | _ => false) do
      throw
          "explicit sequential placement supports only simple const or initialized let declarations"
  for (id, stmt) in m.body do
    unless supportedUnit stmt do
      throw
          s!"unsupported unit {id}: expected a simple declaration or a zero-argument function returning a value"
  let bundle := summarize source
  let plan := EsmSplit.mkPlan bundle spec
  if spec.sequential then
    unless plan.evalOrder == spec.order ++ [spec.entry] do
      throw "the constructed modules do not follow the requested order"
  let .isTrue kept :=
    (inferInstance :
      Decidable (OrderKept stmts plan)) | throw "requested placement changes the source unit order"
  let .isTrue valid :=
    (inferInstance :
      Decidable
        (EsmSplit.Valid bundle spec
          plan)) | throw "plan failed the placement, linkage or scope checks for the requested spec"
  let .isTrue footprints :=
    (inferInstance :
      Decidable
        (FootprintsOfSyntax stmts
          bundle)) | throw "source footprints do not match the planned units"
  let output := splitProgram stmts bundle plan
  let ⟨placed⟩ ← checkPlaces (placementOf bundle spec) source output
  let ⟨exports, runs⟩ ← checkExecution source output
  have originalStatements : sourceStatements source = stmts := by
    rw [sourceShape]
    simp only [sourceStatements, body]
    exact List.map_snd_zip (by simp)
  return ⟨bundle, plan, output,
      ⟨placed, exports, requested.ofExact runs⟩,
      originalStatements ▸ footprints, rfl, by simp [output, originalStatements]⟩

theorem checkedSplit_sound {source spec requested} {result : Construction source spec requested}
    (_accepted : checkedSplit source spec requested = .ok result) :
    Sound source spec requested result.program :=
  result.sound

/-- An artifact reader supplies the independently decoded output. Acceptance
requires equality with the constructed program, including its file and cell identities. -/
def checkOutput {source spec requested} (checked : Construction source spec requested)
    (decoded : Program) : Except String (PLift (decoded = checked.program)) :=
  match SyntaxMatch.programEq decoded checked.program with
  | some proof => .ok proof
  | none => .error "decoded output differs from the constructed modules"

theorem checkOutput_sound {source spec requested decoded}
    (checked : Construction source spec requested) (same : decoded = checked.program) :
    Sound source spec requested decoded :=
  same ▸ checked.sound

end CoreJS.OrderPreservingSplit

end
