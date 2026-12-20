module

public import EsmSplit.CoreJS.Machine.MachineExpression
public import EsmSplit.CoreJS.StableIntrinsicRecognition

public section

namespace CoreJS.Machine

variable {w : World} {s : State w} {env : Env}

/-- A stable global binding yields its host identity directly only outside
the realm's heap-backed identities. -/
theorem Evaluates.stableBinding {binding identity : String}
    (read : w.StableRead (.binding binding) (.identity identity))
    (plain : modeledRealmAddr? (.host identity) = none) :
    Evaluates s env (.prim (.globalRef binding) []) 3 (.host identity) s :=
  fun k n => resumeValue (m := readObservedRef (.binding binding))
    (congrFun (read.readObservedRef_eq_pure plain) s) k n

theorem Evaluates.intrinsic {d : StableIntrinsic} (hw : d.Satisfied w) (direct : d.DirectRead) :
    Evaluates s env d.readExpr 7 d.property.value.val s := by
  obtain ⟨route, owner, value⟩ := direct
  exact Evaluates.member (Evaluates.stableBinding hw.1 owner)
    fun _ => congrFun (StableIntrinsic.member_ok hw route value) s

/-- Evaluate the property reference before its single argument. The method
call retains the receiver and the literal key needs no user conversion. -/
theorem Evaluates.registry {d : StableIntrinsic} (hw : d.Satisfied w) (direct : d.DirectRead)
    (registry : d.property.value = .identity IntrinsicName.symbolFor) (text : JSString) :
    Evaluates s env (d.registryExpr text) 13 (.symbol (.registered text)) s := by
  intro k n
  obtain ⟨route, owner, value⟩ := direct
  let base := Val.host d.binding.identity.handle
  change run (n+9+3) (.expr env (.prim (.globalRef d.binding.name) []),
    .methodBase env (.str d.property.key) [.str text] :: k) s = _
  rw [Evaluates.stableBinding hw.1 owner]
  have member := StableIntrinsic.member_ok hw route value
  rw [registry] at member
  change ((Next.over k <$> guarded (do
    let f ← hostMember d.binding.identity.handle d.property.key
    pure (.args env [.str text], [.callArgs f base]))) >>= run (n+6)) s = _
  rw [member]
  change ((Next.over k <$> guarded (do
    give (.val (← call n (.host IntrinsicName.symbolFor) base [.str text])))) >>= run n) s = _
  cases n with
  | zero => rfl
  | succ n => exact resumeValue (m := call (n+1) (.host IntrinsicName.symbolFor) base [.str text]) (by rfl) k (n+1)

end CoreJS.Machine

namespace CoreJS.StableIntrinsic

/-- The exact value and transition count of the selected expression. The
result is independent of the lexical environment and the reached store. -/
structure Result (d : StableIntrinsic) (e : Expr) where
  value : Val
  cost : Nat
  read : ∀ {w}, d.Satisfied w → ∀ (s : State w) env, Machine.Evaluates s env e cost value s

@[expose] def ValueShape.result {d e} : ValueShape d e → Result d e
  | .read direct => ⟨_, 7, fun hw _ _ => Machine.Evaluates.intrinsic hw direct⟩
  | .registry direct same text =>
    ⟨_, 13, fun hw _ _ => Machine.Evaluates.registry hw direct same text⟩
  | .divide direct (bits := bits) number denominator =>
    ⟨.num (Float.ofBits bits / denominator), 11, by
      intro w hw s env
      have left := Machine.Evaluates.intrinsic (env := env) (s := s) hw direct
      rw [number] at left
      exact Machine.Evaluates.binary left (i := 7) (j := 1) (y := .num denominator)
        (fun _ _ => rfl) (fun _ => rfl)⟩

end CoreJS.StableIntrinsic

end
