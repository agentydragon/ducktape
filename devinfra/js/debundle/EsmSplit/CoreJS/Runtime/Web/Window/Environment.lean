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
  | "window", "ClipboardItem" => f.item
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

def WindowEnvironment.premises (env : WindowEnvironment) : HostPremises where
  typeofBindings := env.workerType.toList.map fun tag => ("Worker", tag)
  refs :=
    (env.topWindow.toList.flatMap fun top => WindowEnvironment.globalRead "top" (.identity top)) ++
    (env.devicePixelRatioBits.toList.flatMap fun bits => WindowEnvironment.globalRead "devicePixelRatio" (.number bits)) ++
    (if env.outsideEvent then [(.property "window" "event", .undef)] else []) ++
    (if env.clipboard.any (·.available) then [(.property "navigator" "clipboard", .identity "clipboard")] else [])

def WindowEnvironment.text (env : WindowEnvironment) : String → String → Option String
  | "location", "origin" => env.origin
  | "navigator", "platform" => env.navigator.platform
  | "navigator", "userAgent" => env.navigator.userAgent
  | _, _ => none

/-- Supply the recorded Window, Navigator and clipboard observations to any
executable world. String-valued reads and property presence are separate host
operations; neither a missing observation nor a false presence produces a value. -/
def WindowEnvironment.specialize (env : WindowEnvironment) (base : World) : World :=
  env.premises.specialize { base with
    hostObject := fun name => (base.hostObject name).orElse fun _ => do
      guard ((env.topWindow.any fun top => name == top || name == "window") ||
        (name == "clipboard" && env.clipboard.any (·.available)))
      return { identity := name }
    hostGetValue := fun owner key s =>
      ((env.text owner key).map fun v => (WVal.prim (.str v), s)).orElse fun _ =>
        base.hostGetValue owner key s
    hostInObject := fun owner => base.hostInObject owner ||
      (owner == "window" && env.topWindow.isSome) ||
      (owner == "window" && !env.windowPresence.isEmpty) ||
      (owner == "window" && env.openFilePicker.isSome) ||
      (env.clipboard.isSome && ["window", "navigator", "HTMLCanvasElement.prototype"].contains owner) ||
      (owner == "clipboard" && env.clipboard.any (·.available))
    hostIn := fun owner key s =>
      if owner == "window" && key == "top" && env.topWindow.isSome then some (true, s)
      else
        let observed := if owner == "window" && key == "showOpenFilePicker" then env.openFilePicker
          else env.clipboard.bind (·.has owner key)
        (observed.map (·, s)).orElse fun _ =>
          ((if owner == "window" then env.windowPresence.lookup key else none).map (·, s)).orElse fun _ =>
            base.hostIn owner key s }

theorem WindowEnvironment.satisfied_specialize (env : WindowEnvironment) (base : World) :
    env.premises.Satisfied (env.specialize base) :=
  env.premises.satisfied_specialize _

end CoreJS

end
