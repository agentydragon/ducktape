import EsmSplit.CoreJS.Decode
import EsmSplit.CoreJS.Fragment
import EsmSplit.CoreJS.LinkedInputCensus

/-! Ordered-plan diagnostics: per-unit candidate counts for `CoreJS.MayMove`, the
syntactic pair permission behind `CoreJS.moves_preserve`. Not a split
certificate, and not what other approaches' gates accept. -/

namespace EsmSplit.Approaches.OrderedPlan.MoveCensus

open CoreJS
open Lean (Json)

/-- Count the individual syntactic candidates for `MayMove`. `other` means that
neither inert nor allocation-only applies, not that execution has a known effect.
Opaque is an overlapping count; refused units stay in the denominator. -/
def astCensus (source : ESTree.Program) (profile : CoreJS.HostProfile) :
    Except String Lean.Json := do
  let units ← CoreJS.LinkedInputCensus.censusUnits source profile
  let mut inert : Nat := 0
  let mut allocate : Nat := 0
  let mut opaqueCount : Nat := 0
  let mut other : Nat := 0
  let mut refused : Nat := 0
  let mut problems : Array Lean.Json := #[]
  let mut details : Array Lean.Json := #[]
  let mut concreteRefusals : Array Lean.Json := #[]
  for unit in units do
    let i := unit.ordinal
    if let some why := unit.concreteRefusal then
      concreteRefusals := concreteRefusals.push (CoreJS.LinkedInputCensus.refusalJson i why)
    let (kind, isOpaque, structuralRefusal) ←
      match unit.statement with
      | .error why =>
        refused := refused + 1
        if problems.size < 20 then
          problems := problems.push (Lean.Json.str s!"{i}: {why}")
        pure ("refused", false, some why)
      | .ok stmt =>
        let isOpaque :=
          match stmt with
          | .opaque .. => true
          | _ => false
        if isOpaque then
          opaqueCount := opaqueCount + 1
        if stmt.inert then
          inert := inert + 1
          pure ("inert", isOpaque, none)
        else if stmt.allocs.isSome then
          allocate := allocate + 1
          pure ("allocate", isOpaque, none)
        else
          other := other + 1
          pure ("other", isOpaque, none)
    details :=
      details.push
        (Lean.Json.mkObj
          [("unit", Lean.toJson i), ("kind", .str kind), ("opaque", Lean.toJson isOpaque),
            ("concrete_refusal",
              Lean.toJson (unit.concreteRefusal.map CoreJS.LinkedBehavior.StructuralRefusal.reason)),
            ("structural_refusal", Lean.toJson structuralRefusal)])
  return Lean.Json.mkObj
      [("hostProfile", Lean.toJson profile.label), ("units", Lean.toJson units.size),
        ("inert", Lean.toJson inert), ("allocate", Lean.toJson allocate),
        ("opaque", Lean.toJson opaqueCount), ("other", Lean.toJson other),
        ("refused", Lean.toJson refused), ("may_move", Lean.toJson (inert + allocate)),
        ("may_move_denominator", Lean.toJson units.size), ("problems", Lean.Json.arr problems),
        ("unit_details", Lean.Json.arr details),
        ("lowering_refusals", Lean.Json.arr concreteRefusals)]

/-- **Which statements have a proved footprint** (`Fragment.lean`): the statements that do nothing when they run, and
the others that only allocate: declarations whose initializers only allocate, opaque statements that only make
functions. With the footprints of `lower` (one line per identity), it also counts how the analysis
describes those statements: as an effect or as writing a name (more than is proved: imprecise, not wrong), and
whether it lists every name the statement reads among the names it reads while it runs or declares (if not, a
finding). One line of JSON. -/
def programCensus (program : Program) (lines : Option (List String)) : Except String String := do
  let body := program.modules.flatMap (·.body)
  let names (j : Json) (k : String) : Except String (List String) := do
    (← j.getObjVal? k >>= Json.getArr?).toList.mapM Json.getStr?
  let fps ← (lines.getD []).mapM Json.parse
  let mut opaques := 0
  let mut inert : Nat := 0
  let mut inertEffect : Nat := 0
  let mut allocs : Nat := 0
  let mut effect : Nat := 0
  let mut writes : Nat := 0
  let mut findings : Array String := #[]
  for (i, s) in body do
    if let .opaque .. := s then
      opaques := opaques + 1
    if s.inert then
      inert := inert + 1
      if let some fp := fps[i]? then
        if (fp.getObjValAs? Bool "effect").toOption == some true then
          inertEffect := inertEffect + 1
    else if let some (_, reads) := s.allocs then
      allocs := allocs + 1
      if let some fp := fps[i]? then
        if (fp.getObjValAs? Bool "effect").toOption == some true then
          effect := effect + 1
        if !(← names fp "writes").isEmpty then
          writes := writes + 1
        let known := (← names fp "defs") ++ (← names fp "eager")
        match reads.filter (!known.contains ·) with
        | [] =>
          pure ()
        | missing =>
          findings :=
            findings.push s!"{i}: reads {missing.eraseDups}, which the footprint does not list"
  let counts : List (String × Json) :=
    [("units", (body.length : Nat)), ("opaque", (opaques : Nat)), ("inert", (inert : Nat)),
      ("allocate", (allocs : Nat))]
  let analysis : List (String × Json) :=
    [("inert_effect", (inertEffect : Nat)), ("allocate_effect", (effect : Nat)),
      ("allocate_writes", (writes : Nat)), ("findings", Json.arr (findings.map Json.str))]
  pure (Json.mkObj (counts ++ if lines.isSome then analysis else [])).compress

end EsmSplit.Approaches.OrderedPlan.MoveCensus

open EsmSplit.Approaches.OrderedPlan.MoveCensus in
def main (args : List String) : IO UInt32 := do
  match args with
  | "--moves-ast" :: rest =>
    CoreJS.LinkedInputCensus.runCensusArgs astCensus true rest
  | "--moves" :: programFile :: rest =>
    let lines ←
      match rest with
      | [] =>
        pure none
      | [footprintsFile] =>
        pure (some (((← IO.FS.readFile footprintsFile).splitOn "\n").filter (· != "")))
      | _ =>
        IO.eprintln "usage: ordered_plan_move_census --moves program.json [footprints.jsonl]";
        return 2
    match Lean.Json.parse (← IO.FS.readFile programFile) >>= CoreJS.Decode.program >>= (programCensus · lines) with
    | .ok report =>
      IO.println report;
      pure 0
    | .error msg =>
      IO.eprintln msg;
      pure 1
  | _ =>
    IO.eprintln
        "usage: ordered_plan_move_census --moves-ast AST [--node-recording | --host-contract FILE] | ordered_plan_move_census --moves program.json [footprints.jsonl]"
    pure 2
