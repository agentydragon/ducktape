module

public import Operations.InputSlices
public import EsmSplit.CoreJS.Fuel
public import EsmSplit.CoreJS.InvocationFrame
public import EsmSplit.CoreJS.Split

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

private def authentic (o : Obj) : Bool :=
  match o.code with
  | some (.host name) => name == IntrinsicName.functionPrototypeToString
  | _ => false

private def site? (o : Obj) : Option (Nat × Nat) := do
  let some (.closure f _ _) := o.code | none
  if f.kind = .normal then f.sourceSite else none

private def current : M World.probe Display := fun s => .ok s.display s

/-- [Function.prototype.toString](https://tc39.es/ecma262/#sec-function.prototype.tostring)
for a verified ordinary closure only. This read is after evaluation of the
receiver, method and arguments. No conversion to a host handle occurs. -/
private def read (view : View plan tree) (addr : Addr) : M World.probe Val := do
  if (← current) != plan.final.startupDisplay then unknown "stale callable display"
  else if authentic (← getNonProxyObj functionToString) then
    let receiver ← getNonProxyObj addr
    let some text := (site? receiver).bind (fun key => view.input.entries.lookup key) |
      unknown "unverified ordinary callable source"
    return .str text
  else unknown "unverified Function.prototype.toString"

/-- Opt in only at an actual call of the intrinsic object. An override is
ordinary code, even if obtained under the same property key. -/
def dispatch (view : View plan tree) (fuel : Nat) : Call World.probe :=
  fun callee this args =>
    match fuel, callee, this with
    | _ + 1, .obj a, .obj addr =>
      if a = functionToString then read view addr else callFn fuel callee this args
    | _, _, _ => callFn fuel callee this args

variable (view : View plan tree)

/-- Every successful intrinsic answer came from the current method and receiver,
and returns both the exact authenticated text and the unmodified dispatch state. -/
theorem dispatch_exact {n addr args s v t}
    (ok : dispatch view (n + 1) (.obj functionToString) (.obj addr) args s = .ok v t) :
    t = s ∧ ∃ method receiver f closed fields, ∃ (k : Nat × Nat)
      (e : CallableSource.Evidence plan.input plan.initial plan.final tree k.1 k.2),
      s.objAt functionToString = some method ∧ method.proxy = none ∧
      method.code = some (.host IntrinsicName.functionPrototypeToString) ∧
      s.objAt addr = some receiver ∧ receiver.proxy = none ∧
      receiver.code = some (.closure f closed fields) ∧ f.kind = .normal ∧
      f.sourceSite = some k ∧ view.input.entries.lookup k = some e.text ∧ v = .str e.text := by
  simp only [dispatch, ↓reduceIte, read] at ok
  obtain ⟨d, s₀, hd, afterDisplay⟩ := bind_ok ok
  cases hd
  clear ok
  split at afterDisplay
  · contradiction
  obtain ⟨method, s₁, hm, afterMethod⟩ := bind_ok afterDisplay
  clear afterDisplay
  obtain ⟨found, plain, same⟩ := getNonProxyObj_ok hm
  subst s₁
  have auth : method.code = some (.host IntrinsicName.functionPrototypeToString) := by
    cases h : method.code with
    | none => simp [authentic, h, unknown] at afterMethod
    | some code =>
      cases code <;> try simp [authentic, h, unknown] at afterMethod
      case host name =>
        by_cases he : name = IntrinsicName.functionPrototypeToString
        · rw [he]
        · simp [he, unknown] at afterMethod
  simp only [authentic, auth, beq_self_eq_true, ↓reduceIte] at afterMethod
  obtain ⟨receiver, s₂, hr, result⟩ := bind_ok afterMethod
  clear afterMethod
  obtain ⟨atAddr, ordinary, same⟩ := getNonProxyObj_ok hr
  subst s₂
  cases key : site? receiver with
  | none => simp [key, unknown] at result
  | some k =>
    cases row : view.input.entries.lookup k with
    | none => simp [key, row, unknown] at result
    | some text =>
      obtain ⟨src, dst, located, before, after⟩ :=
        view.gate.toChecked.exact (unit := k.1) (part := k.2) (lookup_mem row)
      let e : CallableSource.Evidence plan.input plan.initial plan.final tree k.1 k.2 :=
        ⟨view.gate.physical.toChecked, src, dst, located, text, before, after⟩
      simp [key, row, pure] at result
      cases h : receiver.code with
      | none => simp [site?, h] at key
      | some code =>
        cases code <;> simp [site?, h] at key
        case closure f closed fields =>
          exact ⟨result.2.symm, method, receiver, f, closed, fields, k, e, found, plain, auth, atAddr,
            ordinary, h, key.1, key.2, row, result.1.symm⟩

theorem dispatch_frame {G r R cells A n} (away : Away r R A)
    (base : CallFramed G r R cells A (callFn n : Call World.probe)) :
    CallFramed G r R cells A (dispatch view n) := by
  intro callee this args hc ht ha
  have original := base callee this args hc ht ha
  cases n <;> cases callee <;> cases this <;> try exact original
  rename_i n a addr
  simp only [dispatch]
  split
  · subst a
    unfold read
    have display : ReachFrame G r R cells A (fun _ => True) current :=
      ⟨fun _ _ _ _ _ => rfl, fun s _ _ => Preserves.refl r R s, fun _ hs _ => ⟨trivial, hs⟩⟩
    apply display.bind
    intro d _
    split
    · exact reachFrame_unknown _ _ _ _ _ _
    apply (reachFrame_getNonProxyObj away (safeVal_obj.mp hc)).bind
    intro method _
    split
    case isFalse => exact reachFrame_unknown _ _ _ _ _ _
    apply (reachFrame_getNonProxyObj away (safeVal_obj.mp ht)).bind
    intro receiver _
    split
    · exact reachFrame_pure _ _ _ _ _ (fun _ h => by cases h)
    · exact reachFrame_unknown _ _ _ _ _ _
  · exact original

theorem dispatch_le {n m : Nat} (le : n ≤ m) :
    Call.le (dispatch view n) (dispatch view m) := by
  intro callee this args
  have original := (mono (W := World.probe) n m le).call callee this args
  cases n with
  | zero => exact M.le_outOfFuel _
  | succ n =>
    cases m with
    | zero => omega
    | succ m =>
      cases callee <;> cases this <;> try exact original
      simp only [dispatch]
      split <;> first | exact M.le_refl _ | exact original

/-- Pin the live call to the final display. The key comes from the ordinary
closure at the current receiver, never from an external source request. -/
theorem View.installed_exact {p : CallableReceiver.Plan} (j : View p tree) {n addr args fuel v t} {program : Program}
    (r : CallableReceiver.Run program p.final.startupDisplay fuel)
    (side : program = p.initial.installed ∨ program = p.final.layout.installed)
    (shown : r.state.display = p.final.startupDisplay)
    (ok : LiveClosureSource.dispatch j (n + 1) (.obj functionToString) (.obj addr) args r.state = .ok v t) :
    runProgram World.probe p.final.startupDisplay fuel program = .ok () t ∧
    (program = p.initial.installed ∨
      (GraphRealization.decode p.input p.final tree >>= (LinkedInput.installTemplates · p.final.templates)) =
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

end EsmSplit.Approaches.Operations.LiveClosureSource

end
