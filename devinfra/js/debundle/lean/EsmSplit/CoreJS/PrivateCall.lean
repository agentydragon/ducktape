module

public import EsmSplit.CoreJS.EvaluatorFrame
public import EsmSplit.CoreJS.OpenCall
public import EsmSplit.CoreJS.CellFootprint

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

/-- Match both normal and abrupt replies, retaining all host and reentrant
effects. Stops are not witnesses of either kind of reply. -/
theorem replies {roots} (ok : isolated s a roots c) (v : Val) (n : Nat) :
    let call := callFn n c.callee .undef c.args
    let matchesReply := fun (reply : Val → State w → Res w Val) =>
      ∀ value t, call (s.assign a v) = reply value t ↔
        ∃ u, call s = reply value u ∧ t = u.assign a v ∧
          u.cellAt a = s.cellAt a ∧ SafeVal (Visible a.region) value ∧ Access roots (Visible a.region) u
    matchesReply Res.ok ∧ matchesReply Res.throw := by
  obtain ⟨access, region, frame⟩ := framed ok n
  have same := frame.replace s (s.heap[a.region]?.getD #[])
    ((s.cells[a.region]?.getD #[]).modify a.index fun b => { b with value := some v })
    access ⟨region, trivial⟩
  rw [put_assign s s a v (Preserves.refl _ _ _)] at same
  have keep := frame.preserves s access ⟨region, trivial⟩
  have safe := frame.accessible s access ⟨region, trivial⟩
  dsimp only
  rw [same]
  cases h : callFn n c.callee .undef c.args s <;>
    simp only [h, Res.Preserves, Res.Accessible] at keep safe
  all_goals simp [Res.put]
  all_goals
    rw [put_assign s _ a v keep]
    intro value t
    constructor
    · rintro ⟨rfl, rfl⟩
      exact ⟨_, ⟨rfl, rfl⟩, rfl, by simp only [State.cellAt, keep.cells], safe⟩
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

end CoreJS.HoistedFunctionLink.PrivateCall

end
