module

public import Operations.ScalarAuthored
public import Operations.SelectorCoverage

@[expose] public section

namespace EsmSplit.Approaches.Operations.InspectedIntent

open CoreJS CoreJS.LinkedBehavior

/-- Only the frozen-input part of the scalar adapter. No fixed ordinals,
owner names, request lists or execution strength are built into the check. -/
structure Source (f : ScalarAuthored.Frozen) where
  input : GraphInput
  spec : SelectorCandidates.ChunkProgram
  parsed : ScalarAuthored.inputs f = .ok (input,spec)
  origin : SelectorResolution.WithOrigins input ScalarTree.entry spec
  steps : List Resolved.Step
  converted : Resolved.steps input [origin.checked.chunk] [] [] = .ok steps

def ofHandoff {f} (h : ScalarAuthored.Handoff f) : Source f :=
  ⟨h.input,h.spec,h.parsed,h.origin,h.steps,h.converted⟩

abbrev Requests := List (String × List String)

def intentions (ms : List MoveOperation) (rs : Requests) : Requests :=
  rs ++ ms.map (fun m => (m.target,m.importOrder.order))

/-- A missing settled declaration is distinguishable from a declaration of
no requests. Compare the module's actual edges too, preserving inner order. -/
def observed (parts : Array GraphPart) : List (String × Option (List String) × List String) :=
  parts.toList.flatMap fun part => part.modules.map fun m =>
    (m.name, part.declared[m.name]?, m.imports.map (·.source))

def table (rs : Requests) := rs.map fun (name,ls) => (name,some ls,ls)

def Source.claims {f} (h : Source f) := h.steps.flatMap (·.moves)

structure Agrees {f} (h : Source f) {s : GraphState} (a : BatchAttempt s)
    (ms : List MoveOperation) (rs : Requests) (order : BatchOrder) (retain : Bool) : Prop where
  initialized : GraphState.init [.ecmascript] ScalarTree.entry h.input = .ok s
  inspected : s.inspectBatch [] ms rs order retain = .ok a
  frozenBatch : Resolved.Step.batch h.steps = .batch ms rs order
  owners : (SelectorCoverage.requestedOwners [h.origin.checked]).eraseDups.Perm (h.claims.map SelectorCoverage.key)
  selections : SelectorReadback.requested [h.origin.checked.chunk] h.claims = .ok (ms.map PlacementIntent.selection)
  members : h.claims.all (SelectorCoverage.membersAgree [h.origin.checked.chunk]) = true
  requests : (observed a.parts).Perm (table (intentions ms rs))

theorem Agrees.parts {f} {h : Source f} {s : GraphState} {a : BatchAttempt s} {ms rs order retain}
    (ok : Agrees h a ms rs order retain) :
    s.FromBatchPlan [] ms rs order retain a.parts ∧
    PlacementIntent.Realizes s.before s.widths (s.layout.moves ++ ms) ⟨s.entry,a.parts.toList.flatMap (·.modules)⟩ ∧
    PreservesPublicExports s.before.modules s.installed a.candidate := by
  obtain ⟨built, plan⟩ := GraphState.inspectBatch_parts ok.inspected
  exact ⟨plan,built ▸ (GraphState.inspectBatch_checked ok.inspected).2.1,a.publicExports⟩

/-- Join the original selector rows and converted request policy to this
particular inspection, before any decision about preferred or retry plans. -/
def check {f} (h : Source f) {s : GraphState} {a : BatchAttempt s} {ms rs order retain}
    (init : GraphState.init [.ecmascript] ScalarTree.entry h.input = .ok s)
    (seen : s.inspectBatch [] ms rs order retain = .ok a) :
    Except String (PLift (Agrees h a ms rs order retain)) := do
  let claims := h.claims
  let .isTrue owners := (inferInstance : Decidable
    ((SelectorCoverage.requestedOwners [h.origin.checked]).eraseDups.Perm (claims.map SelectorCoverage.key))) |
    throw "selector owner inventory differs"
  match sels : SelectorReadback.requested [h.origin.checked.chunk] claims with
  | .error why => throw why
  | .ok units =>
    let .isTrue rows := decEq units (ms.map PlacementIntent.selection) | throw "selector occurrence placement differs"
    let .isTrue names := decEq (claims.all (SelectorCoverage.membersAgree [h.origin.checked.chunk])) true |
      throw "selector members differ"
    match batch : Resolved.Step.batch h.steps with
    | .batch chosen req mode =>
      let .isTrue reqs := (inferInstance : Decidable ((observed a.parts).Perm (table (intentions chosen req)))) |
        throw "settled requests differ from frozen batch"
      let .isTrue m := decEq chosen ms | throw "different inspected moves"
      let .isTrue r := decEq req rs | throw "different inspected request declarations"
      let .isTrue o := decEq mode order | throw "different inspected order policy"
      return ⟨by
        subst chosen; subst req; subst mode
        exact ⟨init,seen,batch,owners,sels.trans (congrArg Except.ok rows),names,reqs⟩⟩
    | _ => throw "expected a frozen batch"

end EsmSplit.Approaches.Operations.InspectedIntent
end
