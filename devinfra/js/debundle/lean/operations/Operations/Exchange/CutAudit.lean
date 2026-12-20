module

public import Operations.Graph.ExchangeRetainedReply
public import Operations.PrefixOutcomes

@[expose] public section

namespace EsmSplit.Approaches.Operations.ExchangeCut

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink

private theorem splitAtCall {left tail pre rest : List LinkedUnit} {u : LinkedUnit}
    (outside : u.id ∉ left.map LinkedUnit.id)
    (cut : left ++ tail = pre ++ u :: rest) :
    ∃ middle, pre = left ++ middle ∧ tail = middle ++ u :: rest := by
  induction left generalizing pre with
  | nil => exact ⟨pre, rfl, cut⟩
  | cons x xs ih =>
    cases pre with
    | nil =>
      have h : x = u := (List.cons.inj cut).1
      exact False.elim (outside (by simp [h]))
    | cons y ys =>
      obtain ⟨rfl, cut'⟩ := List.cons.inj cut
      obtain ⟨mid, rfl, eq⟩ := ih (fun h => outside (List.mem_cons_of_mem _ h)) cut'
      exact ⟨mid, rfl, eq⟩

/-- A source witness fixes the declaration ID and machine cut before the
host replies. An abrupt prefix cannot furnish the successful run. -/
def Hit {w : World} {n : Nat} (p : Program) (d : Display) (id : Nat)
    (c : MachineSites.Cut w n .lexical) : Prop :=
  ∃ (l : CheckedLink p w d)
    (a : MachineSites.Found n (executableUnits l) l.ready .lexical),
    l.ready.region = 0 ∧ OrderedMachine.compatible (executableUnits l) (OrderedMachine.active l) = true ∧
    a.id = id ∧ a.cut = c

theorem Hit.reached {w : World} {n id : Nat} {p : Program} {d : Display}
    {c : MachineSites.Cut w n .lexical} (h : Hit p d id c) : MachineSites.Reached p d c := by
  obtain ⟨l,a,root,ok,_,rfl⟩ := h
  exact .captured l root ok a

theorem Checked.reaches {p q : Program} (proof : Checked p q)
    {w : World} {d : Display} {n id : Nat} {c : MachineSites.Cut w n .lexical}
    (outside : id ∉ proof.left.map LinkedUnit.id)
    (hit : Hit p d id c) : Hit q d id c := by
  obtain ⟨link, a, root, _, rfl, rfl⟩ := hit
  obtain rfl := OrderedMachine.unique link (proof.pair.before.forWorld w d)
  have cut := a.split
  change executableUnits proof.pair.before = _ at cut
  rw [proof.source] at cut
  obtain ⟨mid, pre, tail⟩ := splitAtCall outside cut
  have ran := a.ran
  change Machine.runUnits _ _ (linkState w d proof.pair.before.ready) = _ at ran
  rw [pre, MachineExchange.append, M.bind_apply, proof.runs w d (n+13), proof.ready] at ran
  let b : MachineSites.Found n (executableUnits proof.pair.after)
      (linkState w d proof.pair.after.ready) .lexical :=
    { a with
      pre := proof.right ++ mid
      split := by rw [proof.target, tail, List.append_assoc]
      ran := by rw [MachineExchange.append, M.bind_apply]; exact ran }
  refine ⟨proof.pair.after.forWorld w d, b, ?_, proof.afterScope, rfl, rfl⟩
  change (linkState w d proof.pair.after.ready).region = 0
  rw [← proof.ready]
  exact root

/-- One source call transfers every finite retained conversation. -/
theorem Checked.replies {state : GraphState} {actual : Except String Program}
    (proof : Checked state.installed state.layout.installed)
    {output : Program} (readback : state.CertifiedOutput actual output)
    {w : World} {n id : Nat} {c : MachineSites.Cut w n .lexical}
    {host : String} {a : Addr} {o : Obj}
    (outside : id ∉ proof.left.map LinkedUnit.id)
    (hit : Hit state.installed state.startupDisplay id c)
    (callee : c.callee = .host host) (arg : c.argument = .obj a)
    (route : hostFallback c.atCall host a) (allocated : c.atCall.objAt a = some o) :
    Nonempty (MachineDirectCall.Retained state.installed output state.startupDisplay c host a o) := by
  rw [readback.target]
  exact matchedReaches_retainedReplies hit.reached (proof.reaches outside hit).reached callee arg route allocated

end EsmSplit.Approaches.Operations.ExchangeCut

namespace EsmSplit.Approaches.Operations.PrefixOutcomes

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink

variable {p q : Program} {w : World} {d : Display} {n : Nat}

theorem reaches_iff (cut : ExchangeCut.Checked p q) {id : Nat} {c : MachineSites.Cut w n .lexical}
    (left : id ∉ cut.left.map LinkedUnit.id) (right : id ∉ cut.right.map LinkedUnit.id) :
    ExchangeCut.Hit p d id c ↔ ExchangeCut.Hit q d id c :=
  ⟨cut.reaches left, (reverse cut).reaches right⟩

end EsmSplit.Approaches.Operations.PrefixOutcomes

end
