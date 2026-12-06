import EsmSplit.CoreJS.Eval

open CoreJS

/-! A reduced page world for the detached canvas/image operations recorded by the pinned Chromium
smoke test. The state and operation names mirror `EditorInit.Dom`; other DOM operations are left
unmodeled so this fixture exercises only this startup slice. -/

private structure StartupState where
  canvases : Nat := 0
  contexts : Array Nat := #[]
  images : Array (Option String) := #[]
  effects : Array String := #[]

private def canvasName (id : Nat) : String := s!"dom.canvas.{id}"
private def contextName (id : Nat) : String := s!"dom.context2d.{id}"
private def imageName (id : Nat) : String := s!"dom.img.{id}"

private def elementFunction : String := "Document.prototype.createElement"
private def contextFunction : String := "HTMLCanvasElement.prototype.getContext"

private def startupWorld : World where
  σ := StartupState
  init := {}
  step := fun _ _ _ state => (.unknown "unexpected primitive world step", state)
  hostRef := fun ref state =>
    match ref with
    | .binding "document" => some (.identity "document", state)
    | .property "document" "createElement" => some (.identity elementFunction, state)
    | .property owner "getContext" =>
      if (List.range state.canvases).any (fun id => owner == canvasName id) then
        some (.identity contextFunction, state)
      else none
    | _ => none
  hostObject := fun name =>
    if ["document", elementFunction, contextFunction].contains name ||
        name.startsWith "dom.canvas." || name.startsWith "dom.context2d." || name.startsWith "dom.img." then
      some { identity := name }
    else none
  hostTypeof := fun name =>
    if [elementFunction, contextFunction].contains name then some "function"
    else if name == "document" || name.startsWith "dom.canvas." ||
        name.startsWith "dom.context2d." || name.startsWith "dom.img." then some "object"
    else none
  hostSet := fun owner key value state => do
    guard (key == "src")
    let id ← (List.range state.images.size).find? (fun id => owner == imageName id)
    let .str js := value | none
    let source ← js.toString?
    guard (source.startsWith "data:image/svg+xml,")
    let effects := state.effects.push s!"set:{owner}:src"
    return (.ret .undef, { state with images := state.images.set! id (some source), effects })
  hostInObject := fun owner => owner.startsWith "dom.context2d."
  hostIn := fun owner key state =>
    if key == "filter" && state.contexts.any (fun id => owner == contextName id) then
      some (true, state)
    else none
  talk := fun message state =>
    match message with
    | .host "Document.prototype.createElement" (.host "document") [.prim (.str tag)] false =>
      match tag.toString? with
      | some "canvas" =>
        let id := state.canvases
        (.done (.host (canvasName id)),
          { state with canvases := id + 1, effects := state.effects.push "createElement:canvas" })
      | some "img" =>
        let id := state.images.size
        (.done (.host (imageName id)),
          { state with images := state.images.push none, effects := state.effects.push "createElement:img" })
      | _ => (.unknown "document.createElement requests another tag", state)
    | .host "HTMLCanvasElement.prototype.getContext" (.host owner) [.prim (.str kind)] false =>
      match (List.range state.canvases).find? (fun id => owner == canvasName id), kind.toString? with
      | some id, some "2d" =>
        (.done (.host (contextName id)),
          { state with contexts := state.contexts.push id, effects := state.effects.push "getContext:2d" })
      | none, _ => (.unknown "getContext called on an unmodeled canvas", state)
      | _, _ => (.unknown "canvas context kind is unmodeled", state)
    | _ => (.unknown "unmodeled detached canvas/image host operation", state)

private def createElement (call : Call startupWorld) (document : Val) (tag : String) : M startupWorld Val := do
  let method ← getProp call document (.str "createElement")
  call method document [.str tag]

private def canvasContext (call : Call startupWorld) (canvas : Val) (kind : String) : M startupWorld Val := do
  let method ← getProp call canvas (.str "getContext")
  call method canvas [.str kind]

private def startup (sources : List String) : M startupWorld (List Val) := do
  let call := callFn 100
  let document := .host "document"
  let canvas ← createElement call document "canvas"
  let context ← canvasContext call canvas "2d"
  let filter ← hasProp (.str "filter") context
  let mut images := []
  for source in sources do
    let image ← createElement call document "img"
    setProp call image (.str "src") (.str (JSString.encode source))
    images := images ++ [image]
  return [canvas, context, .bool filter] ++ images

private def unsupportedTag : M startupWorld Val := do
  createElement (callFn 100) (.host "document") "video"

private def unsupportedContext : M startupWorld Val := do
  let call := callFn 100
  let canvas ← createElement call (.host "document") "canvas"
  canvasContext call canvas "webgl"

private def unmodeledContextFilter : M startupWorld Val := do
  hasProp (.str "filter") (.host "dom.context2d.99")

private def unmodeledContextProperty : M startupWorld Val := do
  let call := callFn 100
  let canvas ← createElement call (.host "document") "canvas"
  let context ← canvasContext call canvas "2d"
  hasProp (.str "globalAlpha") context

private def unsupportedImageSource : M startupWorld Val := do
  let call := callFn 100
  let image ← createElement call (.host "document") "img"
  setProp call image (.str "src") (.str "blob:unmodeled")
  pure .undef

private def unmodeledImageWrite : M startupWorld Val := do
  setProp (callFn 100) (.host "dom.img.99") (.str "src")
    (.str "data:image/svg+xml,%3Csvg%3E%3C/svg%3E")
  pure .undef

private def expectUnknownWithoutMutation (label : String) (operation : M startupWorld Val)
    (expectedCanvases : Nat) (expectedContexts : Array Nat) (expectedImages : Array (Option String))
    (expectedEffects : Array String) : IO Unit := do
  let initial : State startupWorld := initialState startupWorld 1 []
  match operation initial with
  | .unknown _ final =>
    unless final.world.state.canvases == expectedCanvases &&
        final.world.state.contexts == expectedContexts &&
        final.world.state.images == expectedImages &&
        final.world.state.effects == expectedEffects do
      throw (IO.userError s!"{label} changed detached DOM state before stopping")
  | _ => throw (IO.userError s!"{label} was unexpectedly modeled")

private def valueText : Val → String
  | .host name => name
  | .bool true => "true"
  | .bool false => "false"
  | _ => "unexpected CoreJS value"

private def renderRun (sources : List String) : IO (List String × List String) := do
  let initial : State startupWorld := initialState startupWorld 1 []
  match startup sources initial with
  | .ok values final =>
    let expectedIdentities :=
      ["dom.canvas.0", "dom.context2d.0", "true"] ++
        (List.range sources.length).map imageName
    unless values.map valueText == expectedIdentities do
      throw (IO.userError "canvas, context, filter, or image identities differed")
    let expectedImages := sources.map some
    unless final.world.state.canvases == 1 && final.world.state.contexts == #[0] &&
        final.world.state.images.toList == expectedImages do
      throw (IO.userError "the page world did not retain image sources in creation order")
    let expectedEffects := ["createElement:canvas", "getContext:2d"] ++
      (List.range sources.length).flatMap fun id =>
        ["createElement:img", s!"set:{imageName id}:src"]
    unless final.world.state.effects.toList == expectedEffects do
      throw (IO.userError "canvas/image host effects were missing or reordered")
    return (expectedIdentities, final.world.state.effects.toList)
  | .throw _ _ => throw (IO.userError "detached canvas/image startup unexpectedly threw")
  | .unknown reason _ => throw (IO.userError reason.message)
  | .fuel => throw (IO.userError "detached canvas/image startup exhausted fuel")
  | .violated _ => throw (IO.userError "detached canvas/image startup violated a promise")

def main : IO Unit := do
  let sources := (← IO.getArgs).toList
  unless sources.length == 4 && sources.all (·.startsWith "data:image/svg+xml,") &&
      sources.eraseDups.length == sources.length do
    throw (IO.userError "expected the four distinct SVG data URLs from the Chromium smoke artifact")
  let (identities, effects) ← renderRun sources
  expectUnknownWithoutMutation "unsupported element tag" unsupportedTag 0 #[] #[] #[]
  expectUnknownWithoutMutation "unsupported canvas context" unsupportedContext 1 #[] #[] #["createElement:canvas"]
  expectUnknownWithoutMutation "unmodeled context identity" unmodeledContextFilter 0 #[] #[] #[]
  expectUnknownWithoutMutation "unmodeled context property" unmodeledContextProperty 1 #[0] #[]
    #["createElement:canvas", "getContext:2d"]
  expectUnknownWithoutMutation "unsupported image source" unsupportedImageSource 0 #[] #[none]
    #["createElement:img"]
  expectUnknownWithoutMutation "unmodeled image identity" unmodeledImageWrite 0 #[] #[] #[]
  IO.println (String.intercalate "\n" (identities ++ ["--host-effects--"] ++ effects ++
    ["--image-sources--"] ++ sources))
