module

public import Operations.DisplayDerived
public import Lean.Data.Json

@[expose] public section

namespace EsmSplit.Approaches.Operations.CallbackStartup

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink DisplayMove

/-- One synchronous registration. The named export must be the exact
argument. The host catches only the pending read of the specified lexical. -/
structure Spec where
  binding : String
  callback : String
  late : String
  first : Bool
  deriving Lean.ToJson

def parse (json : Lean.Json) : Except String Spec := do
  for (key, _) in (← json.getObj?).toList do
    unless ["binding", "callback", "late", "first"].contains key do
      throw s!"unknown callback registration field {key}"
  let name (key : String) : Except String String := do
    let value ← json.getObjValAs? String key
    if value.isEmpty then throw s!"empty callback registration field {key}"
    return value
  return ⟨← name "binding", ← name "callback", ← name "late", ← json.getObjValAs? Bool "first"⟩

inductive Phase where
  | initial
  | resolved
  | calling
  | completed
  | failed
  deriving DecidableEq

/-- The private identity is separate from the ambient spelling. It cannot
be selected by a different global lookup or a property read. -/
def identity := "callback registration"

def lookup (spec : Spec) : HostRef → Phase → Option (HostValue × Phase)
  | .binding name, .initial =>
    if name = spec.binding then some (.identity identity, .resolved) else none
  | _, _ => none

def reject : Request × Phase := (.unknown "unexpected callback registration interaction", .failed)

def dispatch (spec : Spec) : Told → Phase → Request × Phase
  | .host id (.prim .undef) [.handle 0] false, .resolved =>
    if id = identity then (.call (.handle 0) (.prim .undef) [.prim (.bool spec.first)], .calling)
    else reject
  | .threw (.error .reference msg), .calling =>
    if msg = DisplayWriter.diagnostic spec.late then (.done (.prim .undef), .completed) else reject
  | _, _ => reject

def world (spec : Spec) : World where
  σ := Phase
  init := .initial
  hostRef := lookup spec
  talk := dispatch spec
  step := fun _ _ _ _ => (.unknown "unexpected primitive host call", .failed)

theorem lookupOnly (spec : Spec) (ref : HostRef) (phase : Phase) (answer : HostValue × Phase)
    (found : lookup spec ref phase = some answer) :
    ref = .binding spec.binding ∧ phase = .initial ∧ answer = (.identity identity, .resolved) := by
  unfold lookup at found
  split at found
  · split at found
    · next eq => cases found; exact ⟨by rw [eq], rfl, rfl⟩
    · contradiction
  · contradiction

/-- Every other message, including a second registration or an unsolicited
reply, is an unknown. There is no default successful return. -/
theorem dispatchOnly (spec : Spec) (msg : Told) (phase : Phase) :
    dispatch spec msg phase = reject ∨
    (phase = .resolved ∧ msg = .host identity (.prim .undef) [.handle 0] false ∧
      dispatch spec msg phase = (.call (.handle 0) (.prim .undef) [.prim (.bool spec.first)], .calling)) ∨
    (phase = .calling ∧ msg = .threw (.error .reference (DisplayWriter.diagnostic spec.late)) ∧
      dispatch spec msg phase = (.done (.prim .undef), .completed)) := by
  unfold dispatch
  split
  · split
    · next eq => exact .inr (.inl ⟨rfl, by rw [eq], rfl⟩)
    · exact .inl rfl
  · split
    · next eq => exact .inr (.inr ⟨rfl, by rw [eq], rfl⟩)
    · exact .inl rfl
  · exact .inl rfl

variable {state : GraphState} {spec : Spec}

/-- Match by linked address, including when the export is an alias.
A different writer may have exactly the same body and observable effects. -/
structure Validated (state : GraphState) (spec : Spec) where
  evidence : Evidence state
  binding : evidence.site.host = spec.binding
  argument : evidence.checked.names.lookup spec.callback = some evidence.checked.fnCell
  expected : evidence.late = spec.late
  external : modeledRealmAddr? (.host identity) = none
  route : hostFallback (evidence.site.atHost (world spec) [] Phase.resolved) identity evidence.checked.fn

def validate (state : GraphState) (spec : Spec) : Except String (Validated state spec) := do
  let e ← DisplayMove.derive state
  let ⟨binding⟩ ← verify (e.site.host = spec.binding) "unexpected registration host"
  let ⟨argument⟩ ← verify (e.checked.names.lookup spec.callback = some e.checked.fnCell)
    "registration argument is not the configured export"
  let ⟨expected⟩ ← verify (e.late = spec.late) "unexpected callback result binding"
  let ⟨external⟩ ← verify (modeledRealmAddr? (.host identity) = none) "registration identity is intrinsic"
  let ⟨route⟩ ← verify (hostFallback (e.site.atHost (world spec) [] Phase.resolved) identity e.checked.fn = true)
    "registration bypasses host dispatch"
  return ⟨e, binding, argument, expected, external, route⟩

def Validated.delivery (v : Validated state spec) :
    Delivery v.evidence.site (world spec) [.prim (.bool spec.first)] where
  handle := identity
  registered := Phase.resolved
  calling := Phase.calling
  returned := Phase.completed
  lookup := by simp [world, lookup, v.binding]
  external := v.external
  ask := by simp [world, dispatch]
  catchThrow := by simp [world, dispatch, v.expected]

/-- Both actual runs consume the registration, catching the first write's
TDZ throw. The second delivery uses the resulting state and handle. -/
theorem Validated.completed (v : Validated state spec) (n : Nat) :
    let e := v.evidence
    let d : Display := [(e.checked.scalar, e.checked.printed)]
    let final := e.derived.done v.delivery
    runProgram (world spec) [] (n + 7 + 2) state.installed = .ok () (final []) ∧
    runProgram (world spec) d (n + 7 + 2) state.layout.installed = .ok () (final d) ∧
    (final []).world.state = Phase.completed ∧ (final d).world.state = Phase.completed ∧
    e.derived.Observations v.delivery [] n ∧ e.derived.Observations v.delivery d n := by
  intro e d final
  have ne : e.checked.key ≠ e.checked.scalar :=
    fun eq => e.checked.distinct (congrArg DisplayKey.spelling eq)
  have stable : d.render e.checked.key = e.checked.key.spelling := by
    simp [Display.render, d, List.lookup, beq_eq_false_iff_ne.mpr ne]
  have runs (display : Display) :=
    (e.site.start (world spec) display (n + 7)).trans (e.derived.resume v.delivery display v.route n)
  have layout := state.orderedLinks e.checked.ordered
  exact ⟨runs [], (layout.equalRuns (world spec) d _).symm.trans (runs d), rfl, rfl,
    e.derived.observe v.delivery [] rfl n, e.derived.observe v.delivery d stable n⟩

/-- Tie the host selected for the reference run to its exact input
program. Completing initialization must consume the declared interaction. -/
structure Certified (program : Program) where
  spec : Spec
  consumed : ∀ n, ∃ final, runProgram (world spec) [] (n + 7 + 2) program = .ok () final ∧
    final.world.state = Phase.completed

def certify (state : GraphState) (spec : Spec) : Except String (Certified state.installed) := do
  let v ← validate state spec
  return ⟨spec, fun n => ⟨_, (v.completed n).1, (v.completed n).2.2.1⟩⟩

end EsmSplit.Approaches.Operations.CallbackStartup

end
