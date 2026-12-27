module

public import CoreJS.State.World

@[expose] public section

/-! Stable world observations assumed by a certificate. -/

namespace CoreJS

/-- In any host state, this read returns exactly the indicated result and leaves
the state intact. Identity and Number-bits results are distinct constructors. -/
abbrev World.StableRead (w : World) (ref : HostRef) (value : HostValue) : Prop :=
  ∀ s, w.hostRef ref s = some (value, s)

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
      s!"typeof {name} is {value.text} without observable effects throughout initialization" ++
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
            else s!"the stable host reference {id}"
          | _ => match id with
            | IntrinsicName.array => "the intrinsic Array constructor"
            | .intrinsic .«%Array.from%» => "the intrinsic Array.from function"
            | IntrinsicName.symbol => "the intrinsic Symbol function"
            | .embedder "window" => "the same page object"
            | _ => s!"the stable host reference {id}"
      s!"{read} returns {result} without observable effects throughout initialization")

def absentRef (p : HostPremises) : HostRef → Bool
  | .binding name => p.absent name
  | _ => false

/-- Each used observation returns the specified result and preserves every host state. -/
def Satisfied (p : HostPremises) (w : World) : Prop :=
  (∀ name value,
      p.typeofBindings.lookup name = some value →
        ∀ s, w.globalTypeof name s = some (.ret (.str value.text), s)) ∧
    (∀ ref value, p.refs.lookup ref = some value → w.StableRead ref value) ∧
    (∀ id t, p.typeofIdentities.lookup id = some t → w.hostTypeof id = some t.text) ∧
    ∀ name, p.absent name = true → ∀ s, w.hostRef (.binding name) s = none

def specialize (p : HostPremises) (w : World) : World :=
  { w with
    globalTypeof := fun name s =>
      match p.typeofBindings.lookup name with
      | some value => some (.ret (.str value.text), s)
      | none => w.globalTypeof name s
    hostRef := fun ref s =>
      match p.refs.lookup ref with
      | some value => some (value, s)
      | none => if p.absentRef ref then none else w.hostRef ref s
    hostTypeof := fun id => ((p.typeofIdentities.lookup id).map TypeofTag.text).orElse fun _ => w.hostTypeof id }

theorem specialize_eq (p : HostPremises) (w : World) (h : p.Satisfied w) : p.specialize w = w := by
  have typeObs : (p.specialize w).globalTypeof = w.globalTypeof := by
    funext name s
    cases he : p.typeofBindings.lookup name with
    | none => simp [specialize, he]
    | some value => simpa [specialize, he] using (h.1 name value he s).symm
  have refObs : (p.specialize w).hostRef = w.hostRef := by
    funext ref s
    cases he : p.refs.lookup ref with
    | none =>
      cases ref with
      | binding name =>
        by_cases gone : p.absent name = true
        · simp [specialize, he, absentRef, gone, h.2.2.2 name gone s]
        · simp [specialize, he, absentRef, gone]
      | _ => simp [specialize, he, absentRef]
    | some identity => simpa [specialize, he] using (h.2.1 ref identity he s).symm
  have hostObs : (p.specialize w).hostTypeof = w.hostTypeof := by
    funext id
    cases he : p.typeofIdentities.lookup id with
    | none => simp [specialize, he]
    | some t => simpa [specialize, he] using (h.2.2.1 id t he).symm
  exact congr (congr (congrArg (fun f g h => {w with globalTypeof := f, hostRef := g, hostTypeof := h})
    typeObs) refObs) hostObs

theorem satisfied_specialize (p : HostPremises) (w : World) : p.Satisfied (p.specialize w) := by
  exact ⟨fun _ _ h _ => by simp [specialize, h], fun _ _ h _ => by simp [specialize, h],
    fun _ _ h => by simp [specialize, h],
    fun _ h _ => by
      have unread := h
      simp only [absent, Bool.and_eq_true, Option.isNone_iff_eq_none] at unread
      simp [specialize, unread.2, absentRef, h]⟩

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
