module

public import EsmSplit.CoreJS.ArgumentRead
public import EsmSplit.CoreJS.ClassMethodShape
public import EsmSplit.CoreJS.ObjectFrame

@[expose] public section

/-! Reachability across initialization of the outer binding of a named class.
The lexical self binding is allocated after module instantiation, even when the
class and its outer binding share an allocation region. -/

namespace CoreJS

private theorem noStatic {ms : List ClassMember} (hm : literalMethods ms = true) :
    ∀ keys, staticInitializers ms keys = [] := by
  apply staticInitializers_plain
  induction ms with
  | nil => rfl
  | cons m ms ih =>
    cases m <;> try simp only [literalMethods, Bool.false_eq_true] at hm
    case method static k f =>
      cases k <;> simp only [literalMethods, Bool.false_eq_true, Bool.and_eq_true] at hm
      exact ih hm.2

private theorem selfScope_access {r source} {env localEnv : Env} {name : Name} {self : Bool} {s t : State W}
    (safe : Env.Safe (ArgumentEnvelope r source) env) (access : Access [] (ArgumentEnvelope r source) s)
    (allocated : (s.cellAt source).isSome) (hr : s.region ≠ r)
    (run : selfScope env self name s = .ok localEnv t) :
    (Env.Safe (ArgumentEnvelope r source) localEnv) ∧ Access [] (ArgumentEnvelope r source) t ∧ t.region = s.region := by
  cases self with
  | false => cases run; exact ⟨safe, access, rfl⟩
  | true =>
    simp only [selfScope, ↓reduceIte, declare, newCells, bind_assoc, pure_bind] at run
    obtain ⟨a, mid, ha, last⟩ := bind_ok run
    cases last
    have fresh := (newCell_ok ha).1
    have ne : a ≠ source := by rintro rfl; simp [fresh] at allocated
    have member := ArgumentEnvelope.cell (source := source) a ((newCell_region ha).symm ▸ hr) ne
    unfold newCell at ha
    split at ha <;> cases ha
    rename_i bs hbs
    refine ⟨?_, ⟨access.handed, access.supplied, ?_⟩, rfl⟩
    · intro node hn
      simp only [Env.nodes, List.cons_append, List.nil_append, List.map_cons, List.cons_append, List.mem_cons] at hn
      exact hn.elim (fun eq => eq ▸ member) (safe node)
    · intro src dst hs edge
      cases edge with
      | obj ho hn => exact access.closed _ _ hs (.obj ho hn)
      | cell h hn =>
        rw [cellAt_push hbs] at h
        split at h
        · cases h; cases hn
        · exact access.closed _ _ hs (.cell h hn)

/-- Class creation preserves the outer binding's envelope when its member
installer does. Literal methods have no static initializers. -/
theorem classBinding_request_access {r source} {s t : State W} {v : Val} (nz : r ≠ 0)
    (eval : Env → Expr → M W Val)
    (install : Env → Addr → Addr → List ClassMember → M W (List (Bool × PropertyKey)))
    (env : Env) (name : DisplayName) (self : Bool) (ctor : Func) (ms : List ClassMember)
    (hm : literalMethods ms = true) (safe : Env.Safe (ArgumentEnvelope r source) env)
    (access : Access [] (ArgumentEnvelope r source) s) (allocated : (s.cellAt source).isSome) (hr : s.region ≠ r)
    (framed : ∀ e, Env.Safe (ArgumentEnvelope r source) e → ∀ p c,
      ArgumentEnvelope r source (.obj p) → ArgumentEnvelope r source (.obj c) →
      ReachFrame (fun _ => True) r (· = source) [] (ArgumentEnvelope r source) (fun _ => True) (install e p c ms))
    (run : (selfScope env self name.spelling >>= fun e => buildBaseClass eval install e name self ctor ms) s = .ok v t) :
    SafeVal (ArgumentEnvelope r source) v ∧ Access [] (ArgumentEnvelope r source) t := by
  obtain ⟨e, mid, hs, hc⟩ := bind_ok run
  obtain ⟨he, hmid, reg⟩ := selfScope_access safe access allocated hr hs
  have body := classAfterScope_frame eval install
    (G := fun _ => True) (W := W) (cells := []) ArgumentEnvelope.away
    (fun a h => ArgumentEnvelope.obj a h.1) (ArgumentEnvelope.obj _ (Ne.symm nz)) (ArgumentEnvelope.obj _ (Ne.symm nz)) e he name self ctor ms
    (framed e he)
    (fun c keys env _ _ => by rw [noStatic hm keys]; exact reachFrame_pure _ _ _ _ () trivial)
  have ok := body.accessible mid hmid ⟨reg ▸ hr, trivial⟩
  rwa [hc] at ok

end CoreJS

end
