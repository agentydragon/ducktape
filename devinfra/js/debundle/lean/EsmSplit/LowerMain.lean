module

public import EsmSplit.Cli
public import EsmSplit.ESTree.Decode
public import EsmSplit.Effects
public import EsmSplit.TranslateInput

open Lean Lower Effects

/-- Print one footprint per source ordinal for an annotated Program, or per executable unit
for a translation-checker bundle. The premises used by the analysis go to stderr. -/
public def main (args : List String) : IO UInt32 := do
  let (premPath?, args) := EsmSplit.takeFlag "--premises" args
  let [path] := args |
    IO.eprintln "usage: lower <bundle.json> [--premises <file>]";
    return 2
  let prem ← loadPremises premPath?
  let j ← IO.ofExcept (Json.parse (← IO.FS.readFile path))
  let (units, imports, exported) ←
    IO.ofExcept
        (do
          if let .ok program := j.getObjVal? "program" then
            let bundle ← ESTree.Decode.program program >>= TranslateInput.bundle
            return (bundle.units.map .statement, bundle.imports, bundle.exports.map (·.2))
          let asts := (← ESTree.Decode.program j >>= ESTreeUnits.nodes).map (·.item)
          return (footprintUnits asts, importsOf asts,
              (asts.toList.flatMap exportedBindings).toArray))
  let (fps, r) := footprints units imports prem exported
  for f in fps do
    IO.println f.toJson.compress
  for line in premiseLines prem r do
    IO.eprintln line
  if (← IO.getEnv "EFFECTS_WHY").isSome then
    -- why units touch the world, by the first reason: unknown code first, then the environment; a few unit numbers each
    let mut counts : Std.HashMap String (Nat × List Nat) := {}
    for (u, i) in r.units.toList.zipIdx do
      if u.world then
        let k :=
          (if u.unk then "unknown code: " else "environment: ") ++
            (if u.unk then u.whyUnk else u.why)
        let (n, ex) := counts.getD k (0, [])
        counts := counts.insert k (n + 1, if ex.length < 4 then i :: ex else ex)
    for (k, n, ex) in
      (counts.toList.map (fun (k, n, ex) => (k, n, ex))).toArray.qsort
          (fun a b => a.2.1 > b.2.1) |>.toList.take
        60 do
      IO.eprintln s!"{n}\t{k}\t{ex}"
  if (← IO.getEnv "EFFECTS_DEBUG").isSome then
    IO.eprintln
        s!"escaped: {r.escapedObjs.size}; biggest values: {r.biggest}; getAV (calls, max callee set, total parts, max parts): {r.dbg}"
    let top := (r.steps.toList.zipIdx.toArray.qsort (fun a b => a.1 > b.1)).toList.take 8
    IO.eprintln s!"most steps (steps, unit): {top}; total {r.steps.foldl (· + ·) 0}"
  return 0
