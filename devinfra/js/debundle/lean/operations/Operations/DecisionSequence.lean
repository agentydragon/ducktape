module

public import Operations.AwaitDelivery
public import Operations.DecisionPrefix
public import Operations.DecisionWorld
public import Operations.MachineFamily
public import Operations.MachineSites
public import Operations.PublicIdentity
public import Operations.SelectorBindings

@[expose] public section

namespace EsmSplit.Approaches.Operations.DecisionSequence

open CoreJS CoreJS.LinkedBehavior DecisionWorld AwaitDelivery
open ModuleFiles Resolved SelectorReadback SelectorCoverage SelectorRealization

def spec : Spec := ⟨"register", "decide", "report", 7, "refused"⟩

abbrev host := world spec
abbrev view := DecisionPrefix.view spec
abbrev Branch (p : Program) (d : Display) (r : Reply) := DecisionPrefix.Branch p d spec r 241 1
abbrev Histories := DecisionPrefix.History spec × DecisionPrefix.History spec

def error : Reply → Option Val
  | .refuse => some (.str spec.refusal)
  | _ => none

def value : Reply → Val
  | .deny => .num 2
  | _ => .num spec.argument

variable {p q : Program} {d : Display} {r : Reply}

def boundaries (a : Branch p d r) (s : State (host r)) : PublicIdentity.Boundaries (host r) :=
  ⟨a.registered, a.decide.cut.atCall, s⟩

def inspect (route : DecisionPrefix.Dispatch spec 241) (link : CheckedLink p (host r) d) :
    Except String (Branch p d r) := do
  let start := (unitsOf link.linked).findIdx fun u => match u.stmt with
    | .decl .const "registered" _ => true
    | _ => false
  DecisionPrefix.inspect route 1 (← MachineSites.first link 241 start)

/-- The source and installation may have different remaining code. Each
must have its own fixed history through reentry, with the same writer,
public cells, observer and promise on both sides and at delivery. -/
def Verified (p q : Program) (d : Display) (r : Reply) (h : Histories) : Prop :=
  ∃ (a : Branch p d r) (b : Branch q d r) (s t : State (host r)),
    a.history = h.1 ∧ b.history = h.2 ∧ a.ids = b.ids ∧
    Delivered 256 (view r) (value r) a.ids s t ∧
    (∀ program ∈ [p, q], beforeJobs (host r) d 256 program = ending (error r) s s ∧
      Machine.runProgram (host r) d 256 program = ending (error r) s t) ∧
    ∀ u ∈ [a.registered, b.registered, a.decide.cut.atCall, b.decide.cut.atCall, s],
      PublicIdentity.Held u a.ids.slot a.ids.callback

def Checked (p q : Program) (d : Display) : Prop :=
  ∃ h, ∀ r, Verified p q d r h

theorem Checked.shared (ok : Checked p q d) :
    DecisionPrefix.Shared (fun _ => p) d spec 241 1 ∧ DecisionPrefix.Shared (fun _ => q) d spec 241 1 := by
  obtain ⟨h, all⟩ := ok
  constructor
  · refine ⟨h.1, fun r => ?_⟩
    obtain ⟨a, _, _, _, ha, _⟩ := all r
    exact ⟨a, ha⟩
  · refine ⟨h.2, fun r => ?_⟩
    obtain ⟨_, b, _, _, _, hb, _⟩ := all r
    exact ⟨b, hb⟩

theorem verified {left : CheckedLink p (host r) d} {right : CheckedLink q (host r) d}
    {s t : State (host r)} (a : Branch p d r) (b : Branch q d r) (ids : a.ids = b.ids)
    (through : PublicIdentity.Through left right "send" "current" a.ids.slot (boundaries a s) (boundaries b s))
    (obj : through.first.obj = a.ids.callback)
    (same : beforeJobs (host r) d 256 p = beforeJobs (host r) d 256 q)
    (hit : beforeJobs (host r) d 256 p = ending (error r) s s)
    (delivery : Delivered 256 (view r) (value r) a.ids s t) :
    Verified p q d r (a.history, b.history) := by
  refine ⟨a, b, s, t, rfl, rfl, ids, delivery, ?_, ?_⟩
  · have target := same.symm.trans hit
    simp only [List.forall_mem_cons, List.not_mem_nil, false_implies, implies_true, and_true]
    exact ⟨⟨hit, delivery.machine hit⟩, target, delivery.machine target⟩
  · intro u mem
    rw [← obj]
    exact through.continuity u (by simpa [boundaries] using mem)

/-- Resume only the source suffix. The schedule equality supplies the
installed exit; the original pre-answer identities witness delivery. -/
def branch (route : DecisionPrefix.Dispatch spec 241)
    (source : CheckedLink p World.probe []) (target : CheckedLink q World.probe []) (d : Display) (r : Reply)
    (same : beforeJobs (host r) d 256 p = beforeJobs (host r) d 256 q) :
    Except String (Σ h, PLift (Verified p q d r h)) := do
  let left := source.forWorld (host r) d
  let right := target.forWorld (host r) d
  let a ← inspect route left
  let b ← inspect route right
  let ⟨ids⟩ ← PublicIdentity.requireFact (a.ids = b.ids) "different installed identities"
  let ⟨s, hit⟩ ← AwaitDelivery.checkpoint
    (a.decide.cut.resume (DecisionWorld.result spec r (atPhase a.returned (.answered a.ids.slot)))) (error r)
  let through ← PublicIdentity.checkThrough left right "send" "current" a.ids.slot (boundaries a s) (boundaries b s)
  let ⟨obj⟩ ← PublicIdentity.requireFact (through.first.obj = a.ids.callback) "different registered callback"
  let ⟨_, delivery⟩ ← checkAt 256 (view r) (value r) a.ids s
  return ⟨_, ⟨verified a b ids through obj same (a.resume.trans hit) delivery⟩⟩

def historiesEq : SyntaxMatch.MatchEq Histories
  | (a, b), (c, e) => do
    let ⟨first⟩ ← DecisionPrefix.historyEq a c
    let ⟨second⟩ ← DecisionPrefix.historyEq b e
    return ⟨first ▸ second ▸ rfl⟩

def check {initial existing mode input sources excluded attempts}
    {run : Selection initial existing mode} {failed scan enabled} {plan : Plan run scan enabled}
    {tree actual output}
    (files : Installed (input := input) sources excluded attempts run failed plan tree actual output)
    (family : MachineFamily.Checked initial.installed plan.names.state.layout.installed) :
    Except String (PLift (Checked initial.installed output plan.names.state.startupDisplay)) := do
  let ⟨external⟩ ← PublicIdentity.requireFact (worldFunction spec.decideName = none) "primitive decision"
  let route := DecisionPrefix.Dispatch.decide (s := spec) rfl external 241
  let source := (← initial.originalLink).link
  let installed ← plan.names.state.layout.link
  let target : CheckedLink output World.probe [] := files.target.symm ▸ installed
  let one (r : Reply) := branch route source target plan.names.state.startupDisplay r
    (SelectorBindings.transfer files (family.before (host r) _ 256)).1
  let ⟨h, ⟨all⟩⟩ ← ReplyTree.uniform historiesEq
    (Verified initial.installed output plan.names.state.startupDisplay) one [.grant, .deny, .refuse]
  return ⟨h, fun r => all r (by cases r <;> simp)⟩

end EsmSplit.Approaches.Operations.DecisionSequence

end
