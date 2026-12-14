module

public import EsmSplit.CoreJS.PrivateCall
public import EsmSplit.CoreJS.PrivatePrefix
public import EsmSplit.CoreJS.PrivateRoot

@[expose] public section

namespace CoreJS.HoistedFunctionLink.PrivateChain

open LinkedBehavior

variable {p q moved : Program} {l : CheckedLink p World.probe []} {r : CheckedLink q World.probe []}
  {mode : PrivatePrefix.Operand}

/-- Construct the dispatch state from the checked link, before asking
whether the callee and the continuation can observe the difference. -/
def eligible (e : PrivatePrefix.Evidence l r mode) (w : World) (display : Display)
    (roots : List (Option Addr)) : Bool :=
  let before := (linkState w display l.ready).assign e.cell (.bool false)
  PrivateCall.isolated { before with region := e.cut.site.id + 1 } e.cell
    (some e.cut.site.result :: roots) e.cut.site.pending &&
    e.cut.rest.all (PrivateFrame.permits e.cell.region)

/-- The right program also undergoes a checked move. Neither a run up
to the call nor a prediction of its reply is required. The replay fixes
the entire state except the one binding, even on a throwing suffix. -/
theorem runs (e : PrivatePrefix.Evidence l r mode) (move : OrderedLinks q moved)
    {w : World} {display : Display} {roots : List (Option Addr)}
    (ok : eligible e w display roots) (n : Nat) :
    let source := runProgram w display (mode.fuel n + 4) p
    runProgram w display (mode.fuel n + 4) moved = PrivateFrame.replay e.cell (.bool true) source ∧
    source.StateOutcome (fun t =>
      Access (some e.cut.site.result :: roots) (PrivateCall.Visible e.cell.region) t ∧
      t.cellAt e.cell = some ⟨some (.bool false), false⟩ ∧
      ∀ b, some b ∈ some e.cut.site.result :: roots →
        (t.assign e.cell (.bool true)).cellAt b = t.cellAt b) := by
  obtain ⟨left, right, hidden⟩ := e.pair w display n
  obtain ⟨guard, allowed⟩ := Bool.and_eq_true_iff.mp ok
  obtain ⟨same, safe, kept⟩ := PrivateCall.nonterminal left (move.openCall right) guard allowed
  refine ⟨same, ?_⟩
  cases h : runProgram w display (mode.fuel n + 4) p <;>
    simp only [h, Res.StateOutcome, Res.Accessible] at safe kept ⊢
  all_goals try trivial
  all_goals
    refine ⟨?_, kept.trans hidden, fun b mem => PrivateFrame.publicCell ?_ mem _⟩
  all_goals first | exact safe.2 | exact safe

structure Checked (e : PrivatePrefix.Evidence l r mode) (pair : CheckedProbePair p moved)
    (w : World) (display : Display) where
  publicRoots : PrivateRoot.Evidence pair e.cell
  isolated : eligible e w display publicRoots.roots

/-- Compare the original and final entry namespaces. The middle program
is used to certify the prefix and move, not to choose observable cells. -/
def check (e : PrivatePrefix.Evidence l r mode) (pair : CheckedProbePair p moved)
    (w : World) (display : Display) : Option (Checked e pair w display) := do
  let publicRoots ← PrivateRoot.check pair e.cell
  if ok : eligible e w display publicRoots.roots then
    some ⟨publicRoots, ok⟩
  else none

theorem Checked.exports {e : PrivatePrefix.Evidence l r mode} {pair : CheckedProbePair p moved}
    {w : World} {display : Display} (checked : Checked e pair w display)
    (move : OrderedLinks q moved) (n : Nat) :
    let source := runProgram w display (mode.fuel n + 4) p
    runProgram w display (mode.fuel n + 4) moved = PrivateFrame.replay e.cell (.bool true) source ∧
    ∃ xs ys, LinkedBehavior.exports w p = some xs ∧ LinkedBehavior.exports w moved = some ys ∧
      xs.Perm ys ∧ ∀ name b, (name, b) ∈ xs ∨ (name, b) ∈ ys →
        source.StateOutcome (fun t => (t.assign e.cell (.bool true)).cellAt b = t.cellAt b) := by
  obtain ⟨same, _⟩ := runs e move checked.isolated n
  obtain ⟨xs, ys, left, right, perm, cover⟩ := checked.publicRoots.coverage w
  refine ⟨same, xs, ys, left, right, perm, fun name b mem => ?_⟩
  have stable := (cover name b mem).2.2
  cases runProgram w display (mode.fuel n + 4) p <;> first | exact stable _ _ | trivial

/-- The frame supplies closure in each final state. No separate check of
the completed runs or assumption about their stored values is needed. -/
theorem Checked.graph {e : PrivatePrefix.Evidence l r mode} {pair : CheckedProbePair p moved}
    {w : World} {display : Display} (checked : Checked e pair w display)
    (move : OrderedLinks q moved) (n : Nat) :
    let source := runProgram w display (mode.fuel n + 4) p
    runProgram w display (mode.fuel n + 4) moved = PrivateFrame.replay e.cell (.bool true) source ∧
    source.StateOutcome (fun t => checked.publicRoots.SameGraph t (.bool true)) := by
  obtain ⟨same, kept⟩ := runs e move checked.isolated n
  refine ⟨same, ?_⟩
  have closed : ∀ t : State w, Access (some e.cut.site.result :: checked.publicRoots.roots)
      (PrivateCall.Visible e.cell.region) t → checked.publicRoots.closed t := by
    intro t access
    apply accessOk_iff.mpr
    have eq : (fun node : HeapNode => (node.addr.region != e.cell.region) = true) =
        PrivateCall.Visible e.cell.region := by
      funext node
      cases node <;> simp [HeapNode.addr, PrivateCall.Visible, Unprotected]
    rw [eq]
    exact access.withCells fun b mem => access.supplied b (List.mem_cons_of_mem _ mem)
  cases h : runProgram w display (mode.fuel n + 4) p <;>
    simp only [h, Res.StateOutcome] at kept ⊢
  all_goals first | trivial | exact checked.publicRoots.graph (closed _ kept.1) _

end CoreJS.HoistedFunctionLink.PrivateChain

end
