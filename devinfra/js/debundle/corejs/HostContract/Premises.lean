module

public import CoreJS.State.World
public import CoreJS.Runtime.ECMAScript.SpecRealm.Table

@[expose] public section

/-! Initial world observations assumed by a certificate. -/

namespace CoreJS

/-- In the initial host state, this read returns exactly the indicated result and leaves
the state intact. Identity and Number-bits results are distinct constructors. -/
abbrev World.InitialRead (w : World) (ref : HostRef) (value : HostValue) : Prop :=
  w.hostRef ref w.init = some (value, w.init)

/-- The observations used by a certificate, independent of the selected decoding profile. -/
structure HostPremises where
  typeofBindings : List (String × TypeofTag) := []
  refs : List (HostRef × HostValue) := []
  typeofIdentities : List (HostIdentity × TypeofTag) := []
  deriving DecidableEq

namespace HostPremises

def bindings (rows : List (String × HostIdentity)) : List (HostRef × HostValue) :=
  rows.map fun (n,id) => (.binding n, .identity id)

def sameNames (names : List String) := names.map fun n => (n,HostIdentity.embedder n)

def types {α : Type} (tag : TypeofTag) (names : List α) : List (α × TypeofTag) :=
  names.map fun name => (name, tag)

/-- `typeof name` is `"undefined"` and no row reads `name`, so the host has no such binding. -/
def absent (p : HostPremises) (name : String) : Bool :=
  p.typeofBindings.lookup name == some .undefined && (p.refs.lookup (.binding name)).isNone

def assumptions (p : HostPremises) : List String :=
  (p.typeofBindings.map fun (name, value) =>
      s!"typeof {name} is {value.text} without observable effects at entry" ++
        if p.absent name then ", and the host has no binding of that name" else "") ++
    (p.typeofIdentities.map fun (id, t) => s!"typeof the host value {id} is {t.text}") ++
    (p.refs.map fun (ref, value) =>
      let read := match ref with
        | .binding name => name
        | .property receiver key => toString receiver ++ "." ++ key
        | .importMeta key => "import.meta." ++ key
      let result := match value with
        | .undef => "undefined"
        | .number bits => s!"the Number with binary64 bits {bits.toNat}"
        | .identity id =>
          match ref with
          | .property IntrinsicName.symbol k =>
            if (WellKnownSymbol.ofMember? k).any (fun (sym : WellKnownSymbol) => HostIdentity.intrinsic (.ofHandle sym.identity) == id) then s!"the well-known {k} symbol"
            else s!"the host reference {id}"
          | _ => match id with
            | IntrinsicName.array => "the intrinsic Array constructor"
            | .intrinsic .«%Array.from%» => "the intrinsic Array.from function"
            | IntrinsicName.symbol => "the intrinsic Symbol function"
            | .embedder "window" => "the same page object"
            | _ => s!"the host reference {id}"
      s!"{read} returns {result} without observable effects at entry")

def absentRef (p : HostPremises) : HostRef → Bool
  | .binding name => p.absent name
  | _ => false

/-- Each used observation returns the specified result and preserves the initial host state. -/
def Satisfied (p : HostPremises) (w : World) : Prop :=
  (∀ name value,
      p.typeofBindings.lookup name = some value →
        w.globalTypeof name w.init = some (.ret (.str value.text), w.init)) ∧
    (∀ ref value, p.refs.lookup ref = some value → w.InitialRead ref value) ∧
    (∀ id t, p.typeofIdentities.lookup id = some t → w.hostTypeof id = some t.text) ∧
    ∀ name, p.absent name = true → w.hostRef (.binding name) w.init = none ∧
      w.bindingValue name w.init = none


/-- State of the owned data properties in one reference run. The base world
retains its private state. Writes here are independent of the representation
of that state and survive re-entry and abrupt completion. -/
structure Realm (σ : Type) where
  base : σ
  writes : List (HostRef × HostWrite) := []

def Realm.store (r : Realm σ) (ref : HostRef) (v : HostWrite) : Realm σ :=
  { r with writes := (ref, v) :: r.writes.filter (·.1 != ref) }

/-- A pair of global-object and identifier observations in the same realm
names a single storage location. Never resolve an arbitrary embedder name
as an intrinsic from its spelling. -/
def canonical (w : World) (owner : HostIdentity) : HostIdentity :=
  ((w.hostObject owner).map (·.identity)).getD owner

def location (w : World) : HostRef → HostRef
  | .property owner key =>
    match canonical w owner with
    | .embedder "globalThis" | .embedder "window" => .binding key
    | id => .property id key
  | ref => ref

/-- A property promised under another handle and a typeof-only fact about
the corresponding global also prevent a delegated write hiding behind an
entry answer. -/
def owns (p : HostPremises) (w : World) (ref : HostRef) : Bool :=
  (p.refs.lookup ref).isSome ||
  p.refs.any (fun (candidate, _) => location w candidate == ref) ||
  match ref with
  | .binding key => (p.typeofBindings.lookup key).isSome
  | _ => false

def writableData (key : String) (properties : List SpecRealm.Property) : Bool :=
  properties.any fun
    | .data (.str k) _ true _ _ => k == key
    | _ => false

def writable : HostRef → Bool
  | .binding key => writableData key SpecRealm.globalProperties
  | .property (.intrinsic (.row i)) key =>
    SpecRealm.objects[i]?.any (fun obj => writableData key obj.properties)
  | _ => false

def Realm.advance (r : Realm σ) (reply : α × σ) : α × Realm σ :=
  (reply.1, { r with base := reply.2 })

def direct : HostWrite → Option HostValue
  | .host id => some (.identity id)
  | .prim .undef => some .undef
  | .prim (.num n) => some (.number n.toBits)
  | _ => none

def tag? (hostTypeof : HostIdentity → Option String) : HostWrite → Option String
  | .host id => hostTypeof id
  | .prim .undef => some "undefined"
  | .prim .null => some "object"
  | .prim (.num _) => some "number"
  | .prim (.bigint _) => some "bigint"
  | .prim (.bool _) => some "boolean"
  | .prim (.str _) => some "string"
  | .handle _ callable => some (if callable then "function" else "object")

/-- Build a concrete reference execution. The initialized slots belong to
this realm; `w` supplies services and private state for everything else.
A private step, conversation reply or getter cannot write a realm slot by
changing that private state. It must ask the evaluator to write or re-enter
JavaScript, or decline if those effects cannot be expressed. In particular
this adapter cannot replay a service that independently maintains a second
copy of the global object. See `Realm.advance` and `Realm.store`.

The general theorem instead ranges over all worlds satisfying `Satisfied`.
Such worlds can change a binding in any reply, even without re-entry
(`HostPromise.admits_effectful_replacement`). -/
def startupWorld (p : HostPremises) (w : World) : World :=
  { w with
    σ := Realm w.σ
    init := { base := w.init }
    step := fun fn this args s => s.advance (w.step fn this args s.base)
    talk := fun msg s => s.advance (w.talk msg s.base)
    integerElement := fun view i s => w.integerElement view i s.base
    hostInObject := fun owner => w.hostInObject owner || match canonical w owner with
      | .intrinsic _ | .embedder "window" | .embedder "globalThis" => true
      | _ => false
    hostIn := fun owner key s =>
      if (s.writes.lookup (location w (.property owner key))).isSome then some (true, s)
      else (w.hostIn owner key s.base).map s.advance
    globalTypeof := fun name s =>
      match s.writes.lookup (.binding name) with
      | some value => (tag? w.hostTypeof value).map fun tag => (.ret (.str tag), s)
      | none =>
        match p.typeofBindings.lookup name with
        | some value => some (.ret (.str value.text), s)
        | none => (w.globalTypeof name s.base).map s.advance
    hostRef := fun ref s =>
      match s.writes.lookup (location w ref) with
      | some v => (direct v).map (·, s)
      | none =>
        match p.refs.lookup ref with
        | some value => some (value, s)
        | none => if p.absentRef ref then none else (w.hostRef ref s.base).map s.advance

    bindingValue := fun key s =>
      match s.writes.lookup (.binding key) with
      | some v => some (v.value, s)
      | none => if p.absent key then none else (w.bindingValue key s.base).map s.advance
    hostSet := fun owner key v s =>
      let ref := location w (.property owner key)
      if p.owns w ref then
        if writable ref then some (.ret .undef, s.store ref v) else none
      else (w.hostSet owner key v s.base).map s.advance
    hostGetValue := fun owner key s =>
      match s.writes.lookup (location w (.property owner key)) with
      | some v => some (v.value, s)
      | none => (w.hostGetValue owner key s.base).map s.advance
    hostTypeof := fun id => ((p.typeofIdentities.lookup id).map TypeofTag.text).orElse fun _ => w.hostTypeof id }

theorem satisfied_startupWorld (p : HostPremises) (w : World) : p.Satisfied (p.startupWorld w) := by
  exact ⟨fun _ _ h => by simp [startupWorld, h], fun _ _ h => by simp [World.InitialRead, startupWorld, h],
    fun _ _ h => by simp [startupWorld, h],
    fun _ h => by
      have unread := h
      simp only [absent, Bool.and_eq_true, Option.isNone_iff_eq_none] at unread
      simp [startupWorld, unread.2, absentRef, h]⟩

private theorem lookup_subset [BEq α] [LawfulBEq α] [BEq β] [LawfulBEq β]
    {a b : List (α × β)} (rows : a.all (fun (k,v) => b.lookup k == some v) = true)
    {k v} (found : a.lookup k = some v) : b.lookup k = some v := by
  obtain ⟨pre, post, rfl, _⟩ := List.lookup_eq_some_iff.mp found
  exact eq_of_beq (List.all_eq_true.mp rows (k,v) (by simp))

def covers (p q : HostPremises) : Bool :=
  q.typeofBindings.all (fun (n,t) => p.typeofBindings.lookup n == some t) &&
  q.typeofBindings.all (fun (n,t) => t != .undefined || p.absent n) &&
  q.refs.all (fun (r,v) => p.refs.lookup r == some v) &&
  q.typeofIdentities.all (fun (n,t) => p.typeofIdentities.lookup n == some t)

theorem Satisfied.of_covers {p q : HostPremises} {w : World} (h : p.Satisfied w)
    (sub : p.covers q = true) : q.Satisfied w := by
  obtain ⟨⟨⟨g,a⟩,r⟩,t⟩ := (by simpa only [covers, Bool.and_eq_true] using sub :
    ((_ ∧ _) ∧ _) ∧ _)
  exact ⟨fun n v hv => h.1 n v (lookup_subset g hv),
    fun n v hv => h.2.1 n v (lookup_subset r hv),
    fun n v hv => h.2.2.1 n v (lookup_subset t hv), fun n gone => by
      simp only [absent, Bool.and_eq_true, beq_iff_eq] at gone
      obtain ⟨pre, post, rows, _⟩ := List.lookup_eq_some_iff.mp gone.1
      have := List.all_eq_true.mp a (n, .undefined) (by simp [rows])
      exact h.2.2.2 n (by simpa using this)⟩

end HostPremises

end CoreJS

end
