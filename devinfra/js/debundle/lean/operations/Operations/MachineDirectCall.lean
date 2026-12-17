module

public import Operations.MachineSites
public import EsmSplit.CoreJS.ExternalCall
public import EsmSplit.CoreJS.StateMatch

@[expose] public section

namespace EsmSplit.Approaches.Operations.MachineDirectCall

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink

variable {p q : Program} {w : World} {d : Display} {n : Nat} {c : MachineSites.Cut w n .lexical}

/-- The two links can carry different scopes in the suffix. Require the
same machine resumption for every outcome, including its returned state. -/
def Reached (p : Program) (d : Display) (c : MachineSites.Cut w n .lexical) : Prop :=
  ∃ rest, MachineSites.Reached p d ({c with rest} : MachineSites.Cut w n .lexical) ∧
    ∀ r, c.resume r = ({c with rest} : MachineSites.Cut w n .lexical).resume r

theorem Reached.before (hit : Reached p d c) :
    beforeJobs w d (n+15) p = c.resume c.production := by
  obtain ⟨rest, actual, same⟩ := hit
  rw [actual.before]
  exact (same c.production).symm

def ofFound (link : CheckedLink p w d) (root : link.ready.region = 0)
    (found : MachineSites.Found n (OrderedMachine.active link) link.ready .lexical) :
    Except String { c : MachineSites.Cut w n .lexical // MachineSites.Reached p d c } := do
  let .isTrue _ := (inferInstance : Decidable (found.cut.atCall.cellAt found.cut.result = some ⟨none, false⟩))
    | throw "expected an uninitialized const"
  return ⟨found.cut, .active link root found⟩

def locate (link : CheckedLink p w d) (n count : Nat) :
    Except String { c : MachineSites.Cut w n .lexical // MachineSites.Reached p d c } := do
  let .isTrue root := (inferInstance : Decidable (link.ready.region = 0)) | throw "not at root"
  ofFound link root (← MachineSites.locate n count (OrderedMachine.active link) link.ready .lexical)

def afterPrefix (link : CheckedLink p w d) (n count : Nat) (s : State w)
    (ran : Machine.runUnits (n+15) ((OrderedMachine.active link).take count) link.ready = .ok () s) :
    Except String { c : MachineSites.Cut w n .lexical // MachineSites.Reached p d c } := do
  let .isTrue root := (inferInstance : Decidable (link.ready.region = 0)) | throw "not at root"
  let found ← MachineSites.locate n 0 ((OrderedMachine.active link).drop count) s .lexical
  ofFound link root (found.prepend (List.take_append_drop count _).symm ran)

/-- Check the live operands, destination and complete state, then prove
that every reply runs equivalent suffixes. -/
def compareCuts [DecidableEq w.σ] (a b : MachineSites.Cut w n .lexical)
    (right : MachineSites.Reached q d b) : Except String (PLift (Reached q d a)) := do
  let .isTrue agree := (inferInstance : Decidable (a.operation = b.operation ∧ a.callee = b.callee ∧
    a.argument = b.argument ∧ a.result = b.result)) | throw "different direct call"
  let some ⟨state⟩ := StateMatch.state a.atCall b.atCall | throw "different call state"
  let ⟨suffix⟩ ← MachineExchange.checkOrdered a.rest b.rest
  have aligned : ({a with rest := b.rest} : MachineSites.Cut w n .lexical) = b := by
    rcases agree with ⟨op, fn, arg, result⟩
    cases a
    cases b
    simp only at op fn arg result state ⊢
    rw [op, fn, arg, result, state]
  have target : MachineSites.Reached q d ({a with rest := b.rest} : MachineSites.Cut w n .lexical) := by
    rw [aligned]
    exact right
  return ⟨b.rest, target, by
    intro r
    cases r <;> try rfl
    exact congrFun (suffix.runs w (n+13)) _⟩

/-- Replay both prefixes on their own links. -/
def shared (pair : CheckedProbePair p q) (w : World) [DecidableEq w.σ] (d : Display) (n count : Nat) :
    Except String { c : MachineSites.Cut w n .lexical // Reached p d c ∧ Reached q d c } := do
  let ⟨a, left⟩ ← locate (pair.before.forWorld w d) n count
  let ⟨b, right⟩ ← locate (pair.after.forWorld w d) n count
  let ⟨target⟩ ← compareCuts a b right
  return ⟨a, ⟨a.rest, left, fun _ => rfl⟩, target⟩

/-- Resolve both actual call sites after one successful machine prefix.
A stopped prefix cannot supply either cursor. -/
def cursorsAfter (pair : CheckedProbePair p q) (w : World) (d : Display) (n count : Nat)
    (same : MachineExchange.EqualRuns ((OrderedMachine.active pair.before).take count)
      ((OrderedMachine.active pair.after).take count)) :
    Except String (MachineSites.Cursor p w d n .lexical × MachineSites.Cursor q w d n .lexical) := do
  let some ⟨ready⟩ := StateMatch.probe pair.before.ready pair.after.ready | throw "different link states"
  let before := pair.before.forWorld w d
  let after := pair.after.forWorld w d
  match ran : Machine.runUnits (n+15) ((OrderedMachine.active before).take count) before.ready with
  | .ok () s =>
    have target : Machine.runUnits (n+15) ((OrderedMachine.active after).take count) after.ready = .ok () s := by
      change Machine.runUnits (n+15) ((OrderedMachine.active pair.after).take count)
        (linkState w d pair.after.ready) = _
      rw [← ready, ← same w (n+13)]
      exact ran
    let ⟨a, left⟩ ← afterPrefix before n count s ran
    let ⟨b, right⟩ ← afterPrefix after n count s target
    return (⟨a, left⟩, ⟨b, right⟩)
  | _ => throw "incomplete machine prefix"

/-- Run only the source prefix. Transfer its successful state through
the checked exchange, then resolve both call sites and check every
resumption. Equality at a stopped prefix cannot establish a call. -/
def sharedAfter (pair : CheckedProbePair p q) (w : World) [DecidableEq w.σ] (d : Display) (n count : Nat)
    (same : MachineExchange.EqualRuns ((OrderedMachine.active pair.before).take count)
      ((OrderedMachine.active pair.after).take count)) :
    Except String { c : MachineSites.Cut w n .lexical // Reached p d c ∧ Reached q d c } := do
  let (a, b) ← cursorsAfter pair w d n count same
  let ⟨hit⟩ ← compareCuts a.cut b.cut b.reached
  return ⟨a.cut, ⟨a.cut.rest, a.reached, fun _ => rfl⟩, hit⟩

/-- After resolving the operands, dispatch spends one tick before the
host sees the handed state. The remaining budget depends on the callee form. -/
theorem dispatch {kind : MachineSites.Kind} {c : MachineSites.Cut w n kind}
    {op : String} {a : Addr} {slot : Nat} {t : State w}
    (callee : c.callee = .host op) (arg : c.argument = .obj a)
    (route : hostFallback c.atCall op a) (sent : toW (.obj a) c.atCall = .ok (.handle slot) t) :
    c.production = Machine.converse (kind.spare n + 2) hostCode []
      (.host op (.prim .undef) [.handle slot] false) t := by
  change Machine.call (kind.dispatch n) c.callee .undef [c.argument] c.atCall = _
  rw [callee, arg, ExternalCall.machine route (kind.spare n + 2)]
  simp only [show (toW .undef : M w WVal) = pure (.prim .undef) from rfl,
    List.mapM_cons, List.mapM_nil, bind_assoc, pure_bind]
  erw [M.bind_apply, sent]

end EsmSplit.Approaches.Operations.MachineDirectCall

end
