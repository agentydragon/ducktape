module

public import EsmSplit.CoreJS.Host.HostPremises

@[expose] public section

namespace CoreJS

/-- A HasProperty answer carries its deployment path for conflict diagnostics.
It supplies neither a Get nor a stable-read premise. -/
structure WindowProbe where
  owner : String
  key : String
  present : Bool
  source : String

/-- Window-specific overlay. Mutable slots remain owned by the underlying
startup world; fixed observations must never shadow their operations. -/
structure WindowContract where
  stable : HostPremises
  probes : List WindowProbe
  strings : List ((String × String) × String) := []

/-- Keep the first source for diagnostics. Validation requires every other
source for that key to agree, so order cannot select a different answer. -/
def WindowContract.index (c : WindowContract) : Std.HashMap (String × String) WindowProbe :=
  c.probes.foldr (fun p acc => acc.insert (p.owner, p.key) p) {}

def WindowContract.validate (c : WindowContract) : Except String Unit := do
  let byKey := c.index
  for probe in c.probes do
    if let some other := byKey[(probe.owner, probe.key)]? then
      unless other.present == probe.present do
        throw s!"{probe.source}: conflicts with {other.source}"

/-- Check an overlay against the other providers without turning their
initial observations into stable assumptions. -/
def WindowContract.withProbes (c other : WindowContract) : WindowContract :=
  { c with probes := c.probes ++ other.probes }

def WindowContract.claims (c : WindowContract) (key : String) : Bool :=
  c.probes.any (fun p => p.owner == "window" && p.key == key) || (c.stable.refs.lookup (.property "window" key)).isSome ||
    (c.stable.refs.lookup (.binding key)).isSome || (c.stable.typeofBindings.lookup key).isSome

/-- Fixed presence answers override only HasProperty on their receiver.
The underlying world owns all unclaimed operations, including mutable slots. -/
def WindowContract.specialize (c : WindowContract) (base : World) : World :=
  let byKey := c.index
  c.stable.specialize { base with
    hostGetValue := fun owner key s =>
      ((c.strings.lookup (owner, key)).map fun v => (WVal.prim (.str v), s)).orElse fun _ =>
        base.hostGetValue owner key s
    hostInObject := fun owner => base.hostInObject owner || c.probes.any (·.owner == owner)
    hostIn := fun owner key s =>
      match byKey[(owner, key)]? with
      | some probe => some (probe.present, s)
      | none => base.hostIn owner key s }

theorem WindowContract.satisfied_specialize (c : WindowContract) (base : World) :
    c.stable.Satisfied (c.specialize base) :=
  c.stable.satisfied_specialize _

end CoreJS

end
