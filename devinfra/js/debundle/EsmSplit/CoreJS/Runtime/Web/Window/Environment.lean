module

public import EsmSplit.CoreJS.Host.HostPremises
public import EsmSplit.CoreJS.Runtime.Operators

@[expose] public section

/-! Observations one browser deployment makes about its Window before the bundle runs:
the top window, the viewport scale, the current event outside a dispatcher, the
Navigator strings, the ambient Worker type, and the clipboard capabilities the editor
probes. -/

namespace CoreJS

def TypeofTag.ofText? (text : String) : Option TypeofTag :=
  let tags : List TypeofTag := [.undefined, .object, .boolean, .number, .bigint, .string, .symbol, .function]
  tags.find? (·.text == text)

structure NavigatorData where
  platform : Option String := none
  userAgent : Option String := none

/-- Presence checks in the Clipboard API and the associated HTML interfaces. -/
structure ClipboardFeatures where
  available : Bool
  readText : Option Bool := none
  writeText : Option Bool := none
  write : Option Bool := none
  item : Option Bool := none
  toBlob : Option Bool := none

def ClipboardFeatures.has (f : ClipboardFeatures) : String → String → Option Bool
  | "navigator", "clipboard" => some f.available
  | "clipboard", "readText" => if f.available then f.readText else none
  | "clipboard", "writeText" => if f.available then f.writeText else none
  | "clipboard", "write" => if f.available then f.write else none
  | "HTMLCanvasElement.prototype", "toBlob" => f.toBlob
  | _, _ => none

/-- The observations a synchronous initialization treats as fixed. `top` depends on
the browsing context and `devicePixelRatio` on the viewport; each omitted field
leaves that read to the underlying world.
[HTML Window](https://html.spec.whatwg.org/multipage/window-object.html#the-window-object)
· [CSSOM View](https://drafts.csswg.org/cssom-view/#dom-window-devicepixelratio). -/
structure WindowEnvironment where
  topWindow : Option String := none
  devicePixelRatioBits : Option UInt64 := none
  outsideEvent : Bool := false
  origin : Option String := none
  navigator : NavigatorData := {}
  workerType : Option TypeofTag := none
  clipboard : Option ClipboardFeatures := none
  windowPresence : List (String × Bool) := []
  openFilePicker : Option Bool := none

/-- The ambient binding and the property are separate observations. Use this
pair only for a deployment that establishes both. -/
def WindowEnvironment.globalRead (key : String) (value : HostValue) : List (HostRef × HostValue) :=
  [(.binding key, value), (.property "window" key, value)]

/-- Consistency of [HasProperty](https://tc39.es/ecma262/#sec-hasproperty)
and [Get](https://tc39.es/ecma262/#sec-get-o-p) for stable deployment data.
Absence excludes inherited values too. Inspect only initial host observations,
without calling getters or proxy traps. An unanswered read supplies no value;
an observed undefined does not determine membership. -/
def World.allowsPropertyPresence (w : World) (owner key : String) (present : Bool) : Bool :=
  present || match w.observeRef (.property owner key) w.init with
    | none | some (.inl .undef, _) | some (.inr (.prim .undef), _) => true
    | some _ => false

theorem World.absentPropertyRead {w : World} {owner key : String} {value : HostValue ⊕ WVal} {next : w.σ}
    (checked : w.allowsPropertyPresence owner key false = true)
    (read : w.observeRef (.property owner key) w.init = some (value, next)) :
    value = .inl .undef ∨ value = .inr (.prim .undef) := by
  unfold allowsPropertyPresence at checked
  rw [read] at checked
  split at checked <;> simp_all

/-- An accepted membership claim for a paired numeric global must be true.
Both reads and the evaluator's binding-type observation preserve host state. -/
theorem HostPremises.numericWindowGlobal {p : HostPremises} {w : World} {key : String}
    {bits : UInt64} {present : Bool} (h : p.Satisfied w)
    (property : p.refs.lookup (.property "window" key) = some (.number bits))
    (binding : p.refs.lookup (.binding key) = some (.number bits))
    (checked : w.allowsPropertyPresence "window" key present = true) :
    present = true ∧ w.StableRead (.property "window" key) (.number bits) ∧
    w.StableRead (.binding key) (.number bits) ∧
    ∀ s, w.observeBindingType key (·.typeof? w.hostTypeof) s = some (.ret (.str "number"), s) := by
  have prop := h.2.1 _ _ property
  have read := h.2.1 _ _ binding
  refine ⟨?_, prop, read, ?_⟩
  · simpa [World.allowsPropertyPresence, World.observeRef, prop] using checked
  · intro s
    unfold World.observeBindingType
    rw [read s]
    rfl

/-- A HasProperty answer carries its deployment path for conflict diagnostics.
It supplies neither a Get nor a stable-read premise. -/
structure WindowProbe where
  key : String
  present : Bool
  source : String

/-- Window-specific overlay. Mutable slots remain owned by the underlying
startup world; fixed observations must never shadow their operations. -/
structure WindowContract where
  stable : HostPremises
  probes : List WindowProbe

/-- Keep the first source for diagnostics. Validation requires every other
source for that key to agree, so order cannot select a different answer. -/
def WindowContract.index (c : WindowContract) : Std.HashMap String WindowProbe :=
  c.probes.foldr (fun p acc => acc.insert p.key p) {}

def WindowContract.validate (c : WindowContract) : Except String Unit := do
  let byKey := c.index
  for probe in c.probes do
    if let some other := byKey[probe.key]? then
      unless other.present == probe.present do
        throw s!"{probe.source}: conflicts with {other.source}"

def WindowContract.claims (c : WindowContract) (key : String) : Bool :=
  c.probes.any (·.key == key) || (c.stable.refs.lookup (.property "window" key)).isSome ||
    (c.stable.refs.lookup (.binding key)).isSome || (c.stable.typeofBindings.lookup key).isSome

def WindowEnvironment.contract (env : WindowEnvironment) : WindowContract where
  stable := {
    typeofBindings := env.workerType.toList.map fun tag => ("Worker", tag)
    refs :=
      (env.topWindow.toList.flatMap fun top => WindowEnvironment.globalRead "top" (.identity top)) ++
      (env.devicePixelRatioBits.toList.flatMap fun bits => WindowEnvironment.globalRead "devicePixelRatio" (.number bits)) ++
      (if env.outsideEvent then [(.property "window" "event", .undef)] else []) ++
      (if env.clipboard.any (·.available) then [(.property "navigator" "clipboard", .identity "clipboard")] else []) }
  probes :=
    (env.topWindow.toList.map fun _ => ⟨"top", true, "features.topLevel"⟩) ++
    (env.openFilePicker.toList.map fun b => ⟨"showOpenFilePicker", b, "features.openFilePicker"⟩) ++
    ((env.clipboard.bind (·.item)).toList.map fun b => ⟨"ClipboardItem", b, "features.clipboard.item"⟩) ++
    (env.windowPresence.map fun (key, b) => ⟨key, b, s!"features.windowPresence.{key}"⟩)

def WindowEnvironment.premises (env : WindowEnvironment) : HostPremises := env.contract.stable

def WindowEnvironment.text (env : WindowEnvironment) : String → String → Option String
  | "location", "origin" => env.origin
  | "navigator", "platform" => env.navigator.platform
  | "navigator", "userAgent" => env.navigator.userAgent
  | _, _ => none

/-- Fixed presence answers override only HasProperty on the Window identity.
The underlying world owns all unclaimed operations, including mutable slots. -/
def WindowContract.specialize (c : WindowContract) (base : World) : World :=
  let byKey := c.index
  c.stable.specialize { base with
    hostInObject := fun owner => base.hostInObject owner || (owner == "window" && !c.probes.isEmpty)
    hostIn := fun owner key s =>
      if owner == "window" then
        match byKey[key]? with
        | some probe => some (probe.present, s)
        | none => base.hostIn owner key s
      else base.hostIn owner key s }

theorem WindowContract.satisfied_specialize (c : WindowContract) (base : World) :
    c.stable.Satisfied (c.specialize base) :=
  c.stable.satisfied_specialize _

/-- Supply the recorded Window, Navigator and clipboard observations to any
executable world. String-valued reads and property presence are separate host
operations; neither a missing observation nor a false presence produces a value. -/
def WindowEnvironment.specialize (env : WindowEnvironment) (base : World) : World :=
  env.contract.specialize { base with
    hostObject := fun name => (base.hostObject name).orElse fun _ => do
      guard ((env.topWindow.any fun top => name == top || name == "window") ||
        (name == "clipboard" && env.clipboard.any (·.available)))
      return { identity := name }
    hostGetValue := fun owner key s =>
      ((env.text owner key).map fun v => (WVal.prim (.str v), s)).orElse fun _ =>
        base.hostGetValue owner key s
    hostInObject := fun owner => base.hostInObject owner ||
      (env.clipboard.isSome && ["window", "navigator", "HTMLCanvasElement.prototype"].contains owner) ||
      (owner == "clipboard" && env.clipboard.any (·.available))
    hostIn := fun owner key s =>
      let observed := env.clipboard.bind (·.has owner key)
      (observed.map (·, s)).orElse fun _ => base.hostIn owner key s }

theorem WindowEnvironment.satisfied_specialize (env : WindowEnvironment) (base : World) :
    env.premises.Satisfied (env.specialize base) :=
  env.contract.satisfied_specialize _

end CoreJS

end
