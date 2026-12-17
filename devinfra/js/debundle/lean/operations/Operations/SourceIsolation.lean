module

public import Operations.LiveClosureSource
public import EsmSplit.CoreJS.RegionLocal

public section

namespace EsmSplit.Approaches.Operations.SourceEvidenceReplay

open CoreJS ModuleFiles LiveClosureSource

variable {W : World} {p : CallableReceiver.Plan} {tree : Readback}

/-- A private row can be replaced before or after this call. Check the stored
graph as well as all three call inputs; a visible capture can expose a hidden
binding even when the callee address itself is outside the row. -/
def isolated (s : State W) (r : Nat) (callee this : Val) (args : List Val) : Bool :=
  let allowed := fun node : HeapNode => node.addr.region != r
  r != 0 && s.region != r && accessOk s [] allowed &&
    callee.nodes.all allowed && this.nodes.all allowed && args.all fun v => v.nodes.all allowed

abbrev Outside (r : Nat) (node : HeapNode) := node.addr.region ≠ r

/-- Supply a reachability proof for the particular operation being run.
A proof for every possible machine call is unnecessary. -/
theorem isolated_frame_of {s : State W} {r callee this args} {m : M W Val}
    (ok : isolated s r callee this args)
    (framed : Away r (fun _ => False) (Outside r) → r ≠ 0 →
      SafeVal (Outside r) callee → SafeVal (Outside r) this →
      (∀ v ∈ args, SafeVal (Outside r) v) →
      ReachFrame (fun _ => True) r (fun _ => False) [] (Outside r) (SafeVal (Outside r)) m) :
    FramesAt r (fun _ => False) m s := by
  simp only [isolated, Bool.and_eq_true, bne_iff_ne, List.all_eq_true] at ok
  obtain ⟨⟨⟨⟨⟨root, region⟩, graph⟩, hc⟩, ht⟩, ha⟩ := ok
  have access := accessOk_sound graph
  simp only [bne_iff_ne] at access
  have away : Away r (fun _ => False) (Outside r) :=
    ⟨fun _ h => h, fun _ _ h => h⟩
  exact (framed away root hc ht ha).framesAt s access ⟨region, trivial⟩

/-- At positive fuel this exact callee and an object receiver select the
source read. The frame also covers stale displays and refused receivers. -/
theorem intrinsic_frame {s : State W} {r addr args} (view : View p tree) (n : Nat)
    (ok : isolated s r (.obj functionToString) (.obj addr) args) :
    FramesAt r (fun _ => False) (dispatchWith view (n + 1) (.obj functionToString) (.obj addr) args) s := by
  apply isolated_frame_of ok
  intro away _ hc ht _
  simp only [dispatchWith, ↓reduceIte]
  exact read_frame view away hc ht

/-- Advance an already evaluated write across a successful call.
All checks are on the incoming graph and call inputs. An abrupt call does
not license a speculative write. -/
def canAdvance (s : State W) (a : Addr) (callee this : Val) (args : List Val) : Bool :=
  writableAt s a && isolated s a.region callee this args

private theorem write_ready {s : State W} {a : Addr} (ready : Writable s a) (v : Val) :
    writeCell a v s = .ok () (s.assign a v) := by
  obtain ⟨old, found⟩ := ready
  simp only [writeCell, M.bind_apply, getState, found]
  rfl

theorem advance_write_of (a : Addr) (v callee this : Val) (args : List Val) (m : M W Val)
    (framed : ∀ {s : State W}, isolated s a.region callee this args → FramesAt a.region (fun _ => False) m s) :
    CommuteOn (fun s : State W => canAdvance s a callee this args) m (writeCell a v) := by
  intro s ok t final result _ ran wrote
  simp only [canAdvance, Bool.and_eq_true] at ok
  obtain ⟨ready, outside⟩ := ok
  have frame := framed outside
  have keep := frame.preserves
  rw [ran] at keep
  change Preserves a.region (fun _ => False) s t at keep
  have before := writable_of_writableAt ready
  have after := keep.writable a before
  rw [write_ready after] at wrote
  cases wrote
  refine ⟨s.assign a v, write_ready before v, ?_⟩
  have replace := frame.replace (s.heap[a.region]?.getD #[])
    ((s.cells[a.region]?.getD #[]).modify a.index fun b => { b with value := some v })
  rw [ran] at replace
  have put (u : State W) (h : Preserves a.region (fun _ => False) s u) :
      u.put a.region (s.heap[a.region]?.getD #[])
        ((s.cells[a.region]?.getD #[]).modify a.index fun b => { b with value := some v }) =
        u.assign a v := by
    simp only [State.put, State.assign, ← h.heap, ← h.cells, set!_same rfl]
    rw [modify_eq_set! _ _ _ #[]]
  simpa only [Res.put, put s (Preserves.refl _ _ _), put t keep] using replace

theorem advance_intrinsic (view : View p tree) (n : Nat) (a : Addr) (v : Val) (addr : Addr) (args : List Val) :
    CommuteOn (fun s : State W => canAdvance s a (.obj functionToString) (.obj addr) args)
      (dispatchWith view (n + 1) (.obj functionToString) (.obj addr) args) (writeCell a v) :=
  advance_write_of a v (.obj functionToString) (.obj addr) args _ (fun ok => intrinsic_frame view n ok)

/-- Record the complete reply under any replacement of the private row.
The certificate can contain a stop. Only a normal result allows a swap. -/
abbrev PrivateResult (s : State W) (r : Nat) (m : M W Val) :=
  { result : Res W Val // m s = result ∧ result.Preserves r (fun _ => False) s ∧
    ∀ H C, m (s.put r H C) = result.put r H C }

def privateCallWith? (s : State W) (r : Nat) (callee this : Val) (args : List Val) (m : M W Val)
    (framed : isolated s r callee this args → FramesAt r (fun _ => False) m s) :
    Option (PrivateResult s r m) :=
  if ok : isolated s r callee this args then
    let frame := framed ok
    some ⟨m s, rfl, frame.preserves, frame.replace⟩
  else none

theorem privateCallWith_isSome (s : State W) (r : Nat) (callee this : Val) (args : List Val) (m : M W Val)
    (framed : isolated s r callee this args → FramesAt r (fun _ => False) m s) :
    (privateCallWith? s r callee this args m framed).isSome = isolated s r callee this args := by
  unfold privateCallWith?
  split <;> simp_all

/-- Read at one tick plus the spare budget. -/
def privateIntrinsic? (view : View p tree) (n : Nat) (s : State W) (r : Nat) (addr : Addr)
    (args : List Val) :
    Option (PrivateResult s r (dispatchWith view (n + 1) (.obj functionToString) (.obj addr) args)) :=
  privateCallWith? s r (.obj functionToString) (.obj addr) args _ (intrinsic_frame view n)

end EsmSplit.Approaches.Operations.SourceEvidenceReplay

end
