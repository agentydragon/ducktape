import EditorInit.ReactRoot

open CoreJS
open EditorInit

private def firstDraw : RandomDraw :=
  { bits := 0x3fe0000000000000, radix36 := "0.i" }

private def secondDraw : RandomDraw :=
  { bits := 0x3fd0000000000000, radix36 := "0.9" }

private def deployment : Deployment :=
  { random := #[firstDraw, secondDraw] }

private def isPrimitive (value : Option WVal) (expected : Primitive) : Bool :=
  match value with
  | some (.prim actual) => actual == expected
  | _ => false

private def isHandle (value : Option WVal) (expected : Nat) : Bool :=
  match value with
  | some (.handle actual) => actual == expected
  | _ => false

private def isRetUndef : Option (HostResult × ReactRoot.State) → Bool
  | some (.ret .undef, _) => true
  | _ => false

private def check (condition : Bool) (message : String) : IO Unit := do
  unless condition do throw (IO.userError message)

def main : IO Unit := do
  let rootKey := "__reactContainer$i"
  let listeningKey := "_reactListening9"
  check (ReactRoot.reactContainerKey deployment == some rootKey)
    "container key did not use the first captured radix-36 spelling"
  check (ReactRoot.reactListeningKey deployment == some listeningKey)
    "listening key did not use the second captured radix-36 spelling"

  let empty : ReactRoot.State := {}
  check (isPrimitive (ReactRoot.getExpando deployment empty "root" rootKey) .undef)
    "an absent root container marker did not read as undefined"
  check (isPrimitive (ReactRoot.getExpando deployment empty "root" listeningKey) .undef)
    "an absent root listening marker did not read as undefined"
  check (isPrimitive (ReactRoot.getExpando deployment empty "document" listeningKey) .undef)
    "an absent document listening marker did not read as undefined"

  let containerWrite := ReactRoot.setExpandoHandle deployment empty "root" rootKey 17 false
  check (isRetUndef containerWrite) "writing the root container marker did not return undefined"
  let some (.ret .undef, withContainer) := containerWrite
    | throw (IO.userError "root container marker write was refused")
  check (withContainer.rootContainer == some (17, false))
    "root container marker did not retain its handle and callability"
  check (isHandle (ReactRoot.getExpando deployment withContainer "root" rootKey) 17)
    "root container marker read did not return the known handle"

  let rootFlagWrite :=
    ReactRoot.setExpandoPrimitive deployment withContainer "root" listeningKey (.bool true)
  check (isRetUndef rootFlagWrite) "writing the root listening marker did not return undefined"
  let some (.ret .undef, withRootFlag) := rootFlagWrite
    | throw (IO.userError "root listening marker write was refused")
  let documentFlagWrite :=
    ReactRoot.setExpandoPrimitive deployment withRootFlag "document" listeningKey (.bool true)
  check (isRetUndef documentFlagWrite) "writing the document listening marker did not return undefined"
  let some (.ret .undef, withFlags) := documentFlagWrite
    | throw (IO.userError "document listening marker write was refused")
  check (isPrimitive (ReactRoot.getExpando deployment withFlags "root" listeningKey) (.bool true) &&
      isPrimitive (ReactRoot.getExpando deployment withFlags "document" listeningKey) (.bool true))
    "root or document listening marker did not retain its true flag"

  check ((ReactRoot.getExpando deployment withFlags "document" rootKey).isNone &&
      (ReactRoot.getExpando deployment withFlags "root" "__reactContainer$wrong").isNone &&
      (ReactRoot.getExpando deployment withFlags "root" "_reactListeningwrong").isNone &&
      (ReactRoot.getExpando deployment withFlags "window" listeningKey).isNone)
    "an unsupported owner or marker key was read as a modeled property"
  check ((ReactRoot.setExpandoPrimitive deployment empty "window" listeningKey (.bool true)).isNone &&
      (ReactRoot.setExpandoPrimitive deployment empty "root" rootKey (.bool true)).isNone &&
      (ReactRoot.setExpandoPrimitive deployment empty "document" "_reactListeningwrong" (.bool true)).isNone &&
      (ReactRoot.setExpandoHandle deployment empty "document" rootKey 18 false).isNone &&
      (ReactRoot.setExpandoHandle deployment empty "root" "__reactContainer$wrong" 18 false).isNone)
    "a write with an unsupported owner or marker key was accepted"

  let noDraws : Deployment := {}
  check (ReactRoot.reactContainerKey noDraws == none && ReactRoot.reactListeningKey noDraws == none)
    "a missing random sample fabricated a React marker key"
  check ((ReactRoot.getExpando noDraws empty "root" rootKey).isNone &&
      (ReactRoot.getExpando noDraws empty "document" listeningKey).isNone &&
      (ReactRoot.setExpandoPrimitive noDraws empty "root" listeningKey (.bool true)).isNone &&
      (ReactRoot.setExpandoHandle noDraws empty "root" rootKey 19 false).isNone)
    "a marker was accepted without its deployment random sample"

  let containerOnly : Deployment := { random := #[firstDraw] }
  check (ReactRoot.reactContainerKey containerOnly == some rootKey &&
      ReactRoot.reactListeningKey containerOnly == none &&
      (ReactRoot.getExpando containerOnly empty "root" listeningKey).isNone)
    "a missing second random sample did not leave the listening marker unsupported"
