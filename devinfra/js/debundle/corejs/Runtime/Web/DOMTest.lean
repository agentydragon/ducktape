module

import CoreJS.Runtime.Web.DOM

public section

open CoreJS

private def createDiv (state : DOM.State) : IO (String × DOM.State) := do
  let some (.done (.host (.embedder name)), next) := DOM.talk
    (.host (.embedder "Document.prototype.createElement") (.host (.embedder "document")) [.prim (.str "div")] false) state |
    throw (IO.userError "could not allocate a div")
  return (name, next)

def main : IO Unit := do
  let observed : DOM.Features := {
    window := [("AnimationEvent", .interfaceObject), ("TextEvent", .presence true), ("netscape", .presence false)]
    document := [("oninput", true), ("documentMode", false)]
    inlineStyle := [("animation", true), ("WebkitAnimation", true), ("MozAnimation", false),
      ("transition", true), ("WebkitTransition", true), ("MozTransition", false)] }
  let other : DOM.Features := {inlineStyle := [("MozAnimation", true)]}
  let (first, one) ← createDiv {}
  let (second, two) ← createDiv one
  let some (.identity (.embedder firstStyle)) := DOM.read observed two (.property (.embedder first) "style") |
    throw (IO.userError "first style is missing")
  let some (.identity (.embedder secondStyle)) := DOM.read observed two (.property (.embedder second) "style") |
    throw (IO.userError "second style is missing")
  unless first != second && firstStyle != secondStyle &&
      (DOM.read observed one (.property (.embedder second) "style")).isNone &&
      (DOM.inProperty observed one secondStyle "animation").isNone do
    throw (IO.userError "div and style identities must belong to an allocated element")
  for style in [firstStyle, secondStyle] do
    for (key, expected) in [("animation", true), ("WebkitAnimation", true), ("MozAnimation", false),
        ("transition", true), ("WebkitTransition", true), ("MozTransition", false)] do
      unless DOM.inProperty observed two style key == some expected do throw (IO.userError s!"unexpected {key}")
    unless (DOM.inProperty observed two style "other").isNone do throw (IO.userError "unmeasured style property")

  unless DOM.inProperty other two firstStyle "MozAnimation" == some true &&
      (DOM.inProperty other two firstStyle "WebkitAnimation").isNone &&
      DOM.inProperty observed two "window" "netscape" == some false &&
      (DOM.inProperty other two "window" "netscape").isNone do
    throw (IO.userError "unobserved properties must not inherit another deployment's feature probes")
  unless DOM.read observed two (.property (.embedder "document") "documentMode") == some .undef &&
      (DOM.read other two (.property (.embedder "document") "documentMode")).isNone do
    throw (IO.userError "an unobserved document property must not read as undefined")
  unless DOM.inProperty observed two "window" "AnimationEvent" == some true &&
      DOM.globalTypeof observed "AnimationEvent" == some "function" &&
      DOM.read observed two (.property (.embedder "window") "AnimationEvent") == some (.identity (.embedder "AnimationEvent")) &&
      DOM.read observed two (.binding "AnimationEvent") == some (.identity (.embedder "AnimationEvent")) do
    throw (IO.userError "interface exposure must supply the selected binding and property")
  unless DOM.inProperty observed two "window" "TextEvent" == some true &&
      (DOM.read observed two (.binding "TextEvent")).isNone &&
      (DOM.read observed two (.property (.embedder "window") "TextEvent")).isNone &&
      (DOM.globalTypeof observed "TextEvent").isNone do
    throw (IO.userError "property presence cannot identify a constructor")

end
