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

def locate (link : CheckedLink p w d) (n count : Nat) :
    Except String { c : MachineSites.Cut w n .lexical // MachineSites.Reached p d c } := do
  let .isTrue root := (inferInstance : Decidable (link.ready.region = 0)) | throw "not at root"
  let found ← MachineSites.locate n count (OrderedMachine.active link) link.ready .lexical
  let .isTrue _ := (inferInstance : Decidable (found.cut.atCall.cellAt found.cut.result = some ⟨none, false⟩))
    | throw "expected an uninitialized const"
  return ⟨found.cut, .active link root found⟩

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
