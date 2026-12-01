import EsmSplit.CoreJS.LinkedInput
import EsmSplit.CoreJS.LinkedPivotCertificate
import EsmSplit.CoreJS.StructuralRefusal

namespace CoreJS.LinkedBehavior

/-- Lower every source unit that overtakes a smaller ordinal in the planned
order. These hints select syntax to lower; the proof checks the linked orders. -/
def pivotHints (source : Lean.Json) (plan : EsmSplit.Plan) : Except String (List Nat) := do
  let nodes ← ESTreeUnits.nodes source
  let body :=
    nodes.map fun j =>
      match (j.getObjValAs? String "type").toOption with
      | some "ImportDeclaration" => false
      | some "ExportNamedDeclaration" => (j.getObjVal? "declaration").toOption != some .null
      | _ => true
  let mut smallest := nodes.size
  let mut moved := []
  for id in plan.execOrder.reverse do
    if body[id]?.getD false then
      if id > smallest then
        moved := id :: moved
      else
        smallest := id
  return moved

private def declarator? (node : Lean.Json) : Option Lean.Json := do
  let node :=
    if LowerJson.typ node == "ExportNamedDeclaration" then LowerJson.fld node "declaration" else node
  guard (LowerJson.typ node == "VariableDeclaration")
  let #[d] := LowerJson.items (LowerJson.fld node "declarations") | none
  return d

/-- Producer hints for local Number operands. Only the checked linked prefix
can supply a value for a name; the parse tree chooses units to lower. -/
private partial def numericNames (node : Lean.Json) : List String :=
  match LowerJson.typ node with
  | "Identifier" =>
    if LowerJson.str (LowerJson.fld node "k") == "T" then [LowerJson.str (LowerJson.fld node "name")] else []
  | "BinaryExpression" =>
    if ["+", "-", "*", "/", "%"].contains (LowerJson.str (LowerJson.fld node "operator")) then
      numericNames (LowerJson.fld node "left") ++ numericNames (LowerJson.fld node "right")
    else []
  | _ => []

/-- Lower nearby prefix units, including an unmoved producer, on a second
attempt. The hint only selects ASTs: the prefix proof checks actual linked
cells and every intervening step in both complete schedules. -/
def projectionHints (source : Lean.Json) (pivots : List Nat) : Except String (List Nat) := do
  let nodes ← ESTreeUnits.nodes source
  let mut extra := #[]
  for id in pivots do
    let some node := nodes[id]? | continue
    let some d := declarator? node | continue
    let init := LowerJson.fld d "init"
    let base := LowerJson.fld init "object"
    let objectRead :=
      LowerJson.typ init == "MemberExpression" && !LowerJson.flag init "computed" &&
        LowerJson.typ base == "Identifier" &&
        LowerJson.str (LowerJson.fld base "k") == "T"
    let names :=
      if objectRead then [LowerJson.str (LowerJson.fld base "name")]
      else if LowerJson.typ init == "BinaryExpression" then numericNames init else []
    if names.isEmpty then
      continue
    for i in [id - 32:id] do
      let some producer := nodes[i]?.bind declarator? | continue
      unless names.contains (LowerJson.str (LowerJson.fld (LowerJson.fld producer "id") "name")) do
        continue
      if objectRead && LowerJson.typ (LowerJson.fld producer "init") != "ObjectExpression" then
        continue
      extra := extra ++ (Array.range (id - i)).map (i + ·)
      break
  return extra.toList

/-- The checked executions are exactly the original and generated graphs.
Unchanged units run against the same opaque-code world in both graphs. -/
def StructuralASTEquivalent (profile : HostProfile) (offered used : List StableIntrinsic)
    (source providers files : Lean.Json) (plan : EsmSplit.Plan)
    (deployment : Option LinkedDeployment.Input) (level : Guarantee) : Prop :=
  used ⊆ offered ∧
    ∃ pivots original candidate,
      LinkedInput.decodeStructuralPair source providers files plan pivots profile deployment =
          .ok (original, candidate) ∧
        ScheduleEquivalent level (StableIntrinsic.Worlds used) original candidate ∧
        SameExports original candidate

/-- Only a concretely lowered initializer can use one of the offered host values. -/
def usedIntrinsics (offered : List StableIntrinsic) (original : Program) : List StableIntrinsic :=
  offered.filter fun d =>
    original.modules.any fun m =>
      m.body.any fun u =>
        match u.2 with
        | .decl _ _ e => (d.evalValue? e).isSome
        | _ => false

theorem usedIntrinsics_subset (offered : List StableIntrinsic) (original : Program) :
    usedIntrinsics offered original ⊆ offered := fun _ h => (List.mem_filter.mp h).1

/-- Compute the certificate directly with the executable, proof-carrying
checks. The proof relates the same concrete ASTs later sent to the printer. -/
private def certifyWith (recordPivots : Std.HashSet Nat) (pivots : List Nat) (profile : HostProfile)
    (offered : List StableIntrinsic) (source providers files : Lean.Json) (plan : EsmSplit.Plan)
    (deployment : Option LinkedDeployment.Input) :
    Except StructuralRefusal
      ((used : List StableIntrinsic) ×
        (level : Guarantee) ×
        StructuralProof ×
          PLift
            (StructuralASTEquivalent profile offered used source providers files plan deployment
              level)) :=
  do
  match decoded :
    LinkedInput.decodeStructuralPair source providers files plan pivots profile deployment with
  | .error reason =>
    throw reason
  | .ok (original, candidate) =>
    let used := usedIntrinsics offered original
    let ⟨level, method, ⟨certified⟩⟩ ← checkStructuralSchedule used original candidate recordPivots
    return ⟨used, level, method,
        ⟨usedIntrinsics_subset offered original, pivots, original, candidate, decoded, certified⟩⟩

def certifyStructuralASTs (profile : HostProfile) (offered : List StableIntrinsic)
    (source providers files : Lean.Json) (plan : EsmSplit.Plan)
    (deployment : Option LinkedDeployment.Input) :
    Except StructuralRefusal
      ((used : List StableIntrinsic) ×
        (level : Guarantee) ×
        StructuralProof ×
          PLift
            (StructuralASTEquivalent profile offered used source providers files plan deployment
              level)) :=
  do
  let pivots ← (pivotHints source plan).mapError StructuralRefusal.unclassified
  let set := Std.HashSet.ofList pivots
  let check := fun ids => certifyWith set ids profile offered source providers files plan deployment
  match check pivots with
  | .ok result =>
    return result
  | .error why =>
    let extras ← (projectionHints source pivots).mapError StructuralRefusal.unclassified
    if extras.all set.contains then
      throw why
    check (extras ++ pivots)

end CoreJS.LinkedBehavior
