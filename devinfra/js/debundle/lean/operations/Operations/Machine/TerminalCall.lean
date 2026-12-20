module

public import Operations.Machine.Sites
public import EsmSplit.CoreJS.TerminalCall
import EsmSplit.CoreJS.KeyLookup

@[expose] public section

namespace EsmSplit.Approaches.Operations.MachineTerminalCall

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink

variable {p q : Program}

/-- Capture keeps the result of the actual scope lookup, including shadowing. -/
private theorem original {env : Env} {names : List Name} {x : Name} {a : Addr}
    (found : (env.capture names).vars.lookup x = some a) : env.vars.lookup x = some a := by
  have mem := lookup_mem found
  simp only [Env.capture, List.mem_filterMap, Option.map_eq_some_iff, Prod.mk.injEq] at mem
  obtain ⟨_, _, _, hit, rfl, rfl⟩ := mem
  exact hit

private theorem operand {env : Env} {names : List Name} {x : Name} {v : Val} {s : State World.probe}
    (ready : linkedValue s (env.capture names) x = some v) (w : World) (d : Display) (id : Nat) :
    let start := {linkState w d s with region := id + 1}
    readVar env x start = .ok v start := by
  apply read_linked
  unfold linkedValue at *
  cases found : (env.capture names).vars.lookup x with
  | none => simp [found] at ready
  | some a =>
    rw [found] at ready
    rw [original found]
    exact ready

def cut (w : World) (d : Display) (n : Nat) (s : State World.probe) (site : TerminalCall) (f : Name) :
    MachineSites.Cut w n .lexical :=
  ⟨f, site.callee, site.argument, {linkState w d s with region := site.id + 1}, site.result, []⟩

private theorem reached (link : CheckedLink p World.probe []) (root : link.ready.region = 0)
    {site : TerminalCall} {x f arg : Name} {env : Env}
    (row : executableUnits link = [(site.id, .decl .const x (.call (.var f) [.var arg]), env)])
    (fn : linkedValue link.ready env f = some site.callee)
    (input : linkedValue link.ready env arg = some site.argument)
    (dest : env.vars.lookup x = some site.result) (w : World) (d : Display) (n : Nat) :
    MachineSites.Reached p d (cut w d n link.ready site f) := by
  change captureUnits (OrderedMachine.active link) = _ at row
  cases active : OrderedMachine.active link with
  | nil => simp [active, captureUnits] at row
  | cons u tail =>
    obtain ⟨id, stmt, scope⟩ := u
    simp only [active, captureUnits, List.map_cons, List.cons.injEq, Prod.mk.injEq,
      List.map_eq_nil_iff] at row
    obtain ⟨⟨rfl, rfl, rfl⟩, rfl⟩ := row
    let found : MachineSites.Found n (OrderedMachine.active (link.forWorld w d))
        (linkState w d link.ready) .lexical :=
      ⟨cut w d n link.ready site f, [], site.id, scope, x, arg, linkState w d link.ready,
        {linkState w d link.ready with region := site.id + 1}, active, rfl, original dest,
        operand fn w d site.id, operand input w d site.id⟩
    exact .active (link.forWorld w d) root found

/-- One checked singleton on the source gives the actual machine boundary
on both full installations, for every display, world and extra budget.
No handler execution or second check of the target is needed. -/
theorem both (links : OrderedLinks p q) {link : CheckedLink p World.probe []} {site : TerminalCall}
    (checked : terminalCall? link = some site) (w : World) (d : Display) (n : Nat) :
    ∃ f, let c := cut w d n link.ready site f
      MachineSites.Reached p d c ∧ MachineSites.Reached q d c := by
  obtain ⟨pair, ready, root, _, same, _⟩ := links
  rw [OrderedMachine.unique link pair.before] at checked ⊢
  have rows : executableUnits pair.before = executableUnits pair.after := OrderedRegion.sameUnits_capture same
  unfold terminalCall? at checked
  rw [ite_eq_left root] at checked
  split at checked <;> try contradiction
  next u row =>
    unfold directInitializer? at checked
    split at checked <;> try contradiction
    next id x f arg env =>
      split at checked <;> try contradiction
      next callee value result fn input dest =>
        split at checked <;> try contradiction
        cases checked
        refine ⟨f, reached pair.before root row fn input dest w d n, ?_⟩
        rw [rows] at row
        rw [ready] at root fn input ⊢
        exact reached pair.after root row fn input dest w d n

end EsmSplit.Approaches.Operations.MachineTerminalCall

end
