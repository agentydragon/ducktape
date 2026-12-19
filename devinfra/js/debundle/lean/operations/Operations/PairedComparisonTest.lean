module

import Operations.PairedComparison
import Operations.MixedBatchFixture
import Operations.AlignedScalarFixture

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations MixedBatchFixture

/-- Exercise the old gate and the reused evidence on the very same linked attempt. -/
@[noinline] private def reference (s : GraphState) (a : MotionAttempt s) : Except Refusal Unit := do
  let _ ← (CommonValidator.check a.pair).mapError Refusal.ofReason
  let _ ← a.checkExports.get
  return ()

@[noinline] private def reused (s : GraphState) (a : MotionAttempt s) : Except Refusal Unit := do
  let _ ← PairedComparison.certify s a.pair a.checkExports
  return ()

private def entryOnly : IO Unit := do
  let entry := "main.mjs"
  let input ← IO.ofExcept (add {} entry AlignedScalarFixture.sourceText)
  let s ← IO.ofExcept ((GraphState.init [] entry input).mapError toString)
  let dep := "values.mjs"
  let moves : List MoveOperation := [⟨entry, dep, [0,1,2], .exact []⟩]
  let a ← IO.ofExcept ((s.observeBeforeMotion [] moves [(entry,[dep])] .checked false).mapError (·.reason))
  discard <| IO.ofExcept ((reused s a).mapError (·.reason))
  discard <| IO.ofExcept ((reference s a).mapError (·.reason))
  -- Repoint a free import without changing its statement or its entry's public name.
  let q ← IO.ofExcept (AlignedScalarFixture.targetProgram true)
  let redirected ← IO.ofExcept (checkProbePair s.installed q)
  unless exportsMatchFrom redirected.before redirected.after do throw (IO.userError "expected equal entry exports")
  let gate : ExportGate s q := Thunk.mk fun _ => .error (Refusal.ofReason "motion did not refuse first")
  let .error why := PairedComparison.certify s redirected gate | throw (IO.userError "accepted redirected import")
  unless why.reason == "candidate row mismatch" do throw (IO.userError why.reason)

public def main (args : List String) : IO Unit := do
  entryOnly
  if args == ["profile"] then return
  for hidden in [true, false] do
    let s ← IO.ofExcept (fixture hidden)
    for reversed in [false, true] do
      let req := [(library, if reversed then [right, left] else [left, right])]
      for retain in [false, true] do
        match seen : s.observeBeforeMotion [] moves req .checked retain with
        | .error why => throw (IO.userError why.reason)
        | .ok a =>
          have ⟨_installed, _placed⟩ := GraphState.observeBeforeMotion_placement seen
          have ⟨_program, _planned⟩ := GraphState.observeBeforeMotion_parts seen
          let alt := PairedComparison.certify s a.pair a.checkExports
          match hidden, reversed, a.resume.get, alt with
          | true, false, .ok .allOutcomes, .ok proof =>
            have _all := (proof.motion.exactLayout s.promises).allOutcomes
            have _checkpoint := proof.motion.checkpoint
            have _entry : SameExports s.installed a.candidate := proof.entry
            have _public : PreservesPublicExports s.before.modules s.installed a.candidate := proof.publicExports
            pure ()
          | false, false, .error lhs, .error rhs =>
            unless lhs.reason == rhs.reason && rhs.scheduleFailure.isNone &&
                rhs.reason.contains "extra 1" && rhs.reason.contains "hidden" do throw (IO.userError rhs.reason)
          | _, true, .error lhs, .error rhs =>
            unless lhs.scheduleFailure.isSome && rhs.reason == "conflicting schedule" do throw (IO.userError rhs.reason)
          | _, _, _, _ => throw (IO.userError s!"wrong outcome: hidden={hidden} reversed={reversed} retain={retain}")
