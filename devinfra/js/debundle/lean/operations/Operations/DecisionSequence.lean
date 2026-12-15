module

public import Operations.AwaitDelivery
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

def view (r : Reply) : Projection (host r) where
  answered := fun | .answered k => some k | _ => none
  reported := fun | .reported k n => some (k, .num n) | _ => none

def error : Reply → Option Val
  | .refuse => some (.str spec.refusal)
  | _ => none

def value : Reply → Val
  | .deny => .num 2
  | _ => .num spec.argument

variable {p q : Program} {d : Display} {r : Reply} {i : Ids}

private theorem dispatch (external : worldFunction spec.decideName = none) (n : Nat) (a : State (host r)) :
    Machine.call true (n + 3) (.host spec.decideName) .undef [.num spec.argument] a =
      Machine.converse true (n + 2) hostCode [] (decision spec) a := by
  have untyped : spec.decideName.startsWith "get TypedArray.prototype." = false :=
    String.startsWith_string_eq_false_iff.mpr (by decide)
  have fallback : hostAnswers a spec.decideName .undef [.num spec.argument] = false := by
    simp only [hostAnswers, untyped, worldArgs, external]
    rfl
  rw [Machine.call] <;> try decide
  change (if hostAnswers a spec.decideName .undef [.num spec.argument] then
    hostCall spec.decideName .undef [.num spec.argument]
    else Machine.converse true (n + 2) hostCode [] (decision spec)) a = _
  rw [fallback]
  rfl

def answer (r : Reply) (res : Res (host r) Val) :
    Except String { t // res = DecisionWorld.result spec r t } :=
  match r, res with
  | .grant, .ok (.bool true) t => .ok ⟨t, rfl⟩
  | .deny, .ok (.bool false) t => .ok ⟨t, rfl⟩
  | .refuse, .throw (.str reason) t =>
    if h : reason = spec.refusal then .ok ⟨t, by rw [h]; rfl⟩ else .error "wrong refusal"
  | _, _ => .error "missing host answer"

/-- The registration and decision are consecutive host initializers with
one intervening statement (the async observer). The slot, callback and
pending reaction must be the ones later recovered at the exit. -/
structure Sites (p : Program) (d : Display) (r : Reply) (i : Ids) where
  external : worldFunction spec.decideName = none
  register : MachineSites.Cursor p (host r) d 241
  decide : MachineSites.Cursor p (host r) d 241
  registered : State (host r)
  sent : register.cut.callee = .host spec.registerName ∧ register.cut.argument = .obj i.callback
  returned : register.cut.production = .ok .undef registered
  next : register.next 1 = .ok decide
  request : decide.cut.callee = .host spec.decideName ∧ decide.cut.argument = .num spec.argument
  phase : decide.cut.atCall.world.state = Phase.registered i.slot
  pending : decide.cut.atCall.jobs.toList = [job i.handler]
  answered : State (host r)
  produced : decide.cut.production = DecisionWorld.result spec r answered
  completed : answered.world.state = Phase.answered i.slot

def Sites.Invoked (a : Sites p d r i) : Prop :=
  ∃ t, Machine.call true 242 (.obj i.callback) .undef [.num spec.argument]
    (atPhase a.decide.cut.atCall (.calling i.slot)) = .ok (.num spec.argument) t ∧
    t.world.state = Phase.calling i.slot ∧ atPhase t (.answered i.slot) = a.answered

/-- Invert the actual decision call, including on a host refusal. -/
theorem Sites.invoked (a : Sites p d r i)
    (held : PublicIdentity.Held a.decide.cut.atCall i.slot i.callback) : a.Invoked := by
  have run := a.produced
  unfold MachineSites.Cut.production at run
  rw [a.request.1, a.request.2, dispatch a.external] at run
  obtain ⟨addr, t, saved, called⟩ := (decision_iff 241 (by decide) a.phase a.completed).mp run
  have same := held.1
  simp only [fromW, saved, Res.ok.injEq, Val.obj.injEq, and_true] at same
  exact ⟨t, same ▸ called⟩

def Sites.boundaries (a : Sites p d r i) (s : State (host r)) : PublicIdentity.Boundaries (host r) :=
  ⟨a.registered, a.decide.cut.atCall, s⟩

def sites (link : CheckedLink p (host r) d) (i : Ids) : Except String (Sites p d r i) := do
  let ⟨external⟩ ← PublicIdentity.requireFact (worldFunction spec.decideName = none) "primitive decision"
  let start := (unitsOf link.linked).findIdx fun u => match u.stmt with
    | .decl .const "registered" _ => true
    | _ => false
  let a ← MachineSites.first link 241 start
  let ⟨sent⟩ ← a.cut.expect (.host spec.registerName) (.obj i.callback)
  match returned : a.cut.production with
  | .ok .undef t =>
    match next : a.next 1 with
    | .ok b =>
      let ⟨request⟩ ← b.cut.expect (.host spec.decideName) (.num spec.argument)
      let ⟨phase⟩ ← PublicIdentity.requireFact (b.cut.atCall.world.state = Phase.registered i.slot)
        "decision lost registration"
      let ⟨pending⟩ ← PublicIdentity.requireFact (b.cut.atCall.jobs.toList = [job i.handler])
        "observer not pending at decision"
      let ⟨u, produced⟩ ← answer r b.cut.production
      let ⟨completed⟩ ← PublicIdentity.requireFact (u.world.state = Phase.answered i.slot)
        "decision did not answer on the registered slot"
      return ⟨external, a, b, t, sent, returned, next, request, phase, pending, u, produced, completed⟩
    | .error why => throw why
  | _ => throw "registration did not return undefined"

/-- Shared machine states: the installed program returns before draining
on refusal, and otherwise returns the state reached by the observer. -/
def Verified (p q : Program) (d : Display) (r : Reply) : Prop :=
  ∃ i s t, Linked (host r) p i ∧ Linked (host r) q i ∧
    Delivered 256 (view r) (value r) i s t ∧
    (∀ program ∈ [p, q], beforeJobs (host r) d 256 program = ending (error r) s s ∧
      Machine.runProgram true (host r) d 256 program = ending (error r) s t) ∧
    ∃ (a : Sites p d r i) (b : Sites q d r i),
      a.Invoked ∧ b.Invoked ∧
      ∀ u ∈ [a.registered, b.registered, a.decide.cut.atCall, b.decide.cut.atCall, s],
        PublicIdentity.Held u i.slot i.callback

theorem verified {left : CheckedLink p (host r) d} {right : CheckedLink q (host r) d}
    {s t : State (host r)}
    (a : Sites p d r i) (b : Sites q d r i)
    (through : PublicIdentity.Through left right "send" "current" i.slot (a.boundaries s) (b.boundaries s))
    (obj : through.first.obj = i.callback)
    (original : Linked (host r) p i) (installed : Linked (host r) q i)
    (same : beforeJobs (host r) d 256 p = beforeJobs (host r) d 256 q)
    (hit : beforeJobs (host r) d 256 p = ending (error r) s s)
    (delivery : Delivered 256 (view r) (value r) i s t) :
    Verified p q d r := by
  refine ⟨i, s, t, original, installed, delivery, ?_, a, b, ?_⟩
  · have target := same.symm.trans hit
    simp only [List.forall_mem_cons, List.not_mem_nil, false_implies, implies_true, and_true]
    exact ⟨⟨hit, delivery.machine hit⟩, target, delivery.machine target⟩
  · have held := through.continuity
    rw [obj] at held
    refine ⟨a.invoked (held _ (by simp [Sites.boundaries])),
      b.invoked (held _ (by simp [Sites.boundaries])), ?_⟩
    exact fun u mem => held u (by simpa [Sites.boundaries] using mem)

/-- Only the source is evaluated to completion. On the installed side
we inspect the link and execute through the decision call, without
resuming its suffix or draining any jobs. -/
def branch (p q : Program) (d : Display) (r : Reply)
    (same : beforeJobs (host r) d 256 p = beforeJobs (host r) d 256 q) :
    Except String (PLift (Verified p q d r)) := do
  let ⟨s, hit⟩ ← AwaitDelivery.checkpoint (beforeJobs (host r) d 256 p) (error r)
  let ⟨i, original⟩ ← linkedIds p (view r) s
  let ⟨j, installed⟩ ← linkedIds q (view r) s
  let ⟨ids⟩ ← PublicIdentity.requireFact (j = i) "different installed cells"
  let left := (← checkLink p).forWorld (host r) d
  let right := (← checkLink q).forWorld (host r) d
  let a ← sites left i
  let b ← sites right i
  let through ← PublicIdentity.checkThrough left right "send" "current" i.slot (a.boundaries s) (b.boundaries s)
  let ⟨obj⟩ ← PublicIdentity.requireFact (through.first.obj = i.callback) "different registered callback"
  let ⟨_, delivery⟩ ← checkAt 256 (view r) (value r) i s
  return ⟨verified a b through obj original (ids ▸ installed) same hit delivery⟩

def check {initial existing mode input sources excluded attempts}
    {run : Selection initial existing mode} {failed scan enabled} {plan : Plan run scan enabled}
    {tree actual output} (staged : Staged (input := input) sources excluded attempts run failed plan tree actual)
    (full : input.standIns = [])
    (read : (actual >>= (LinkedInput.installTemplates · plan.names.state.templates)) = .ok output)
    (family : MachineFamily.Checked initial.installed plan.names.state.layout.installed) :
    Except String (PLift (∀ r, Verified initial.installed output plan.names.state.startupDisplay r)) := do
  let one (r : Reply) := branch initial.installed output plan.names.state.startupDisplay r
    (SelectorBindings.transfer staged full read (family.before (host r) _ 248)).1
  let ⟨grant⟩ ← one .grant
  let ⟨deny⟩ ← one .deny
  let ⟨refuse⟩ ← one .refuse
  return ⟨by intro r; cases r <;> assumption⟩

end EsmSplit.Approaches.Operations.DecisionSequence

end
