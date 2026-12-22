module

public import Operations.Callable.Origin
public import Operations.InputSlices
public import EsmSplit.CoreJS.KeyLookup
public import EsmSplit.CoreJS.Request.Call
public import EsmSplit.CoreJS.SuspendingFuel

public section

namespace EsmSplit.Approaches.Operations.LiveClosureSource

open CoreJS ModuleFiles

variable {plan : CallableReceiver.Plan} {tree : Readback}

/-- The only view usable by the dispatcher carries the entire bounded
input projection and its physical verification, including final display. -/
structure View (plan : CallableReceiver.Plan) (tree : Readback) where
  input : InputSlices plan plan.final.startupDisplay
  gate : CallablePromotion.ForView InputSlices.required plan tree input.entries

def check (p : CallableReceiver.Plan) (tree : Readback) : Except String (View p tree) := do
  let some input := InputSlices.derive? p | throw "no authenticated input slices"
  let ⟨gate⟩ ← InputSlices.checkRequired p tree input.entries
  return ⟨input, gate⟩

theorem View.coverage (v : View plan tree) :
    v.input.entries ≠ [] ∧ v.input.entries = InputSliceCheck.projection plan ∧
    CallablePromotion.Bounded v.input.entries ∧
    ∀ e ∈ InputSliceCheck.projection plan, CallablePromotion.Valid plan tree v.gate.physical e := by
  obtain ⟨nonempty, whole, valid⟩ := InputSlices.coverage v.gate
  exact ⟨nonempty, whole, v.gate.bounded, valid⟩

private def current {W : World} : M W Display := fun s => .ok s.display s

/-- [Function.prototype.toString](https://tc39.es/ecma262/#sec-function.prototype.tostring)
for a verified ordinary closure only. This read is after evaluation of the
receiver, method and arguments. No conversion to a host handle occurs. -/
def read {W : World} (view : View plan tree) (addr : Addr) : M W Val := do
  if (← current) != plan.final.startupDisplay then unknown "stale callable display"
  else
    let key ← CallableOrigin.lookup addr
    let some text := view.input.entries.lookup key | unknown "unverified ordinary callable source"
    return .str text

/-- Opt in only at an actual call of the intrinsic object. An override
uses the ordinary machine call even under the same property key. -/
@[expose] def dispatchWith {W : World} (view : View plan tree) (fuel : Nat) : Call W :=
  fun callee this args =>
    match fuel, callee, this with
    | _ + 1, .obj a, .obj addr =>
      if a = functionToString then read view addr else Machine.call fuel callee this args
    | _, _, _ => Machine.call fuel callee this args

abbrev dispatch (view : View plan tree) (fuel : Nat) : Call World.probe :=
  dispatchWith view fuel

variable (view : View plan tree)

/-- Every successful intrinsic answer came from the current method and receiver,
and returns both the exact authenticated text and the unmodified dispatch state. -/
theorem dispatch_exact {W : World} {n addr args v t} {s : State W}
    (ok : dispatchWith view (n + 1) (.obj functionToString) (.obj addr) args s = .ok v t) :
    t = s ∧ ∃ method receiver f closed fields, ∃ (k : Nat × Nat)
      (e : CallableSource.Evidence plan.input plan.initial plan.final tree k.1 k.2),
      s.objAt functionToString = some method ∧ method.proxy = none ∧
      method.code = some (.host IntrinsicName.functionPrototypeToString) ∧
      s.objAt addr = some receiver ∧ receiver.proxy = none ∧
      receiver.code = some (.closure f closed fields) ∧ f.kind = .normal ∧
      f.sourceSite = some k ∧ view.input.entries.lookup k = some e.text ∧ v = .str e.text := by
  simp only [dispatchWith, ↓reduceIte, read] at ok
  obtain ⟨d, s₀, hd, afterDisplay⟩ := bind_ok ok
  cases hd
  clear ok
  split at afterDisplay
  · contradiction
  obtain ⟨k, u, atSite, result⟩ := bind_ok afterDisplay
  obtain ⟨rfl, method, receiver, f, closed, fields, found, plain, auth, live, ordinary, code, kind, site⟩ :=
    CallableOrigin.lookup_ok atSite
  cases row : view.input.entries.lookup k with
  | none => simp [row, unknown] at result
  | some text =>
    obtain ⟨src, dst, located, before, after⟩ :=
      view.gate.toChecked.exact (unit := k.1) (part := k.2) (lookup_mem row)
    let e : CallableSource.Evidence plan.input plan.initial plan.final tree k.1 k.2 :=
      ⟨view.gate.physical.toChecked, src, dst, located, text, before, after⟩
    simp [row, pure] at result
    exact ⟨result.2.symm, method, receiver, f, closed, fields, k, e, found, plain, auth, live,
      ordinary, code, kind, site, row, result.1.symm⟩

theorem read_frame {W : World} {G r R cells A addr} (away : Away r R A)
    (hc : SafeVal A (.obj functionToString)) (ht : SafeVal A (.obj addr)) :
    ReachFrame G r R cells A (SafeVal A) (read view addr : M W Val) := by
  unfold read
  have display : ReachFrame G r R cells A (fun _ => True) (current (W := W)) :=
    ⟨fun _ _ _ _ _ => rfl, fun s _ _ => Preserves.refl r R s, fun _ hs _ => ⟨trivial, hs⟩,
      fun _ _ _ roots => roots⟩
  apply display.bind
  intro d _
  split
  · exact reachFrame_unknown _ _ _ _ _ _
  apply (CallableOrigin.lookup_frame away hc ht).bind
  intro key _
  split
  · exact reachFrame_pure _ _ _ _ _ (fun _ h => by cases h)
  · exact reachFrame_unknown _ _ _ _ _ _

theorem dispatch_frame {G r R cells A n} (away : Away r R A)
    (base : CallFramed G r R cells A (Machine.call n : Call World.probe)) :
    CallFramed G r R cells A (dispatch view n) := by
  intro callee this args hc ht ha
  have original := base callee this args hc ht ha
  cases n <;> cases callee <;> cases this <;> try exact original
  rename_i n a addr
  simp only [dispatch, dispatchWith]
  split
  · subst a
    exact read_frame view away hc ht
  · exact original

theorem dispatch_le {n m : Nat} (le : n ≤ m) :
    Call.le (dispatch view n) (dispatch view m) := by
  intro callee this args
  have original := (Machine.Suspending.mono (W := World.probe) n m le).call callee this args
  cases n with
  | zero => exact M.le_outOfFuel _
  | succ n =>
    cases m with
    | zero => omega
    | succ m =>
      cases callee <;> cases this <;> try exact original
      simp only [dispatch, dispatchWith]
      split <;> first | exact M.le_refl _ | exact original

/-- Pin the live call to the final display. The key comes from the ordinary
closure at the current receiver, never from an external source request. -/
theorem View.installed_exact {p : CallableReceiver.Plan} (j : View p tree) {n addr args fuel v t} {program : Program}
    (r : CallableReceiver.Run program p.final.startupDisplay fuel)
    (side : program = p.initial.installed ∨ program = p.final.layout.installed)
    (shown : r.state.display = p.final.startupDisplay)
    (ok : LiveClosureSource.dispatch j (n + 1) (.obj functionToString) (.obj addr) args r.state = .ok v t) :
    Machine.runProgram World.probe p.final.startupDisplay fuel program = .ok () t ∧
    (program = p.initial.installed ∨
      reinstall (GraphRealization.decode p.input p.final tree) p.final.templates =
        .ok program) ∧
    t = r.state ∧ t.display = p.final.startupDisplay ∧
    ∃ method receiver f closed fields k text,
      r.state.objAt functionToString = some method ∧ method.proxy = none ∧
      method.code = some (.host IntrinsicName.functionPrototypeToString) ∧
      r.state.objAt addr = some receiver ∧ receiver.proxy = none ∧
      receiver.code = some (.closure f closed fields) ∧ f.kind = .normal ∧
      f.sourceSite = some k ∧ (k, text) ∈ j.input.entries ∧ v = .str text ∧
      (∃ unit raw, p.initial.locateUnitSource (.ofNat k.1) = .ok unit ∧
        p.final.locateUnit (.ofNat k.1) = some (unit.module, unit.ordinal) ∧
        (unit.module, raw) ∈ p.sources ∧ CallableSource.raw? ⟨raw, unit.node⟩ k.1 k.2 = some text) ∧
      (∃ src dst, CallableSource.locations? p.input p.initial p.final tree k.1 = some (src, dst) ∧
        CallableSource.raw? src k.1 k.2 = some text ∧ CallableSource.raw? dst k.1 k.2 = some text) := by
  obtain ⟨same, method, receiver, f, closed, fields, k, e, hm, mp, mc, hr, rp, rc, kind, site, row, result⟩ :=
    LiveClosureSource.dispatch_exact j ok
  have member : (k, e.text) ∈ j.input.entries := lookup_mem row
  refine ⟨by rw [same]; exact r.normal, ?_, same, by rw [same, shown], method, receiver, f, closed, fields, k, e.text, hm, mp, mc, hr, rp, rc,
    kind, site, member, result, j.input.exact member, j.gate.toChecked.exact member⟩
  rcases side with initial | final
  · exact Or.inl initial
  · exact Or.inr (final.symm ▸ j.gate.toChecked.installed)

/-- At the actual call boundary the ordinary receiver selects exactly one
lookup. A missing row is an uncatchable stop, even if the function runs. -/
theorem dispatch_lookup {s : State World.probe} {method addr receiver f closed fields key}
    (shown : s.display = plan.final.startupDisplay)
    (found : s.objAt functionToString = some method) (plain : method.proxy = none)
    (code : method.code = some (.host IntrinsicName.functionPrototypeToString))
    (live : s.objAt addr = some receiver) (ordinary : receiver.proxy = none)
    (closure : receiver.code = some (.closure f closed fields))
    (kind : f.kind = .normal) (site : f.sourceSite = some key) (n : Nat) (args : List Val) :
    dispatch view (n + 1) (.obj functionToString) (.obj addr) args s =
      match view.input.entries.lookup key with
      | some text => .ok (.str text) s
      | none => .unknown (.model "unverified ordinary callable source") s := by
  have selected := CallableOrigin.lookup_of_closure found plain code live ordinary closure kind site
  cases row : view.input.entries.lookup key <;>
    simp [dispatch, dispatchWith, read, current, shown, M.bind_apply, selected, row, pure, unknown]

end EsmSplit.Approaches.Operations.LiveClosureSource

end
