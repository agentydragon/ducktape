module

public import EsmSplit.CoreJS.ArgumentRead
public import EsmSplit.CoreJS.Eval
public import EsmSplit.CoreJS.ObjectFrame

@[expose] public section

/-! Reachability across initialization of the outer binding of a named class.
The lexical self binding is allocated after module instantiation, even when the
class and its outer binding share an allocation region. -/

namespace CoreJS

/-- Class creation installs ordinary methods whose keys are string literals. A method's
body may contain arbitrary code and capture its class's inner lexical name. -/
def literalMethods : List ClassMember → Bool
  | [] => true
  | .method _ (.str _) f :: rest => !f.self && literalMethods rest
  | _ => false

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

private theorem methodsFrame {r source} (nz : r ≠ 0) (env : Env) (safe : Env.Safe (ArgumentEnvelope r source) env)
    (c p : Addr) (hc : ArgumentEnvelope r source (.obj c)) (hp : ArgumentEnvelope r source (.obj p)) :
    ∀ n ms, literalMethods ms = true →
      ReachFrame (fun _ => True) r (· = source) [] (ArgumentEnvelope r source) (fun _ => True)
        (evalMembers n env p c ms : M W _) := by
  intro n
  induction n with
  | zero => intro _ _; exact reachFrame_fuel
  | succ n ih =>
    intro ms hm
    cases ms with
    | nil => exact reachFrame_pure _ _ _ _ _ trivial
    | cons m ms =>
      cases m <;> try simp only [literalMethods, Bool.false_eq_true] at hm
      case method static k f =>
        cases k <;> simp only [literalMethods, Bool.false_eq_true, Bool.and_eq_true, Bool.not_eq_true'] at hm
        rename_i key
        unfold evalMembers
        let home := if static then c else p
        have hh : ArgumentEnvelope r source (.obj home) := by cases static <;> assumption
        have keyFrame : ReachFrame (fun _ => True) r (· = source) [] (ArgumentEnvelope r source) (SafeVal (ArgumentEnvelope r source))
            (evalExpr n env (.str key) : M W Val) := by
          cases n
          · exact reachFrame_fuel
          · exact reachFrame_pure _ _ _ _ _ (by simp [SafeVal, Val.nodes])
        apply keyFrame.bind
        intro v _
        apply (reachFrame_toKey r (· = source) [] (ArgumentEnvelope r source) v).bind
        intro k _
        have method : ReachFrame (fun _ => True) r (· = source) [] (ArgumentEnvelope r source) (SafeVal (ArgumentEnvelope r source))
            (makeClassMethod env home k "" f : M W Val) := by
          rcases k with _ | (_ | _ | _) <;> unfold makeClassMethod
          case symbol.registered | symbol.fresh => exact reachFrame_unknown _ _ _ _ _ _
          all_goals
            apply reachFrame_makeFuncWithScope (displayName := _) ArgumentEnvelope.away
              (fun kind => ArgumentEnvelope.obj _ (show kind.instanceProto.region ≠ r by cases kind <;> exact Ne.symm nz))
              (fun func => ArgumentEnvelope.obj _ (show func.intrinsicProto.region ≠ r by
                unfold Func.intrinsicProto
                repeat' split
                all_goals exact Ne.symm nz))
              (fun obj h => reachFrame_alloc obj h fun a ha => ArgumentEnvelope.obj a ha.1)
            rw [hm.1]
            exact reachFrame_pure _ _ _ _ _ (safe.setHome _ (by simpa using hh))
        apply method.bind
        intro mval hv
        apply (reachFrame_defineOwn ArgumentEnvelope.away hh _ _ ?_).bind
        · intro _ _
          exact (ih ms hm.2).bind fun keys _ => reachFrame_pure _ _ _ _ keys trivial
        · exact ⟨by simpa using hv, by simp, by simp⟩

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

/-- From every reachable input satisfying the lexical and heap checks, class
creation returns an admissible object and preserves the closed envelope. -/
theorem classBinding_access {r source} {s t : State W} {v : Val} (nz : r ≠ 0)
    (env : Env) (name : DisplayName) (self : Bool) (ctor : Func) (ms : List ClassMember)
    (hm : literalMethods ms = true) (safe : Env.Safe (ArgumentEnvelope r source) env)
    (access : Access [] (ArgumentEnvelope r source) s) (allocated : (s.cellAt source).isSome) (hr : s.region ≠ r)
    (n : Nat) (run : evalExpr n env (.cls name self ctor ms) s = .ok v t) :
    SafeVal (ArgumentEnvelope r source) v ∧ Access [] (ArgumentEnvelope r source) t := by
  cases n with
  | zero => cases run
  | succ n =>
    change (selfScope env self name.spelling >>= fun e => buildBaseClass (evalExpr n) (evalMembers n) e name self ctor ms) s = .ok v t at run
    obtain ⟨e, mid, hs, hc⟩ := bind_ok run
    obtain ⟨he, hmid, reg⟩ := selfScope_access safe access allocated hr hs
    have body := classAfterScope_frame (evalExpr n) (evalMembers n)
      (G := fun _ => True) (W := W) (cells := []) ArgumentEnvelope.away
      (fun a h => ArgumentEnvelope.obj a h.1) (ArgumentEnvelope.obj _ (Ne.symm nz)) (ArgumentEnvelope.obj _ (Ne.symm nz)) e he name self ctor ms
      (fun p c hp hc => methodsFrame nz e he c p hc hp n ms hm)
      (fun c keys env _ _ => by rw [noStatic hm keys]; exact reachFrame_pure _ _ _ _ () trivial)
    have ok := body.accessible mid hmid ⟨reg ▸ hr, trivial⟩
    rwa [hc] at ok

end CoreJS

end
