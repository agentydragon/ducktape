module

public import Operations.Machine.CallBoundary
public import EsmSplit.CoreJS.Equivalence.StateMatch

@[expose] public section

namespace EsmSplit.Approaches.Operations.MachinePublication

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink MachineCallBoundary

variable {p q : Program} {w : World} {d : Display} {n : Nat} {chain : Bool}

/-- Only the outer calls are instrumented. A saved object is returned
under both policies; a scalar may instead be raised after its effects. -/
def saving (v : Val) := v matches .obj _

def dispatch (raises : Bool) (fuel : Nat) : Call w := fun callee receiver args => do
  let result ← Machine.call fuel callee receiver args
  let saved := saving result
  modifyState fun s => { s with out := s.out.push (if saved then "saved" else "called") }
  if raises && !saved then throwVal result else pure result

def instrument (raises : Bool) (a : MachineCallBoundary.Request w) : M w Val :=
  dispatch raises (a.spare + 3) a.callee .undef a.args

def prior (chain : Bool) : Array String := if chain then #["saved"] else #[]

def log (chain : Bool) := (prior chain).push "called"

/-- The second call must consume the very callback returned by the
first. Its reached state and suffix come from the machine's assignment. -/
inductive Route (p : Program) (d : Display) (n : Nat) :
    (chain : Bool) → {units : List LinkedUnit} → {s : State w} → Segment n units s → Prop where
  | direct (first : Cut p w d n) (args : first.request.args = []) :
      Route p d n false first.segment
  | saved (first : Cut p w d n)
      (step : Next first.segment (instrument false first.request))
      (also : instrument true first.request first.request.state = .ok step.value step.returned)
      (args : step.later.request.args = [step.value])
      (event : step.returned.out = #["saved"]) :
      Route p d n true step.later

/-- One actual return supplies the state used to construct both outcomes. -/
structure Run (p : Program) (w : World) (d : Display) (n : Nat) (chain : Bool) (v : Val) where
  units : List LinkedUnit
  start : State w
  site : Segment n units start
  reached : Route p d n chain site
  written : State w
  result : site.request.dispatch site.request.state = .ok v written
  scalar : saving v = false
  history : written.out = prior chain

variable {v : Val}

def Run.called (r : Run p w d n chain v) : State w :=
  { r.written with out := r.written.out.push "called" }

def Run.before (r : Run p w d n chain v) (raises : Bool) :=
  r.site.resume (instrument raises r.site.request)

def Run.ending (r : Run p w d n chain v) (raises : Bool) :=
  MachineSites.checkpoint (n+2) (r.before raises)

theorem Run.event (r : Run p w d n chain v) : r.called.out = log chain := by
  simp only [called, log, r.history]

theorem Run.reply (r : Run p w d n chain v) (raises : Bool) :
    instrument raises r.site.request r.site.request.state =
      if raises then .throw v r.called else .ok v r.called := by
  have ran := r.result
  unfold MachineCallBoundary.Request.dispatch at ran
  simp only [instrument, dispatch, M.bind_apply, ran, modifyState, r.scalar]
  cases raises <;> rfl

theorem Run.raised (r : Run p w d n chain v) :
    r.ending true = .throw v r.called := by
  unfold ending before
  simp only [Segment.resume, M.bind_apply, r.reply]
  rfl

theorem Run.returned (r : Run p w d n chain v) :
    r.before false = r.site.resume (fun _ => .ok v r.called) := by
  simp only [before, Segment.resume, M.bind_apply, r.reply]
  rfl

def complete {units : List LinkedUnit} {s : State w} (site : Segment n units s)
    (route : Route p d n chain site) (v : Val) :
    Except String (Run p w d n chain v) := do
  let .isTrue scalar := (inferInstance : Decidable (saving v = false))
    | throw "expected a scalar callback result"
  match ran : site.request.dispatch site.request.state with
  | .ok value written =>
    if eq : value = v then
      let .isTrue events := (inferInstance : Decidable (written.out = prior chain))
        | throw "unexpected pre-publication output"
      return ⟨units, s, site, route, written, by rw [ran, eq], scalar, events⟩
    throw "unexpected callback result"
  | _ => throw "callback did not return"

theorem savedBoth (a : MachineCallBoundary.Request w) {value : Val} {t : State w}
    (done : instrument false a a.state = .ok value t) (obj : saving value = true) :
    instrument true a a.state = .ok value t := by
  simp only [instrument, dispatch, M.bind_apply, modifyState] at done ⊢
  cases h : Machine.call (a.spare + 3) a.callee .undef a.args a.state <;>
    rw [h] at done
  all_goals try contradiction
  case ok v s =>
    have result : v = value := (Res.ok.inj done).1
    subst v
    cases value <;> simp [saving] at obj
    exact done

def locate (link : CheckedLink p w d) (n : Nat) (chain : Bool) (v : Val) :
    Except String (Run p w d n chain v) := do
  let some count := (OrderedMachine.active link).findIdx? (fun u =>
      u.stmt matches .decl .const _ (.call _ _))
    | throw "missing publication call"
  let first ← findCall link n count
  if h : chain = false then
    let .isTrue noArgs := (inferInstance : Decidable (first.request.args = []))
      | throw "unexpected direct arguments"
    let r ← complete first.segment (.direct first noArgs) v
    return h.symm ▸ r
  else
    have yes : chain = true := by cases chain <;> simp_all
    let step ← first.segment.next (instrument false first.request) 0
    let .isTrue saved := (inferInstance : Decidable
      (saving step.value = true ∧ step.later.request.args = [step.value] ∧ step.returned.out = #["saved"]))
      | throw "lost saved callback or first event"
    let r ← complete step.later (.saved first step (savedBoth first.request step.ok saved.1)
      saved.2.1 saved.2.2) v
    return yes.symm ▸ r

/-- Check the normal continuation on both layouts before any job runs.
Equal pre-drain states need only one drain. The throw never enters it. -/
structure Certificate (p q : Program) (w : World) (d : Display) (n : Nat)
    (chain : Bool) (v : Val) where
  source : Run p w d n chain v
  target : Run q w d n chain v
  same : source.written = target.written
  resumed : source.before false = target.before false
  final : State w
  normal : source.ending false = .ok () final
  events : final.out = log chain

def check [DecidableEq w.σ] (l : CheckedLink p w d) (r : CheckedLink q w d)
    (n : Nat) (chain : Bool) (v : Val) : Except String (Certificate p q w d n chain v) := do
  let a ← locate l n chain v
  let b ← locate r n chain v
  let some ⟨same⟩ := StateMatch.state a.written b.written | throw "different callback writes"
  match left : a.before false, right : b.before false with
  | .ok () s, .ok () t =>
    let some ⟨eq⟩ := StateMatch.state s t | throw "different synchronous endings"
    match done : MachineSites.checkpoint (n+2) (.ok () s) with
    | .ok () final =>
      let .isTrue events := (inferInstance : Decidable (final.out = log chain))
        | throw "unexpected final log"
      return ⟨a, b, same, by rw [left, right, eq], final,
        by unfold Run.ending; rw [left, done], events⟩
    | _ => throw "publication drain did not complete"
  | _, _ => throw "publication suffix did not finish"

def Certificate.state (c : Certificate p q w d n chain v) (raises : Bool) :=
  if raises then c.source.called else c.final

/-- Joint result: the chosen policy determines a single exit and full
state on both links. This includes the host, log and every public read. -/
theorem Certificate.outcomes (c : Certificate p q w d n chain v) (raises : Bool) :
    let t := c.state raises
    let result : Res w Unit := if raises then .throw v t else .ok () t
    c.source.ending raises = result ∧ c.target.ending raises = result ∧ t.out = log chain := by
  cases raises with
  | false =>
    refine ⟨c.normal, ?_, c.events⟩
    exact (congrArg (MachineSites.checkpoint (n+2)) c.resumed.symm).trans c.normal
  | true =>
    refine ⟨c.source.raised, ?_, c.source.event⟩
    have same : c.target.called = c.source.called := by unfold Run.called; rw [c.same]
    exact c.target.raised.trans (congrArg (Res.throw v) same)

end EsmSplit.Approaches.Operations.MachinePublication

end
