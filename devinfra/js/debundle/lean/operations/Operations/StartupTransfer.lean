module

public import Operations.SuspendExchange
public import EsmSplit.CoreJS.MachineShared

@[expose] public section

namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.LinkedBehavior OrderedMachine

variable {w : World} {p q : Program} {d : Display} {fuel : Nat} {ps : List HostPromise}

private theorem sharedEnd (l : CheckedLink p w d) {s : State w}
    (hit : Machine.runUnits .shared fuel (unitsOf l.linked) l.ready = .ok () s) :
    Ends w d p (.ok () s) ∧ Machine.runUnits true fuel (unitsOf l.linked) l.ready = .ok () s := by
  have both (mode : Bool) : Machine.runUnits mode fuel (unitsOf l.linked) l.ready = .ok () s := by
    rcases Machine.sharedUnits mode fuel (unitsOf l.linked) l.ready with h | h
    · rw [hit] at h
      contradiction
    · exact h.symm.trans hit
  refine ⟨?_, both true⟩
  have normal : Machine.runProgram false w d fuel p = .ok () s := by
    simp only [Machine.runProgram, M.bind_apply, l.equation, both false]
  rcases Machine.runProgram_sound w d fuel p with h | ⟨k, hk⟩
  · rw [normal] at h
    contradiction
  · exact ⟨k, (hk k (Nat.le_refl _)).trans normal, by simp⟩

/-- Both schedules ran only common steps. Their existing preservation
proof therefore identifies the entire state entering the FIFO drain. -/
theorem sharedStartup {strength : Strength}
    (holds : strength.Holds (HostPromise.Worlds ps) p q) (hw : HostPromise.Worlds ps w)
    (l : CheckedLink p w d) (r : CheckedLink q w d) {s t : State w}
    (left : Machine.runUnits .shared fuel (unitsOf l.linked) l.ready = .ok () s)
    (right : Machine.runUnits .shared fuel (unitsOf r.linked) r.ready = .ok () t) :
    Machine.runProgram true w d fuel p = Machine.runProgram true w d fuel q := by
  obtain ⟨hn, hl⟩ := sharedEnd l left
  obtain ⟨hm, hr⟩ := sharedEnd r right
  have same := ((holds.preserves.1 w hw d s).mp hn).unique hm
  have eq : s = t := (Res.ok.inj same).2
  simp only [Machine.runProgram, M.bind_apply, l.equation, r.equation, hl, hr, eq]

/-- A syntactic transfer works in every world, even when the run suspends.
For an exchange check exactly through the last reordered executable unit. -/
def transferSchedule (ps : List HostPromise) (l : CheckedLink p w d)
    (r : CheckedLink q w d) (n : Nat) :
    Option (PLift (Machine.runProgram true w d (n+8) p = Machine.runProgram true w d (n+8) q)) := do
  let us := active l
  let vs := active r
  let count := (us.zip vs).zipIdx.foldl (fun k ((a,b),i) => if a.id == b.id then k else i+1) 0
  if count == 0 then
    let checked ← (checkMoveSchedule ps p q).toOption
    let .isTrue ok := (inferInstance : Decidable (compatible (active l) (active r) = true)) | none
    return ⟨ordered checked.orderedLinks l r ok n⟩
  else
    let c ← (SuspendExchange.check p q count n).toOption
    return ⟨by
      have hit := c.beforeDrain w d
      unfold SuspendExchange.startup at hit
      simp only [Machine.runProgram, M.bind_apply, (c.pair.before.forWorld w d).equation,
        (c.pair.after.forWorld w d).equation, hit]⟩

def checkMachineTransfer {strength : Strength}
    (holds : strength.Holds (HostPromise.Worlds ps) p q) (hw : HostPromise.Worlds ps w)
    (l : CheckedLink p w d) (r : CheckedLink q w d) (n : Nat) :
    Except String (PLift (Machine.runProgram true w d (n+8) p = Machine.runProgram true w d (n+8) q)) := do
  if let some proof := transferSchedule ps l r n then return proof
  match left : Machine.runUnits .shared (n+8) (unitsOf l.linked) l.ready with
  | .ok () _ =>
    match right : Machine.runUnits .shared (n+8) (unitsOf r.linked) r.ready with
    | .ok () _ => return ⟨sharedStartup holds hw l r left right⟩
    | _ => throw "cannot transfer startup: candidate leaves the shared machine fragment"
  | _ => throw "cannot transfer startup: source leaves the shared machine fragment"

/-- Transfer the completed reference run to the actual installed candidate.
The schedule proof alone does not establish equality after suspension. -/
def checkStartup {strength : Strength}
    (completed : StartupCompletes ps p d w referenceFuel)
    (holds : strength.Holds (HostPromise.Worlds ps) p q)
    (_exact : strength = .allOutcomes) :
    Except String (PLift (MatchedStartup ps p q d)) := do
  let l := (← checkLink p).forWorld w d
  let r := (← checkLink q).forWorld w d
  let ⟨same⟩ ← checkMachineTransfer holds completed.1 l r (referenceFuel - 8)
  return ⟨completed.transfer same⟩

/-- Check a supplied admitted world, including the jobs it schedules. -/
def checkWorldStartup {strength : Strength} (d : Display)
    (holds : strength.Holds (HostPromise.Worlds ps) p q)
    (hw : HostPromise.Worlds ps w) :
    Except String (PLift (MatchedStartup ps p q d)) := do
  let l := (← checkLink p).forWorld w d
  let r := (← checkLink q).forWorld w d
  let ⟨same⟩ ← checkMachineTransfer holds hw l r (referenceFuel - 8)
  match hit : Machine.runProgram true w d referenceFuel p with
  | .ok () final => return ⟨⟨w, referenceFuel, final, hw, hit, same.symm.trans hit⟩⟩
  | _ => throw "machine startup did not complete normally"

end EsmSplit.Approaches.Operations

end
