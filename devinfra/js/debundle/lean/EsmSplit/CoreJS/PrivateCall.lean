module

public import EsmSplit.CoreJS.EvaluatorFrame
public import EsmSplit.CoreJS.OpenCall
public import EsmSplit.CoreJS.CellFootprint
public import EsmSplit.CoreJS.PrivateFrame

@[expose] public section

namespace CoreJS.HoistedFunctionLink.PrivateCall

variable {w : World} {s : State w} {a : Addr} {c : OpenCall w}

def outside (r : Nat) (node : HeapNode) : Bool :=
  node.addr.region != r

/-- Exclude the entire row containing the changed cell. All other rows,
including intrinsic objects, must be closed under stored references. The
world's handed objects and the supplied public bindings are explicit roots. -/
def isolated (s : State w) (a : Addr) (roots : List (Option Addr)) (c : OpenCall w) : Bool :=
  a.region != 0 && s.region != a.region && accessOk s roots (outside a.region) &&
    c.callee.nodes.all (outside a.region) && c.args.all fun v => v.nodes.all (outside a.region)

abbrev Visible (r : Nat) := Unprotected r (fun _ => False)

private theorem outside_iff (r : Nat) (node : HeapNode) :
    outside r node = true ↔ Visible r node := by
  cases node <;> simp [outside, HeapNode.addr, Visible, Unprotected]

private theorem framed {roots} (ok : isolated s a roots c) (n : Nat) :
    Access roots (Visible a.region) s ∧ s.region ≠ a.region ∧
    ReachFrame (fun _ => True) a.region (fun _ => False) roots (Visible a.region)
      (SafeVal (Visible a.region)) (callFn n c.callee .undef c.args : M w Val) := by
  simp only [isolated, Bool.and_eq_true, bne_iff_ne, List.all_eq_true, outside_iff] at ok
  obtain ⟨⟨⟨⟨root, region⟩, access⟩, callee⟩, args⟩ := ok
  have closed := accessOk_sound access
  simp only [outside_iff] at closed
  have frames := evaluatorFrames w root (R := fun _ => False) (fun _ _ h => h) n
  exact ⟨closed, region, frames.call roots _ _ _ callee (by simp [SafeVal, Val.nodes]) args⟩

/-- Replay exactly one value change, retaining every other cell and object
in the row. Preservation is needed to do this in the *reply* state too. -/
private theorem put_assign (s t : State w) (a : Addr) (v : Val)
    (keep : Preserves a.region (fun _ => False) s t) :
    t.put a.region (s.heap[a.region]?.getD #[])
      ((s.cells[a.region]?.getD #[]).modify a.index fun b => { b with value := some v }) =
      t.assign a v := by
  simp only [State.put, State.assign, ← keep.heap, ← keep.cells, set!_same rfl]
  rw [modify_eq_set! _ _ _ #[]]

/-- The common evaluator step for terminal and nonterminal calls. -/
private theorem replayCall {roots} (ok : isolated s a roots c) (v : Val) (n : Nat) :
    let call := callFn n c.callee .undef c.args
    call (s.assign a v) = PrivateFrame.replay a v (call s) ∧
    (call s).Accessible roots (Visible a.region) (SafeVal (Visible a.region)) ∧
    (call s).StateOutcome (fun t => t.cellAt a = s.cellAt a) := by
  obtain ⟨access, region, frame⟩ := framed ok n
  have same := frame.replace s (s.heap[a.region]?.getD #[])
    ((s.cells[a.region]?.getD #[]).modify a.index fun b => { b with value := some v })
    access ⟨region, trivial⟩
  rw [put_assign s s a v (Preserves.refl _ _ _)] at same
  have keep := frame.preserves s access ⟨region, trivial⟩
  have safe := frame.accessible s access ⟨region, trivial⟩
  dsimp only
  refine ⟨?_, safe, ?_⟩
  · rw [same]
    cases h : callFn n c.callee .undef c.args s <;> rw [h] at keep
    all_goals first | rfl | exact congrArg _ (put_assign s _ a v keep)
  · exact keep.mapState fun t preserved => by simp only [State.cellAt, preserved.cells]

/-- Match both normal and abrupt replies, retaining all host and reentrant
effects. Stops are not witnesses of either kind of reply. -/
theorem replies {roots} (ok : isolated s a roots c) (v : Val) (n : Nat) :
    let call := callFn n c.callee .undef c.args
    let matchesReply := fun (reply : Val → State w → Res w Val) =>
      ∀ value t, call (s.assign a v) = reply value t ↔
        ∃ u, call s = reply value u ∧ t = u.assign a v ∧
          u.cellAt a = s.cellAt a ∧ SafeVal (Visible a.region) value ∧ Access roots (Visible a.region) u
    matchesReply Res.ok ∧ matchesReply Res.throw := by
  obtain ⟨same, safe, keep⟩ := replayCall ok v n
  dsimp only
  rw [same]
  cases h : callFn n c.callee .undef c.args s <;>
    simp only [h, Res.StateOutcome, Res.Accessible] at keep safe
  all_goals simp [PrivateFrame.replay]
  all_goals
    intro value t
    constructor
    · rintro ⟨rfl, rfl⟩
      exact ⟨_, ⟨rfl, rfl⟩, rfl, keep, safe⟩
    · rintro ⟨_, ⟨rfl, rfl⟩, rfl, _⟩
      exact ⟨rfl, rfl⟩

/-- At the last initializer there is no remaining user code. Initializing
its public result commutes with the change to the inaccessible cell. -/
theorem terminal {p q : Program} {display : Display} {n : Nat} {site : TerminalCall}
    {roots : List (Option Addr)} {v : Val}
    (left : Reaches p display callFn n site.id site.pending s)
    (right : Reaches q display callFn n site.id site.pending (s.assign a v))
    (ok : isolated s a (some site.result :: roots) site.pending) :
    let reply := callFn n site.callee .undef [site.argument] s
    let both := fun (outcome : State w → Res w Unit) t =>
      runProgram w display (n + 2) p = outcome t ∧
      runProgram w display (n + 2) q = outcome (t.assign a v)
    (∀ value t, reply = .ok value t →
      both (.ok ()) { t.assign site.result value with region := 0 }) ∧
    (∀ err t, reply = .throw err t → both (.throw err) t) := by
  obtain ⟨access, region, frame⟩ := framed ok n
  have different : site.result ≠ a := fun h =>
    (access.supplied site.result List.mem_cons_self).1 (congrArg Addr.region h)
  have keep := frame.preserves s access ⟨region, trivial⟩
  have safe := frame.accessible s access ⟨region, trivial⟩
  obtain ⟨normal, abrupt⟩ := replies ok v n
  dsimp only [TerminalCall.pending] at normal abrupt keep safe ⊢
  rw [left.runProgram, right.runProgram]
  constructor
  · intro value t h
    rw [h] at keep safe
    have other := (normal value (t.assign a v)).mpr
      ⟨t, h, rfl, by simp only [State.cellAt, (show Preserves _ _ _ _ from keep).cells], safe⟩
    simp only [OpenCall.invoke, M.bind_apply, TerminalCall.pending, h, other]
    refine ⟨rfl, ?_⟩
    change Res.ok () { (t.assign a v).assign site.result value with region := 0 } = _
    rw [State.assign_comm _ _ _ _ _ different.symm]
    rfl
  · intro err t h
    rw [h] at keep safe
    have other := (abrupt err (t.assign a v)).mpr
      ⟨t, h, rfl, by simp only [State.cellAt, (show Preserves _ _ _ _ from keep).cells], safe⟩
    simp [OpenCall.invoke, M.bind_apply, TerminalCall.pending, h, other]

/-- After a normal reply only the result binding is initialized before
running the captured suffix. Every other outcome bypasses the suffix. -/
theorem nonterminal {p q : Program} {display : Display} {n : Nat} {site : TerminalCall}
    {roots : List (Option Addr)} {v : Val} {rest : List LinkedUnit}
    (left : Reaches p display callFn (n + 2) site.id (site.withRest callFn n rest) s)
    (right : Reaches q display callFn (n + 2) site.id (site.withRest callFn n rest) (s.assign a v))
    (ok : isolated s a (some site.result :: roots) site.pending)
    (allowed : rest.all (PrivateFrame.permits a.region)) :
    let source := runProgram w display (n + 4) p
    runProgram w display (n + 4) q = PrivateFrame.replay a v source ∧
      source.Accessible (some site.result :: roots) (Visible a.region) (fun _ => True) ∧
      source.StateOutcome (fun t => t.cellAt a = s.cellAt a) := by
  have nz : a.region ≠ 0 := by
    simp only [isolated, Bool.and_eq_true, bne_iff_ne] at ok
    exact ok.1.1.1.1
  obtain ⟨access, _, _⟩ := framed ok (n + 2)
  have diff : a ≠ site.result := fun h =>
    (access.supplied site.result List.mem_cons_self).1 (congrArg Addr.region h.symm)
  obtain ⟨same, safe, kept⟩ := replayCall ok v (n + 2)
  dsimp only [TerminalCall.pending] at same
  dsimp only
  rw [left.runProgram, right.runProgram]
  simp only [TerminalCall.withRest, OpenCall.invoke, M.bind_apply, same]
  cases h : callFn (n + 2) site.callee .undef [site.argument] s <;>
    simp only [TerminalCall.pending, h, Res.StateOutcome, Res.Accessible] at safe kept
  case ok value t =>
    let after := { t.assign site.result value with region := 0 }
    have visible := (safe.2.assign site.result value safe.1).withRegion 0
    have suffix := PrivateFrame.suffix nz visible rest allowed v (n + 4)
    have original : after.cellAt a = s.cellAt a :=
      (State.cellAt_assign_other t site.result value a diff).trans kept
    simp only [DirectCallSchedule.run_callFn]
    change runUnits (n + 4) rest { (t.assign a v).assign site.result value with region := 0 } =
      PrivateFrame.replay a v (runUnits (n + 4) rest after) ∧ _
    rw [State.assign_comm _ _ _ _ _ diff, ← original]
    exact suffix
  all_goals exact ⟨rfl, safe, kept⟩

end CoreJS.HoistedFunctionLink.PrivateCall

end
