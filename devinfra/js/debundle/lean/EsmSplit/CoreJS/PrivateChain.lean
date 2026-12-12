module

public import EsmSplit.CoreJS.PrivateCall
public import EsmSplit.CoreJS.PrivatePrefix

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
    refine ⟨kept.trans hidden, fun b mem => PrivateFrame.publicCell ?_ mem _⟩
    first | exact safe.2 | exact safe

end CoreJS.HoistedFunctionLink.PrivateChain

end
