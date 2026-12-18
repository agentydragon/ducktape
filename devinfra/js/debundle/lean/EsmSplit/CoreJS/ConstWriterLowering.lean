module

public import EsmSplit.CoreJS.ConstWriterBridge

@[expose] public section

namespace CoreJS.ConstWriterLowering

open ConstWriterEntry LinkedBehavior

/-- Inspect the entire input, including modules outside the execution order.
An entry that just reexports a co-moved pair contributes no body. -/
def bodies (p : Program) :=
  p.modules.filterMap fun m => if m.body.isEmpty then none else some m.body

/-- Both forms keep the original identities, function name and source site. -/
def rows {p : Program} (h : Source p) (target : Target) : List (Nat × Stmt) :=
  [(h.initId, .decl .const h.x (.num h.n)),
   (h.writerId, .funDecl (.mk h.label .normal h.self []
      [.expr (.assign target (.num h.m))] h.site))]

def normalized {p : Program} (src : Source p) : Program :=
  {p with modules := p.modules.map fun m =>
    if m.body.isEmpty then m else {m with body := rows src (.frozen src.x)}}

/-- The actual linked source supplies both the initialized address and the
captured address. Check the *unlinked* bodies too: a hidden third unit or a
writer in a different module must not acquire this local representation. -/
structure Local (p : Program) where
  source : Source p
  exactBody : bodies p = [rows source (.var source.x)]
  bridge : Bridge source (normalized source)

def check? (p : Program) : Option (Local p) := do
  -- Avoid linking unrelated programs or an already frozen import.
  let [[(_, .decl .const _ (.num _)),
        (_, .funDecl (.mk _ .normal _ [] [.expr (.assign (.var _) (.num _))] _))]] := bodies p
    | none
  let h ← ConstWriterEntry.check? p
  let ⟨same⟩ ← SyntaxMatch.listEq (SyntaxMatch.listEq SyntaxMatch.unitEq)
    (bodies p) [rows h (.var h.x)]
  return ⟨h, same, ← bridge? h (normalized h)⟩

def Local.program {p : Program} (h : Local p) : Program := normalized h.source

/-- Run separately on each raw decode. Failure keeps the original targets
(in particular any early local assignment still goes through writeVar). -/
def lower (p : Program) : Program :=
  match check? p with
  | none => p
  | some h => h.program

/-- A changed result always carries entry evidence for this very input. -/
theorem lower_changed {p : Program} (changed : lower p ≠ p) :
    ∃ h : Local p, check? p = some h ∧ lower p = h.program := by
  cases eq : check? p with
  | none => exact False.elim (changed (by simp [lower, eq]))
  | some h => exact ⟨h, rfl, by simp [lower, eq]⟩

/-- Enter either body in the checked closure's captured scope. Immediately
after normal startup both targets fail at the same strict PutValue, even
under a continuation. This does not identify the two raw closure objects. -/
theorem Local.assignment {p : Program} (h : Local p) (w : World) (d : Display)
    (args : List Val) (stack : List Machine.Frame) (fuel : Nat) :
    let src := h.source
    let run := fun target =>
      (enterFunction (.mk src.label .normal src.self [] [.expr (.assign target (.num src.m))] src.site)
          src.closed .undef args >>= fun inner =>
        Machine.run fuel (.expr inner (.assign target (.num src.m)), stack)) (src.after w d)
    run (.var src.x) = run (.frozen src.x) := by
  intro src run
  have frozen : (enterFunction (.mk src.label .normal src.self []
      [.expr (.assign (.frozen src.x) (.num src.m))] src.site) src.closed .undef args : M w Env) =
      pure {src.closed with this := .undef} := src.entry w args
  simp only [run, frozen, src.entry w args, pure_bind]
  exact machineAssignment (inner := {src.closed with this := .undef})
    src.captures (src.initialized w d) src.m stack fuel

end CoreJS.ConstWriterLowering

end
