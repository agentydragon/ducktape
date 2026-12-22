module

public section

namespace EsmSplit.Approaches.Operations.StackFrameContract

/-! A restricted two-stage reader, not equivalence of stack strings. Site is a
logical call site shared by both runs. Each site has one stable frame per run
(e.g. Node's first frame only). The same presentation handles both deployments
and both reads; a parser can resolve emitted coordinates and pass originals
through. We assume the same ordered writes and sample, not that the CLI proves
their reachability. -/

structure Presentation (Frame : Type) where
  render : Frame → String
  filename : String → String

variable {Site Frame Id : Type}

def SamePartition (left right : Site → String) : Prop :=
  ∀ i j, left i = left j ↔ right i = right j

/-- Neither splitting an existing collision nor merging two previously
distinct keys is allowed. Literal equality across runs is unnecessary. -/
structure Preserves (p : Presentation Frame) (before after : Site → Frame) : Prop where
  stacks : SamePartition (p.render ∘ before) (p.render ∘ after)
  files : SamePartition (p.filename ∘ p.render ∘ before) (p.filename ∘ p.render ∘ after)

/-- Map.set: keep the first representative of each key in insertion order.
Overwriting changes only its value. Representatives are logical sites, so we
can compare the ordered slots without claiming the physical keys are equal. -/
def write (key : Site → String) (event : Site × Id) : List (Site × Id) → List (Site × Id)
  | [] => [event]
  | row :: rows =>
    if key row.1 = key event.1 then (row.1, event.2) :: rows
    else row :: write key event rows

def collect (key : Site → String) (writes : List (Site × Id)) : List (Site × Id) :=
  writes.foldl (fun rows event => write key event rows) []

theorem SamePartition.collect_eq {left right : Site → String} (h : SamePartition left right)
    (writes : List (Site × Id)) : collect left writes = collect right writes := by
  have step : ∀ (event : Site × Id) rows, write left event rows = write right event rows := by
    intro event rows
    induction rows with
    | nil => rfl
    | cons row rows ih => simp only [write, h row.1 event.1, ih]
  unfold collect
  rw [show (fun rows event => write left event rows) =
    (fun rows event => write right event rows) from funext fun rows => funext fun event => step event rows]

variable (p : Presentation Frame) (frames : Site → Frame)

def registry (writes : List (Site × Id)) : List (Site × Id) :=
  collect (p.render ∘ frames) writes

def byFile (writes : List (Site × Id)) : List (Site × Id) :=
  collect (p.filename ∘ p.render ∘ frames) (registry p frames writes)

def attachment (writes : List (Site × Id)) (sample : Site) : Option Id :=
  let file := p.filename ∘ p.render ∘ frames
  ((byFile p frames writes).find? fun row => decide (file row.1 = file sample)).map Prod.snd

variable {p} {before after : Site → Frame}

theorem Preserves.registry_eq (h : Preserves p before after) (writes : List (Site × Id)) :
    registry p before writes = registry p after writes :=
  h.stacks.collect_eq writes

theorem Preserves.byFile_eq (h : Preserves p before after) (writes : List (Site × Id)) :
    byFile p before writes = byFile p after writes := by
  unfold byFile
  rw [h.registry_eq, h.files.collect_eq]

theorem Preserves.attachment_eq (h : Preserves p before after) (writes : List (Site × Id))
    (sample : Site) : attachment p before writes sample = attachment p after writes sample := by
  have test : (fun row : Site × Id =>
      decide ((p.filename ∘ p.render ∘ before) row.1 = (p.filename ∘ p.render ∘ before) sample)) =
      (fun row => decide ((p.filename ∘ p.render ∘ after) row.1 = (p.filename ∘ p.render ∘ after) sample)) := by
    funext row
    simp only [h.files row.1 sample]
  unfold attachment
  rw [h.byFile_eq]
  exact congrArg (fun f => ((byFile p after writes).find? f).map Prod.snd) test

theorem Preserves.branch_eq (h : Preserves p before after) (writes : List (Site × Id))
    (sample : Site) (branch : Option Id → Bool) :
    branch (attachment p before writes sample) = branch (attachment p after writes sample) :=
  congrArg branch (h.attachment_eq writes sample)

end EsmSplit.Approaches.Operations.StackFrameContract

end
