module

public import Operations.Reply.Tree
public import Operations.RetainedDelivery
public import EsmSplit.CoreJS.ExternalCall

@[expose] public section

namespace EsmSplit.Approaches.Operations.CallbackDelivery

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink ProtocolBranching ReplyTree

variable {w : World} {p q : Program} {d : Display} {n : Nat} {k : BindingSpec}
  {spec : Protocol} {c : Cursor p q w d n spec}

structure Handoff (k : BindingSpec) (c : Cursor p q w d n spec) where
  argument : spec.arguments = [.obj k.callback]
  fallback : hostFallback c.atCall spec.operation k.callback
  obj : Obj
  captured : k.captures obj
  handed : State w
  sent : toW (.obj k.callback) c.atCall = .ok (.handle k.slot) handed
  held : CallbackHandle.Holds handed k.slot k.callback obj

def handoff (k : BindingSpec) (c : Cursor p q w d n spec) : Except String (Handoff k c) := do
  let .isTrue arg := (inferInstance : Decidable (spec.arguments = [.obj k.callback]))
    | throw "different callback argument"
  let .isTrue host := (inferInstance : Decidable (hostFallback c.atCall spec.operation k.callback = true))
    | throw "expected an external call"
  let ⟨obj, handed, ⟨captured, sent, held⟩⟩ ← k.handoff c.atCall
  return ⟨arg, host, obj, captured, handed, sent, held⟩

/-- Use the handle selected at the reached request. The lexical call
spends one tick before entering the conversation. -/
theorem Handoff.dispatch (h : Handoff k c) :
    Machine.call (MachineSites.Kind.lexical.dispatch n) (.host spec.operation)
      spec.receiver spec.arguments c.atCall =
    Machine.converse (n+4) hostCode [] (.host spec.operation (.prim .undef) [.handle k.slot] false) h.handed := by
  rw [c.left.receiver, h.argument]
  exact ExternalCall.machine_one h.fallback h.sent (n+4)

/-- The first request uses one conversation tick. The callback must
still occupy the handed slot and retain the checked capture on return. -/
abbrev Handoff.First (h : Handoff k c) :=
  DeliveryFor machineRequest k h.obj (n+3)
    (.host spec.operation (.prim .undef) [.handle k.slot] false) h.handed

def Handoff.deliver (h : Handoff k c) : Except String h.First :=
  deliverFor machineRequest k h.obj (n+3)
    (.host spec.operation (.prim .undef) [.handle k.slot] false) h.handed h.held

/-- The remainder of this conversation must explain the host's final
reply and its successor state, starting from the actual callback report. -/
abbrev Handoff.Tail (h : Handoff k c) (e : h.First) (r : Reply) (t : State w) :=
  MachineReply k.slot (n+3) e.event e.after
    (match r with | .returned v => .ok v | .raised reason => .error reason) t

/-- The first callback can return or throw. The host decides how to
answer after seeing its report, possibly delivering more callbacks. -/
theorem Handoff.handles (h : Handoff k c) (e : h.First) {r : Reply} {t : State w}
    (tail : h.Tail e r t) :
    Handles c.toRequest r t := by
  unfold Handles
  rw [h.dispatch]
  cases r <;> exact MachineReply.converse (e.prepend tail)

/-- The host may catch a callback exception. Its return initializes the
same destination on both links. Each link still runs its own suffix. -/
theorem Handoff.returned (h : Handoff k c) (e : h.First) {v : Val} {t : State w}
    (tail : MachineReply k.slot (n+3) e.event e.after (.ok v) t) :
    Handles c.toRequest (.returned v) t ∧
    let start := c.site.after v t
    start = c.other.after v t ∧ start.jobs = t.jobs ∧ start.world = t.world ∧
    start.cellAt c.site.result = (t.cellAt c.site.result).map (fun b => { b with value := some v }) ∧
    beforeJobs w d (n+15) p = Machine.runUnits (n+15) c.site.rest start ∧
    beforeJobs w d (n+15) q = Machine.runUnits (n+15) c.other.rest start := by
  have ran := h.handles e (r := .returned v) tail
  have same : c.site.after v t = c.other.after v t := by
    simp only [MachineSites.Cut.after, c.result]
  obtain ⟨jobs, world, cell, left⟩ := c.source.returned (v := v) (t := t) (ran.production c.left)
  have right := (c.target.returned (v := v) (t := t) (ran.production c.right)).2.2.2
  rw [← same] at right
  exact ⟨ran, same, jobs, world, cell, left, right⟩

/-- On a rethrow neither initializer writes its result nor drains jobs.
The captured write and the original callback survive the host response. -/
theorem Handoff.rethrow (h : Handoff k c) (e : h.First) {reason : Primitive} {t : State w}
    (reported : e.event = .threw (.prim reason))
    (host : talk (.threw (.prim reason)) e.after = .ok (.throw (.prim reason)) t) :
    t.cellAt k.cell = some ⟨some e.value, true⟩ ∧ CallbackHandle.Holds t k.slot k.callback h.obj ∧
    (beforeJobs w d (n+15) p = .throw reason.val t ∧ Machine.runProgram w d (n+15) p = .throw reason.val t) ∧
    (beforeJobs w d (n+15) q = .throw reason.val t ∧ Machine.runProgram w d (n+15) q = .throw reason.val t) := by
  obtain ⟨reply, written, held⟩ := DeliveryFor.rethrow e reported host
  have ran : Handles c.toRequest (.raised reason.val) t := by
    unfold Handles
    rw [h.dispatch]
    exact MachineReply.converse reply
  exact ⟨written, held, c.source.thrown (ran.production c.left), c.target.thrown (ran.production c.right)⟩

/-- Check a concrete branch at the actual successor, before and after
the job checkpoint. This does not certify other allowed host replies. -/
def Handoff.check [DecidableEq w.σ] (h : Handoff k c) (e : h.First) (r : Reply) {t : State w}
    (tail : h.Tail e r t) :
    Except String (PLift (r ∈ spec.allowed ∧ Handles c.toRequest r t ∧
      InteractiveCall.SameEnd (beforeJobs w d (n+15) p) (beforeJobs w d (n+15) q) ∧
      InteractiveCall.SameEnd (Machine.runProgram w d (n+15) p) (Machine.runProgram w d (n+15) q))) := do
  let .isTrue allowed := (inferInstance : Decidable (r ∈ spec.allowed)) | throw "unlisted host reply"
  let ⟨checked⟩ ← checkReplies c.toRequest t [r]
  have both := checked r (by simp)
  have ran := h.handles e (r := r) tail
  return ⟨allowed, ran, by
    rw [c.source.before, c.target.before, ran.production c.left, ran.production c.right]
    exact both.1, by
    rw [ran.runs.1, ran.runs.2]
    exact both.2⟩

end EsmSplit.Approaches.Operations.CallbackDelivery

end
