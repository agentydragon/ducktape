module

import EsmSplit.CoreJS.Runtime.Web.DOM

public section

open CoreJS

private def createDiv (state : DOM.State) : IO (String × DOM.State) := do
  let some (.done (.host name), next) := DOM.talk
    (.host "Document.prototype.createElement" (.host "document") [.prim (.str "div")] false) state |
    throw (IO.userError "could not allocate a div")
  return (name, next)

def main : IO Unit := do
  let observed : DOM.Features := {
    window := [("AnimationEvent", .interfaceObject), ("TextEvent", .presence true), ("netscape", .presence false)]
    document := [("oninput", true), ("documentMode", false)]
    inlineStyle := [("animation", true), ("WebkitAnimation", true), ("MozAnimation", false),
      ("transition", true), ("WebkitTransition", true), ("MozTransition", false)] }
  let other : DOM.Features := {inlineStyle := [("MozAnimation", true)]}
  let observed := observed.compile
  let (first, one) ← createDiv {}
  let (second, two) ← createDiv one
  let some (.identity firstStyle) := DOM.read observed two (.property first "style") |
    throw (IO.userError "first style is missing")
  let some (.identity secondStyle) := DOM.read observed two (.property second "style") |
    throw (IO.userError "second style is missing")
  unless first != second && firstStyle != secondStyle &&
      (DOM.read observed one (.property second "style")).isNone &&
      (DOM.inProperty observed one secondStyle "animation").isNone do
    throw (IO.userError "div and style identities must belong to an allocated element")
  for invalid in ["dom.style.", "dom.style.00", "dom.style.-1", "dom.style.1x"] do
    unless !DOM.canObserveIn invalid && (DOM.inProperty observed two invalid "animation").isNone do
      throw (IO.userError "noncanonical identity aliased a style")
  for style in [firstStyle, secondStyle] do
    for (key, expected) in [("animation", true), ("WebkitAnimation", true), ("MozAnimation", false),
        ("transition", true), ("WebkitTransition", true), ("MozTransition", false)] do
      unless DOM.inProperty observed two style key == some expected do throw (IO.userError s!"unexpected {key}")
    unless (DOM.inProperty observed two style "other").isNone do throw (IO.userError "unmeasured style property")

  let other := other.compile
  unless DOM.inProperty other two firstStyle "MozAnimation" == some true &&
      (DOM.inProperty other two firstStyle "WebkitAnimation").isNone &&
      DOM.inProperty observed two "window" "netscape" == some false &&
      (DOM.inProperty other two "window" "netscape").isNone do
    throw (IO.userError "unobserved properties must not inherit another deployment's feature probes")
  unless DOM.read observed two (.property "document" "documentMode") == some .undef &&
      (DOM.read other two (.property "document" "documentMode")).isNone do
    throw (IO.userError "an unobserved document property must not read as undefined")
  unless DOM.inProperty observed two "window" "AnimationEvent" == some true &&
      DOM.globalTypeof observed "AnimationEvent" == some "function" &&
      DOM.read observed two (.property "window" "AnimationEvent") == some (.identity "AnimationEvent") &&
      DOM.read observed two (.binding "AnimationEvent") == some (.identity "AnimationEvent") do
    throw (IO.userError "interface exposure must supply the selected binding and property")
  unless DOM.inProperty observed two "window" "TextEvent" == some true &&
      (DOM.read observed two (.binding "TextEvent")).isNone &&
      (DOM.read observed two (.property "window" "TextEvent")).isNone &&
      (DOM.globalTypeof observed "TextEvent").isNone do
    throw (IO.userError "property presence cannot identify a constructor")

end
