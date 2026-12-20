module

public import Operations.Callable.Promotion
public import Operations.Display.Writer
public import Operations.Source.Presentation

public section

namespace EsmSplit.Approaches.Operations.StartupPresentation

open CoreJS ModuleFiles CallableReceiver

/-- One lexical site, chosen before execution. The stage can veto but
cannot supply the spelling. There is no table of previous call results. -/
structure Evidence (p : Plan) (tree : Readback) (key : SourcePresentation.Key) where
  realized : GraphRealization.Realized p.input p.initial p.final p.ops tree
  text : String
  derived : SourcePresentation.expected? p .final key = some text
  bounded : CallablePromotion.Bounded [(key, text)]
  input : CallableSource.Location
  output : CallableSource.Location
  located : CallableSource.locations? p.input p.initial p.final tree key.1 = some (input, output)
  raw : CallableSource.raw? output key.1 key.2 = some text

def prepare (p : Plan) (tree : Readback) (key : SourcePresentation.Key) :
    Except String (Evidence p tree key) := do
  let ⟨checked⟩ ← GraphRealization.check p.input p.initial p.final tree
  match derived : SourcePresentation.expected? p .final key with
  | none => throw "missing input presentation"
  | some text =>
    let ⟨bounded⟩ ← CallablePromotion.bounds [(key, text)]
    match located : CallableSource.locations? p.input p.initial p.final tree key.1 with
    | none => throw "missing physical source"
    | some (src, dst) =>
      if exactText : CallableSource.raw? dst key.1 key.2 = some text then
        return ⟨checked.strict p.initialized p.moved, text, derived, bounded, src, dst, located, exactText⟩
      else throw "physical presentation mismatch"

variable {W : World} {p : Plan} {tree : Readback} {key : SourcePresentation.Key}

/-- Only the intrinsic at positive fuel can use the verified slice.
The caller supplies the ordinary dispatcher, including its budget. -/
@[expose] def dispatchWith (ordinary : Nat → Call W) (v : Option (Evidence p tree key)) (n : Nat) : Call W :=
  fun callee this args s =>
    match v with
    | some evidence =>
      if n > 0 ∧ callee = .obj functionToString then
        match this with
        | .obj addr =>
          if SourcePresentation.Ready s p.final.startupDisplay addr key then .ok (.str evidence.text) s
          else .unknown (.model "unverified startup receiver") s
        | _ => .unknown (.model "non-object startup receiver") s
      else ordinary n callee this args s
    | none => ordinary n callee this args s

theorem dispatch_fallback (ordinary : Nat → Call W) (v : Option (Evidence p tree key))
    {n callee} (skip : n = 0 ∨ callee ≠ .obj functionToString) :
    dispatchWith ordinary v n callee = ordinary n callee := by
  funext this args s
  cases v <;> rcases skip with rfl | other <;> simp [dispatchWith, *]

theorem dispatch_unique {other : Readback} (v : Evidence p tree key) (u : Evidence p other key)
    (ordinary : Nat → Call W) :
    dispatchWith ordinary (some v) = dispatchWith ordinary (some u) := by
  have text := Option.some.inj (v.derived.symm.trans u.derived)
  funext n callee this args s
  simp only [dispatchWith, text]

theorem dispatch_intrinsic (v : Evidence p tree key) (ordinary : Nat → Call W) (n : Nat) :
    dispatchWith ordinary (some v) (n + 1) (.obj functionToString) =
      dispatchWith Machine.call (some v) (n + 1) (.obj functionToString) := by
  funext this args s
  simp only [dispatchWith, Nat.succ_pos, and_self, ↓reduceIte]

/-- At the intrinsic, the current closure selects the site. No argument
or external string can redirect a live read to a different declaration. -/
theorem dispatch_at (v : Evidence p tree key) {ordinary : Nat → Call W} {s : State W} {addr : Addr}
    (shown : s.display = p.final.startupDisplay) (method : SourcePresentation.authentic s = true)
    (site : keyAt? s addr = some key) (n : Nat) (args : List Val) :
    dispatchWith ordinary (some v) (n + 1) (.obj functionToString) (.obj addr) args s = .ok (.str v.text) s := by
  simp [dispatchWith, SourcePresentation.Ready, shown, method, site]

theorem dispatch_wrongOrigin (v : Evidence p tree key) {ordinary : Nat → Call W} {s : State W} {addr : Addr}
    (wrong : keyAt? s addr ≠ some key) (n : Nat) (args : List Val) :
    dispatchWith ordinary (some v) (n + 1) (.obj functionToString) (.obj addr) args s =
      .unknown (.model "unverified startup receiver") s := by
  simp [dispatchWith, SourcePresentation.Ready, wrong]

theorem dispatch_exact (v : Evidence p tree key) {ordinary : Nat → Call W} {n this args} {s : State W} {value t}
    (ok : dispatchWith ordinary (some v) (n + 1) (.obj functionToString) this args s = .ok value t) :
    t = s ∧ s.display = p.final.startupDisplay ∧
    (∃ method, s.objAt functionToString = some method ∧ method.proxy = none ∧
      method.code = some (.host IntrinsicName.functionPrototypeToString)) ∧
    (∃ addr o f env fields, this = .obj addr ∧ s.objAt addr = some o ∧ o.proxy = none ∧
      o.code = some (.closure f env fields) ∧ f.kind = .normal ∧ f.sourceSite = some key) ∧
    value = .str v.text ∧ SourcePresentation.expected? p .final key = some v.text ∧
    ∃ src dst, CallableSource.locations? p.input p.initial p.final tree key.1 =
      some (src, dst) ∧ CallableSource.raw? dst key.1 key.2 = some v.text := by
  simp only [dispatchWith, Nat.succ_pos, and_self, ↓reduceIte] at ok
  cases this <;> try contradiction
  case obj addr =>
    simp only at ok
    split at ok
    · rename_i valid
      obtain ⟨shown, auth, site⟩ := valid
      obtain ⟨o, f, env, fields, live⟩ := keyAt_closure site
      simp only [Res.ok.injEq] at ok
      exact ⟨ok.2.symm, shown, SourcePresentation.authentic_iff.mp auth,
        ⟨addr, o, f, env, fields, rfl, live⟩, ok.1.symm, v.derived, _, _, v.located, v.raw⟩
    · contradiction

/-- A successful final presentation on the exact staged state is also
available from a separately verified startup view for the same site.
The reverse implication would discard the staged-state check. -/
theorem dispatch_of_staged {fuel name} {r : Replay p tree fuel}
    (view : SourcePresentation.View r .final name) (v : Evidence p tree view.key)
    {n this args s value t}
    (ok : SourcePresentation.dispatch view (n + 1) (.obj functionToString) this args s = .ok value t) :
    dispatchWith Machine.call (some v) (n + 1) (.obj functionToString) this args s = .ok value t := by
  obtain ⟨rfl, _, shown, rfl, site, method, rfl, derived, _⟩ := SourcePresentation.dispatch_exact view ok
  have text := Option.some.inj (derived.symm.trans v.derived)
  rw [text]
  exact dispatch_at v shown (SourcePresentation.authentic_iff.mpr method) site n args

/-- Read the name and apply the intrinsic to the same live export.
An own toString override does not participate in this explicit call. -/
@[expose] def Evidence.reflect (v : Evidence p tree key) (n : Nat) (cell : Addr) : M W (Val × Val) := do
  let fn ← readCell cell
  let name ← getProp (Machine.call n) fn (.str "name")
  let text ← dispatchWith Machine.call (some v) (n + 1) (.obj functionToString) fn []
  return (name, text)

theorem Evidence.reflect_at (v : Evidence p tree key) {s : State W} {cell mutable addr o label}
    (binding : s.cellAt cell = some ⟨some (.obj addr), mutable⟩)
    (present : s.objAt addr = some o) (plain : o.proxy = none)
    (field : o.props.lookup (.str "name") = some (.named label false false true))
    (ready : SourcePresentation.Ready s p.final.startupDisplay addr key) (n : Nat) :
    v.reflect n cell s = .ok (.str (p.final.startupDisplay.render label), .str v.text) s := by
  obtain ⟨shown, method, site⟩ := ready
  have read : readCell cell s = .ok (.obj addr) s := by
    simp only [readCell, M.bind_apply, getState, binding]; rfl
  simp only [Evidence.reflect, M.bind_apply, read, DisplayWriter.readNameWith present plain field (Machine.call n),
    dispatch_at (ordinary := Machine.call) v shown method site n [], shown]
  rfl

end EsmSplit.Approaches.Operations.StartupPresentation

end
