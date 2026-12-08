import EsmSplit.CoreJS.HostProfile

/-! Opt-in observations for executable worlds. An unanswered lookup is not a
JavaScript `undefined`. A world can supply it from another layer, or stop. -/

namespace CoreJS

structure RealmObservations where
  read : HostRef → Option HostValue := fun _ => none
  globalTypeof : String → Option String := fun _ => none
  hostTypeof : String → Option String := fun _ => none

namespace RealmObservations

/-- Each selected observation is a premise on the world, including absence of
side effects for reads. Selecting a catalog does not establish these premises. -/
structure Satisfied (r : RealmObservations) (w : World) : Prop where
  read : ∀ {ref value}, r.read ref = some value → w.StableRead ref value
  globalTypeof : ∀ {name t}, r.globalTypeof name = some t →
    ∀ s, w.globalTypeof name s = some (.ret (.str t), s)
  hostTypeof : ∀ {id t}, r.hostTypeof id = some t → w.hostTypeof id = some t

/-- Fill only unanswered lookups from the second layer. -/
def orElse (a b : RealmObservations) : RealmObservations where
  read := fun ref => (a.read ref).orElse fun _ => b.read ref
  globalTypeof := fun name => (a.globalTypeof name).orElse fun _ => b.globalTypeof name
  hostTypeof := fun id => (a.hostTypeof id).orElse fun _ => b.hostTypeof id

end RealmObservations
end CoreJS
