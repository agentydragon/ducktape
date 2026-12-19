module

import Operations.PairedComparison
import Operations.MixedBatchFixture

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations MixedBatchFixture

public def main : IO Unit := do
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
