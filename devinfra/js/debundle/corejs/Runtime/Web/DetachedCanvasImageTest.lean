module

import CoreJS.HostContract.Promise
import CoreJS.Machine.Basic
import CoreJS.Runtime.Web.DetachedCanvasImage

public section

open CoreJS

private def canvasWorld : World where
  σ := DetachedCanvasImage.State
  init := {}
  step := fun _ _ _ state => (.unknown "unexpected primitive world step", state)
  hostRef := fun ref state =>
    (DetachedCanvasImage.read state ref).map (·, state)
  hostObject := fun | .embedder name => DetachedCanvasImage.hostObject name | _ => none
  hostSet := fun id key value state => do
    let .embedder owner := id | none
    let .prim primitive := value | none
    DetachedCanvasImage.write state owner key primitive
  hostTypeof := fun | .embedder name => DetachedCanvasImage.hostTypeof name | _ => none
  hostInObject := fun | .embedder name => DetachedCanvasImage.canObserveIn name | _ => false
  hostIn := fun id key state => do
    let .embedder owner := id | none
    (DetachedCanvasImage.inProperty state owner key).map (·, state)
  talk := fun message state =>
    (DetachedCanvasImage.talk message state).getD
      (.unknown "unmodeled page operation", state)

private def startupWorld := (HostPromise.premisesFor [HostPromise.windowStartup]).startupWorld canvasWorld

private def call : Call startupWorld := Machine.call 100

private def createElement (document : Val) (tag : String) : M startupWorld Val := do
  let method ← getProp call document (.str "createElement")
  call method document [.str tag]

private def canvasContext (canvas : Val) (kind : String) : M startupWorld Val := do
  let method ← getProp call canvas (.str "getContext")
  call method canvas [.str kind]

private def firstSource := "data:image/svg+xml,first"
private def secondSource := "data:image/svg+xml,second"

private def startup : M startupWorld (List Val) := do
  let document := .host (.embedder "document")
  let canvas ← createElement document "canvas"
  let context ← canvasContext canvas "2d"
  let filter ← hasProp (.str "filter") context
  let first ← createElement document "img"
  setProp call first (.str "src") (.str firstSource)
  let second ← createElement document "img"
  setProp call second (.str "src") (.str secondSource)
  return [canvas, context, filter, first, second]

private def unsupportedTag : M startupWorld Val :=
  createElement (.host (.embedder "document")) "video"

private def unsupportedContext : M startupWorld Val := do
  let canvas ← createElement (.host (.embedder "document")) "canvas"
  canvasContext canvas "webgl"

private def wrongContextReceiver : M startupWorld Val := do
  let canvas ← createElement (.host (.embedder "document")) "canvas"
  let method ← getProp call canvas (.str "getContext")
  call method (.host (.embedder "document")) [.str "2d"]

private def unmodeledContextFilter : M startupWorld Val :=
  hasProp (.str "filter") (.host (.embedder "dom.context2d.99"))

private def unmodeledContextProperty : M startupWorld Val := do
  let canvas ← createElement (.host (.embedder "document")) "canvas"
  let context ← canvasContext canvas "2d"
  hasProp (.str "globalAlpha") context

private def unsupportedImageSource : M startupWorld Val := do
  let image ← createElement (.host (.embedder "document")) "img"
  setProp call image (.str "src") (.str "blob:unmodeled")
  pure .undef

private def unmodeledImageWrite : M startupWorld Val := do
  setProp call (.host (.embedder "dom.img.99")) (.str "src") (.str firstSource)
  pure .undef

private def expectUnknownWithState (label : String) (operation : M startupWorld Val)
    (expected : DetachedCanvasImage.State) : IO Unit := do
  let initial : State startupWorld := initialState startupWorld 1 []
  match operation initial with
  | .unknown _ final =>
    unless final.world.state.base.canvases == expected.canvases &&
        final.world.state.base.contexts == expected.contexts &&
        final.world.state.base.images == expected.images do
      throw (IO.userError s!"{label} produced the wrong canvas/image state before stopping")
  | _ => throw (IO.userError s!"{label} was unexpectedly modeled")

private def checkStartup : IO Unit := do
  let initial : State startupWorld := initialState startupWorld 1 []
  match startup initial with
  | .ok values final =>
    let expectedIdentities :=
      [.host (.embedder "dom.canvas.0"), .host (.embedder "dom.context2d.0"), .bool true,
        .host (.embedder "dom.img.0"), .host (.embedder "dom.img.1")]
    unless values == expectedIdentities do
      throw (IO.userError "CoreJS did not preserve canvas, context, and distinct image receivers")
    let expected := [some firstSource, some secondSource]
    unless final.world.state.base.canvases == 1 && final.world.state.base.contexts == #[0] &&
        final.world.state.base.images.toList == expected do
      throw (IO.userError "shared canvas/image transitions produced the wrong final state")
    unless final.world.state.base.images.size == 2 && final.world.state.base.images[0]? != final.world.state.base.images[1]? do
      throw (IO.userError "two image elements did not retain separate src values")
  | .throw _ _ => throw (IO.userError "detached canvas/image startup unexpectedly threw")
  | .unknown reason _ => throw (IO.userError reason.message)
  | .fuel => throw (IO.userError "detached canvas/image startup exhausted fuel")
  | .violated _ => throw (IO.userError "detached canvas/image startup violated a promise")

def main : IO Unit := do
  checkStartup
  expectUnknownWithState "unsupported element tag" unsupportedTag {}
  expectUnknownWithState "unsupported canvas context" unsupportedContext
    { canvases := 1 }
  expectUnknownWithState "wrong getContext receiver" wrongContextReceiver
    { canvases := 1 }
  expectUnknownWithState "unmodeled context identity" unmodeledContextFilter {}
  expectUnknownWithState "unmodeled context property" unmodeledContextProperty
    { canvases := 1, contexts := #[0] }
  expectUnknownWithState "unsupported image source" unsupportedImageSource
    { images := #[none] }
  expectUnknownWithState "unmodeled image identity" unmodeledImageWrite {}

end
