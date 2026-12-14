module

public import Operations.GraphRetainedReplyReadback

@[expose] public section

namespace EsmSplit.Approaches.Operations.RetainedAlias

open CoreJS CoreJS.HoistedFunctionLink CoreJS.LinkedBehavior

variable {w : World}

/-- Resolve the actual handed slot again after startup. Read the same
public cell before and after delivery, including on a callback throw. -/
def later (slot : Nat) (cell : Addr) (fuel : Nat) (args : List Val) :
    M w (Val × Except Val Val × Val) := do
  let before ← readCell cell
  let callback ← fromW (.handle slot)
  let result ← attempt (callFn fuel callback .undef args)
  let after ← readCell cell
  return (before, result, after)

def observe (p : Program) (display : Display) (fuel slot : Nat) (cell : Addr)
    (budget : Nat) (args : List Val) : Option (Res w (Val × Except Val Val × Val)) :=
  match runProgram w display fuel p with
  | .ok () s | .throw _ s => some (later slot cell budget args s)
  | _ => none

/-- The public name denotes the original address. Startup ends in the
specified state and the next delivery starts there, with its own budget. -/
def Continues (p : Program) (display : Display) (fuel slot : Nat)
    (owner name : String) (cell : Addr) (exit : Except Val Unit) (final : State w) : Prop :=
  (∃ link : CheckedLink p World.probe [], ∃ table,
    EntryExports.resolve owner link.linked = .ok table ∧ (name, cell) ∈ table) ∧
  runProgram w display fuel p = (match exit with
    | .ok () => .ok () final
    | .error err => .throw err final) ∧
  ∀ budget args, observe p display fuel slot cell budget args = some (later slot cell budget args final)

/-- The same slot and alias serve every finite retained reply, including
reentry. Only returning replies run the remaining units. -/
def Transfer (source output : Program) (display : Display) (owner name : String)
    (cell : Addr) (n : Nat) (site : TerminalCall) (rest : List LinkedUnit)
    (s : State w) (host : String) (a : Addr) (o : Obj) : Prop :=
    ∃ slot handed, toW (.obj a) s = .ok (.handle slot) handed ∧ CallbackHandle.Holds handed slot a o ∧
      let reply := RetainedReply slot (n + 1) (.host host (.prim .undef) [.handle slot] false) handed
      let both := fun exit (final : State w) =>
        Continues source display (n + 4) slot owner name cell exit final ∧
        Continues output display (n + 4) slot owner name cell exit final
      (∀ v next, reply (.ok v) next →
        let start := { next.assign site.result v with region := 0 }
        (cell ≠ site.result → start.cellAt cell = next.cellAt cell) ∧
        (∀ t, runUnits (n + 4) rest start = .ok () t → both (.ok ()) t) ∧
        (∀ e t, runUnits (n + 4) rest start = .throw e t → both (.error e) t)) ∧
      (∀ e next, reply (.error e) next → both (.error e) next)

/-- Alias preservation needs the reply contract, independent of how the
two calls were matched. -/
theorem ofReplies {state : GraphState} {actual : Except String Program}
    (checked : state.Readback false actual)
    {output : Program}
    (installed : (actual >>= (LinkedInput.installTemplates · state.templates)) = .ok output)
    (pair : CheckedProbePair state.installed output)
    {original : CoreJS.Module} (member : original ∈ state.before.modules)
    {cells : EntryExports.Bindings}
    (resolved : EntryExports.resolve original.name pair.before.linked = .ok cells)
    {name : String} {cell : Addr} (found : (name, cell) ∈ cells)
    {n : Nat} {site : TerminalCall} {rest : List LinkedUnit} {s : State w}
    {host : String} {a : Addr} {o : Obj}
    (replies : RetainedReplyTransfer (source := state.installed) (candidate := output)
      state.startupDisplay n site rest s host a o) :
    Transfer state.installed output state.startupDisplay original.name name cell n site rest s host a o := by
  have same := Except.ok.inj (installed.symm.trans checked.installed)
  subst output
  obtain ⟨published, target, perm⟩ :=
    state.layout.publicExports pair.before pair.after original member cells resolved
  obtain ⟨slot, handed, sent, held, normal, abrupt⟩ := replies
  have lift {p : Program} (link : CheckedLink p World.probe []) {table : EntryExports.Bindings}
      (resolve : EntryExports.resolve original.name link.linked = .ok table)
      (binding : (name, cell) ∈ table) (exit : Except Val Unit) (final : State w)
      (run : runProgram w state.startupDisplay (n + 4) p = (match exit with
        | .ok () => .ok () final
        | .error err => .throw err final)) :
      Continues p state.startupDisplay (n + 4) slot original.name name cell exit final := by
    refine ⟨⟨link, table, resolve, binding⟩, run, ?_⟩
    intro budget args
    unfold observe
    rw [run]
    cases exit <;> rfl
  refine ⟨slot, handed, sent, held, ?_, ?_⟩
  · intro v next reply
    obtain ⟨_, _, other, done, raised⟩ := normal v next reply
    refine ⟨other cell, ?_, ?_⟩
    · intro t ran
      obtain ⟨l, r⟩ := done t ran
      exact ⟨lift pair.before resolved found (.ok ()) t l,
        lift pair.after target (perm.mem_iff.mp found) (.ok ()) t r⟩
    · intro e t ran
      obtain ⟨l, r⟩ := raised e t ran
      exact ⟨lift pair.before resolved found (.error e) t l,
        lift pair.after target (perm.mem_iff.mp found) (.error e) t r⟩
  · intro e next reply
    obtain ⟨l, r⟩ := abrupt e next reply
    exact ⟨lift pair.before resolved found (.error e) next l,
      lift pair.after target (perm.mem_iff.mp found) (.error e) next r⟩

/-- Ordered strict readback at an already reached call. -/
theorem transfer {state : GraphState} {actual : Except String Program}
    (checked : state.Readback false actual)
    {output : Program}
    (installed : (actual >>= (LinkedInput.installTemplates · state.templates)) = .ok output)
    (ordered : OrderedLinks state.installed output)
    (pair : CheckedProbePair state.installed output)
    {original : CoreJS.Module} (member : original ∈ state.before.modules)
    {cells : EntryExports.Bindings}
    (resolved : EntryExports.resolve original.name pair.before.linked = .ok cells)
    {name : String} {cell : Addr} (found : (name, cell) ∈ cells)
    {n : Nat} {site : TerminalCall} {rest : List LinkedUnit} {s : State w}
    {host : String} {a : Addr} {o : Obj}
    (hit : Reaches state.installed state.startupDisplay callFn (n + 2) site.id
      (site.withRest callFn n rest) s)
    (callee : site.callee = .host host) (arg : site.argument = .obj a)
    (route : hostFallback s host a) (allocated : s.objAt a = some o) :
    Transfer state.installed output state.startupDisplay original.name name cell n site rest s host a o :=
  ofReplies checked installed pair member resolved found
    (ordered.retainedReplies hit callee arg route allocated)

end EsmSplit.Approaches.Operations.RetainedAlias

end
