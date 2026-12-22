module

public import Operations.Graph.Trace
public import Operations.Machine.RetainedReply

@[expose] public section

namespace EsmSplit.Approaches.Operations.RetainedAlias

open CoreJS CoreJS.HoistedFunctionLink CoreJS.LinkedBehavior

variable {w : World}

/-- Resolve the actual handed slot again after startup. Read the same
public cell before and after delivery, including on a callback throw. -/
def deliver (call : Call w) (slot : Nat) (cell : Addr) (args : List Val) :
    M w (Val × Except Val Val × Val) := do
  let before ← readCell cell
  let callback ← fromW (.handle slot)
  let result ← attempt (call callback .undef args)
  let after ← readCell cell
  return (before, result, after)

def afterStartup (startup : Res w Unit) (call : Call w) (slot : Nat) (cell : Addr) (args : List Val) :
    Option (Res w (Val × Except Val Val × Val)) :=
  match startup with
  | .ok () s | .throw _ s => some (deliver call slot cell args s)
  | _ => none

def ending (exit : Except Val Unit) (final : State w) : Res w Unit :=
  match exit with
  | .ok () => .ok () final
  | .error err => .throw err final

/-- The public name denotes the original address. Startup ends in the
specified state and the next delivery starts there, with its own budget. -/
def Continues (p : Program) (startup : Res w Unit) (slot : Nat)
    (owner name : String) (cell : Addr) (exit : Except Val Unit) (final : State w) : Prop :=
  (∃ link : CheckedLink p World.probe [], ∃ table,
    EntryExports.resolve owner link.linked = .ok table ∧ (name, cell) ∈ table) ∧
  startup = ending exit final ∧
  ∀ budget args, afterStartup startup (Machine.call budget) slot cell args =
    some (deliver (Machine.call budget) slot cell args final)

/-- Once both installed programs reach the same exit and state, any later
delivery through the checked slot gives the same before/after reads,
callback completion and successor state at each independent budget. -/
theorem Continues.sameDelivery {p q : Program} {left right : Res w Unit} {slot : Nat}
    {owner name : String} {cell : Addr} {exit : Except Val Unit} {final : State w}
    (l : Continues p left slot owner name cell exit final)
    (r : Continues q right slot owner name cell exit final) (budget : Nat) (args : List Val) :
    afterStartup left (Machine.call budget) slot cell args =
      afterStartup right (Machine.call budget) slot cell args :=
  (l.2.2 budget args).trans (r.2.2 budget args).symm

private theorem lift {p : Program} {owner name : String} {cell : Addr}
    {startup : Res w Unit} {slot : Nat}
    (link : CheckedLink p World.probe []) {table : EntryExports.Bindings}
    (resolve : EntryExports.resolve owner link.linked = .ok table) (binding : (name, cell) ∈ table)
    (exit : Except Val Unit) (final : State w) (run : startup = ending exit final) :
    Continues p startup slot owner name cell exit final := by
  refine ⟨⟨link, table, resolve, binding⟩, run, ?_⟩
  intro budget args
  rw [run]
  cases exit <;> rfl

/-- Keep the checked slot after a machine startup, even when the host
propagates an exception. If it returns, observe the store after the suffix
and job checkpoint, including an exception raised there. -/
theorem ofMachineReplies {state : GraphState} {actual : Except String Program} {output : Program}
    (checked : state.CertifiedOutput actual output)
    (pair : CheckedProbePair state.installed output)
    {original : CoreJS.Module} (member : original ∈ state.before.modules)
    {cells : EntryExports.Bindings}
    (resolved : EntryExports.resolve original.name pair.before.linked = .ok cells)
    {name : String} {cell : Addr} (found : (name, cell) ∈ cells)
    {n : Nat} {c : MachineSites.Cut w n .lexical} {host : String} {a : Addr} {o : Obj}
    (replies : MachineDirectCall.Retained state.installed output state.startupDisplay c host a o) :
    let reply := MachineReply replies.slot (n+4)
      (.host host (.prim .undef) [.handle replies.slot] false) replies.handed
    let continues := fun p exit final => Continues p
      (Machine.runProgram w state.startupDisplay (n+15) p) replies.slot original.name name cell exit final
    let both := fun exit final => continues state.installed exit final ∧ continues output exit final
    (∀ v next, reply (.ok v) next →
      (cell ≠ c.result → (c.after v next).cellAt cell = next.cellAt cell) ∧
      ∀ exit final, MachineSites.checkpoint (n+15) (Machine.runUnits (n+15) c.rest (c.after v next)) =
        ending exit final → both exit final) ∧
    (∀ e next, reply (.error e) next → both (.error e) next) := by
  have same := checked.target
  subst output
  obtain ⟨published, target, perm⟩ :=
    state.layout.publicExports pair.before pair.after original member cells resolved
  intro reply continues both
  constructor
  · intro v next steps
    obtain ⟨_, preserved, left, right⟩ := replies.normal v next steps
    refine ⟨preserved cell, ?_⟩
    intro exit final done
    exact ⟨lift pair.before resolved found exit final (left.trans done),
      lift pair.after target (perm.mem_iff.mp found) exit final (right.trans done)⟩
  · intro e next steps
    obtain ⟨left, right⟩ := replies.thrown e next steps
    exact ⟨lift pair.before resolved found (.error e) next left,
      lift pair.after target (perm.mem_iff.mp found) (.error e) next right⟩

end EsmSplit.Approaches.Operations.RetainedAlias

end
