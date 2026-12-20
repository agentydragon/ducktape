module

public import EditorInit.RegistrationWorld
public import NativeJs.ConstructorSites
public import Operations.Graph.Trace
public import Operations.Reference

public section


open CoreJS EsmSplit.Approaches.Operations
open Lean (Json)

namespace EditorInit.Registration

/-- The sole constructor is in this anonymous module IIFE. Exclude nested
callables and other calls: a frame from another function is not this site. -/
private partial def straightFrame (n : ESTree.Node) : Bool :=
  match n with
  | .expr (.function_ _) | .expr (.class_ _) | .expr (.arrow _) | .expr (.call ..) |
    .expr (.taggedTemplate ..) | .stmt (.declaration (.function_ _)) |
    .stmt (.declaration (.class_ _)) => false
  | .identifier id =>
    match id.binding with
    | some .module | some .imported => false
    | some .global => ["window", "self", "global", "globalThis", "undefined", "Error"].contains id.name
    | _ => true
  | .expr (.new callee args) =>
    let error := match callee with
      | .identifier id => id.name == "Error"
      | .member { property := .identifier id, .. } => id.name == "Error"
      | _ => false
    error && args.isEmpty && n.children.all straightFrame
  | _ => n.children.all straightFrame

private def singleFrame (node : ESTree.TopLevel) : Bool := Id.run do
  let .statement (.expression expr _) := node.item | return false
  let expr := match expr with | .unary .not inner => inner | x => x
  let .call (.function_ f) args false := expr | return false
  return f.id.isNone && args.isEmpty && f.params.isEmpty && !f.async && !f.generator &&
    (ESTree.Node.expr (.function_ f)).children.all straightFrame

private def registry {origin slot location} (s : State (world origin slot location)) : Except String Json := do
  let some captured := s.world.state.captured | throw "initializer did not construct the intrinsic Error"
  let .handle h := s.world.state.slot | throw "initializer did not install the registry object"
  let some o := s.world.handed[h]? >>= s.objAt | throw "missing registry object"
  let [(k, .data (.str id) true true true)] := o.props | throw "expected one ordinary string registration"
  let some stack := k.string? | throw "expected a string stack key"
  unless stack == "Error\n    at " ++ captured do throw "registry key differs from the captured frame"
  unless s.world.state.formatted do throw "registration did not read the intrinsic stack"
  let some text := id.toString? | throw "debug ID is not well-formed UTF-16"
  return Json.mkObj [("stack", .str stack), ("debugId", .str text)]

/-- Run the first actual source unit after linker-created template setup. This
diagnostic has no certificate path. The second trace reports the next frontier
without offering another unit the first one's frame. -/
def probe (base slot : String) (graph : GraphState) : IO Json := do
  unless base.endsWith "/" do throw (IO.userError "expected a deployment URL ending in /")
  let basic := page base {}
  if (basic.observeRef (.property "window" slot) basic.init).isSome then
    throw (IO.userError "registry slot already belongs to the page")
  let original ← IO.ofExcept graph.originalLink
  let baseline := original.link.forWorld basic []
  let schedule := unitsOf baseline.linked
  let stopped := machineTrace referenceFuel 0 schedule baseline.ready
  let report ← IO.ofExcept (graph.reportTrace schedule stopped)
  unless report.completed.all (·.templatePart.isSome) do
    throw (IO.userError "capture must occur in the first executed source unit")
  let some source := report.failed | throw (IO.userError "baseline did not stop at a source unit")
  unless source.templatePart.isNone do throw (IO.userError "baseline stopped during template setup")
  let setup := report.count
  unless singleFrame source.node do throw (IO.userError s!"{source.module}:{source.ordinal.toNat}: expected a supported anonymous IIFE")
  let some part := graph.parts.find? (fun p => p.file.name == source.module) | throw (IO.userError "missing source")
  let sites ← IO.ofExcept (NativeJs.constructorSites part.file.source)
  let #[site] := sites.filter (·.unit == source.ordinal.toNat) | throw (IO.userError "expected one constructor site")
  let location := s!"{base}{source.module}:{site.line}:{site.column}"
  let w := world base slot location
  let link := original.link.forWorld w []
  let units := unitsOf link.linked
  let .ok () ready := prepare link.ready | throw (IO.userError "could not initialize capture world")
  let count := setup + 1
  let prefixTrace := machineTrace referenceFuel 0 (units.take count) ready
  let .normal _ initialized := prefixTrace | do
    let why := match prefixTrace with
      | .stopped _ _ _ (.unknown reason) => reason.message
      | _ => "abrupt completion or exhausted fuel"
    throw (IO.userError s!"registration stopped: {why}")
  let attached ← IO.ofExcept (registry initialized)
  let traced := machineTrace referenceFuel count (units.drop count) initialized
  let report ← IO.ofExcept (graph.reportTrace units traced)
  -- Only the complete schedule reaches the job checkpoint. In particular
  -- the registration inspection above must not run a pending callback.
  let ending := match traced.finish referenceFuel with
    | .ok .. => "normal"
    | .unknown why _ => why.message
    | .throw .. => "throw"
    | .fuel => "fuel"
    | .violated why => s!"violated {why}"
  return Json.mkObj [("registration", attached), ("module", .str source.module),
    ("ordinal", Lean.toJson source.ordinal.toNat), ("syntheticSetupUnits", Lean.toJson setup),
    ("completedSourceUnits", Lean.toJson (report.completed.filter (·.templatePart.isNone)).size),
    ("ending", .str ending), ("nextModule", Lean.toJson (report.failed.map (·.module))),
    ("nextOrdinal", Lean.toJson (report.failed.map (·.ordinal.toNat)))]

end EditorInit.Registration

end
