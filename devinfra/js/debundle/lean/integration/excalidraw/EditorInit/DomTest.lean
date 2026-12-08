module

import EditorInit.Dom

public section

open CoreJS EditorInit

private def createDiv (state : Dom.State) : IO (String × Dom.State) := do
  let some (.done (.host name), next) := Dom.talk
    (.host "Document.prototype.createElement" (.host "document") [.prim (.str "div")] false) state |
    throw (IO.userError "could not allocate a div")
  return (name, next)

def main : IO Unit := do
  let (first, one) ← createDiv {}
  let (second, two) ← createDiv one
  let some (.identity firstStyle) := Dom.read two (.property first "style") |
    throw (IO.userError "first style is missing")
  let some (.identity secondStyle) := Dom.read two (.property second "style") |
    throw (IO.userError "second style is missing")
  unless first != second && firstStyle != secondStyle &&
      (Dom.read one (.property second "style")).isNone &&
      (Dom.inProperty one secondStyle "animation").isNone do
    throw (IO.userError "div and style identities must belong to an allocated element")
  for style in [firstStyle, secondStyle] do
    for (key, expected) in [("animation", true), ("WebkitAnimation", true), ("MozAnimation", false),
        ("transition", true), ("WebkitTransition", true), ("MozTransition", false)] do
      unless Dom.inProperty two style key == some expected do throw (IO.userError s!"unexpected {key}")
    unless (Dom.inProperty two style "other").isNone do throw (IO.userError "unmeasured style property")

end
