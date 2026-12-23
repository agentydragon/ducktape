module

public import Checker.SecondSite

@[expose] public section

open CoreJS CoreJS.LinkedBehavior

namespace Debundle.Checker.RegistrationConfig

structure Config extends CallbackStartup.Config where
  second : Option String

instance : Lean.ToJson Config where
  toJson c :=
    let json := Lean.toJson c.toConfig
    match c.second with
    | none => json
    | some host => json.setObjVal! "second" (.str host)

def parse (json : Lean.Json) : Except String Config := do
  let fields ← json.getObj?
  let some next := fields.get? "second" | return ⟨← CallbackStartup.parse json, none⟩
  let host ← next.getStr?
  if host.isEmpty then throw "empty callback registration field second"
  return ⟨← CallbackStartup.parse (.obj (fields.erase "second")), some host⟩

/-- The existing host contract remains atomic unless the caller explicitly
pins the complete one-based keep-going subsequence. -/
def parseLog (json : Lean.Json) (keepGoing : Bool) : Except String (Config × Option (List Nat)) := do
  unless keepGoing do return (← parse json, none)
  let fields ← json.getObj?
  let some raw := fields.get? "accepted" |
    throw ("callback registration requires an atomic certified source log without other hosts " ++
      "unless accepted IDs are pinned")
  return (← parse (.obj (fields.erase "accepted")), some (← Lean.fromJson? raw))

inductive Checked (state : GraphState) (config : Config) where
  | one (h : config.second = none) (v : CallbackStartup.Validated state config.spec)
  | pair (second : String) (h : config.second = some second) (v : SecondSite.Pair state config.spec second)

def validate (state : GraphState) (config : Config) : Except String (Checked state config) := do
  match h : config.second with
  | none => return .one h (← CallbackStartup.validate state config.spec)
  | some host => return .pair host h (← SecondSite.validate state config.spec host)

/-- Keep the actual checked program and selected contract together up to
the bounded reference run, including when startup will reject. -/
inductive Host (program : Program) where
  | one (v : CallbackStartup.CheckedHost program)
  | pair (base : CallbackStartup.Config) (second : String)
      (consumed : ∀ n, ∃ final : State (SecondSite.world base.spec second base.propagate),
        if base.propagate then
          Machine.runProgram (SecondSite.world base.spec second base.propagate) []
            (CallbackStartup.startupFuel n) program =
            .throw (.error .reference (DisplayWriter.diagnostic base.spec.late)) final ∧
          final.world.state = SecondSite.Stage.propagated
        else
          Machine.runProgram (SecondSite.world base.spec second base.propagate) []
            (CallbackStartup.startupFuel n) program = .ok () final ∧
          final.world.state = SecondSite.Stage.completed)

def Host.config {p} : Host p → Config
  | .one v => ⟨v.config, none⟩
  | .pair base second _ => ⟨base, some second⟩

def Host.runtime {p} : Host p → World
  | .one v => CallbackStartup.world v.config.spec v.config.propagate
  | .pair base second _ => SecondSite.world base.spec second base.propagate

variable {state : GraphState} {config : Config}

def Checked.host (v : Checked state config) : { host : Host state.installed // host.config = config } := by
  obtain ⟨⟨spec, propagate⟩, second⟩ := config
  cases v with
  | one h v =>
    change second = none at h
    subst second
    exact ⟨.one (v.host ⟨spec, propagate⟩), rfl⟩
  | pair name h v =>
    change second = some name at h
    subst second
    refine ⟨.pair ⟨spec, propagate⟩ name ?_, rfl⟩
    intro n
    have observed := v.observe [] n
    cases propagate
    · exact ⟨_, observed.1, rfl⟩
    · exact ⟨_, observed.2.2.2.2.2.1, rfl⟩

def Checked.Output (v : Checked state config) (actual : Except String Program) : Prop :=
  match v with
  | .one _ single => single.Output actual
  | .pair _ _ witness =>
    ∃ candidate, reinstall actual state.templates = .ok candidate ∧
      ∀ d n, witness.Observed candidate d n

theorem Checked.readback (v : Checked state config) {actual} (read : state.Readback false actual) :
    v.Output actual := by
  cases v with
  | one _ single => exact single.readback read
  | pair _ _ pair => exact ⟨_, read.installed, pair.output⟩

/-- The single-registration proof uses a singleton presentation. Check
that this really is the graph's final display, after rename refusals. -/
def Checked.Shared (v : Checked state config) : Prop :=
  match v with
  | .one _ single =>
    state.startupDisplay = [(single.evidence.checked.scalar, single.evidence.checked.printed)]
  | .pair .. => False

def Checked.checkShared (v : Checked state config) : Except String (PLift v.Shared) := by
  cases v with
  | pair => exact .error "authored callback registration supports one host site"
  | one _ single =>
    exact if h : state.startupDisplay = [(single.evidence.checked.scalar, single.evidence.checked.printed)] then
      .ok ⟨h⟩ else .error "registration display differs from accepted selector edits"

end Debundle.Checker.RegistrationConfig

end
