module

import Checker.Callable.Origin
import Checker.LiveClosureSource
import EsmSplit.ESTreeEmit
import EsmSplit.ModuleFiles

open Debundle.Request

open EsmSplit Debundle.Checker ModuleFiles CoreJS

private def entry := "entry.mjs"
private def target := "sub/factory.mjs"
private def left := "function () { /* 🌱 L */ return seed; }"
private def right := "function () { /* 🌱 R */ return 7; }"

private def factory (a : String) := "function make() { return [" ++ a ++ ", " ++ right ++ "]; }"

private def split (a : String) (renames : List Operation := []) : Except String CallableReceiver.Plan :=
  let source := "const seed = 7; " ++ factory a ++ "\nexport const maker = make; " ++
    "const pair = make(); export const x = pair[0]; export const y = pair[1]; export const alias = x;" ++
    "export const custom = { toString: () => 'override' }; export const plain = {};"
  let ops : List Operation := [.move ⟨entry, target, [0, 1], .exact []⟩]
  CallableReceiver.prepare [(entry, source)] entry (ops ++ renames)

private def changedHeap {p tree} (j : LiveClosureSource.View p tree) (state : State World.probe)
    (y plain : Addr) (edited : Bool) : IO Unit := do
  let intrinsic := LiveClosureSource.dispatch j 20 (.obj functionToString)
  let missing : Addr := ⟨state.heap.size, 0⟩
  let .unknown (.model "model: no object at the address") _ := intrinsic (.obj missing) [] state
    | throw (IO.userError "missing receiver lost its heap stop")
  let .ok () wrong := modifyObj functionToString (fun o =>
      { o with code := some (.host IntrinsicName.functionCall) }) state
    | throw (IO.userError "failed to replace the intrinsic")
  let .unknown (.model "unverified Function.prototype.toString") _ := intrinsic (.obj missing) [] wrong
    | throw (IO.userError "inspected a missing receiver before the changed method")
  if edited then
    let .unknown (.model "stale callable display") _ := intrinsic (.obj missing) [] { wrong with display := [] }
      | throw (IO.userError "inspected a changed method before the display")
  -- Keep the original code so only the proxy check can stop the read.
  for addr in [functionToString, y] do
    let .ok () proxy := modifyObj addr (fun o => { o with kind := .proxy ⟨y, plain, true⟩ }) state
      | throw (IO.userError "failed to install proxy")
    let .unknown (.model "unsupported Proxy internal method") _ := intrinsic (.obj y) [] proxy
      | throw (IO.userError "read through a proxy")
    if addr == y && (CallableReceiver.keyAt? proxy y).isSome then
      throw (IO.userError "replay accepted a proxy receiver")
  let some receiver := state.objAt y | throw (IO.userError "missing ordinary function")
  let some (.closure (.mk name .normal self params body (some key)) env fields) := receiver.code
    | throw (IO.userError "expected a numbered ordinary function")
  let arrow := Func.mk name .arrow self params body (some key)
  let .ok () forged := modifyObj y (fun o => { o with code := some (.closure arrow env fields) }) state
    | throw (IO.userError "failed to change the function kind")
  unless (CallableReceiver.keyAt? forged y).isNone do throw (IO.userError "replay accepted an arrow site")
  let .unknown (.model "unverified ordinary callable source") _ := intrinsic (.obj y) [] forged
    | throw (IO.userError "answered an arrow with an ordinary site")

private def answers {p tree} (j : LiveClosureSource.View p tree) (program : Program)
    (edited : List String) : IO Unit := do
  let some run := CallableReceiver.run? program p.final.startupDisplay 200
    | throw (IO.userError "graph did not finish")
  unless run.state.display == p.final.startupDisplay do throw (IO.userError "wrong startup display")
  let some x := run.address? "x" | throw (IO.userError "missing closure")
  unless run.address? "alias" == some x do throw (IO.userError "lost alias")
  let some custom := run.address? "custom" | throw (IO.userError "missing override")
  let .ok override state := getProp (Machine.call 20) (.obj custom) (.str "toString") run.state
    | throw (IO.userError "override lookup failed")
  for call in [Machine.call 20, LiveClosureSource.dispatch j 20] do
    let .ok (.str text) _ := call override (.obj custom) [] state
      | throw (IO.userError "override was not called")
    unless text.toString? == some "override" do throw (IO.userError "wrong override")
  let some plain := run.address? "plain" | throw (IO.userError "missing object")
  let some y := run.address? "y" | throw (IO.userError "missing sibling")
  let intrinsic := LiveClosureSource.dispatch j 20 (.obj functionToString)
  let .unknown (.model "unverified ordinary callable source") _ := intrinsic (.obj plain) [] state
    | throw (IO.userError "answered a nonclosure")
  let .fuel := LiveClosureSource.dispatch j 0 (.obj functionToString) (.obj y) [] state
    | throw (IO.userError "answered without fuel")
  changedHeap j state y plain (!edited.isEmpty)
  -- Change only the live heap after lookup, retaining both addresses.
  let .ok () stale := modifyObj functionToString (fun o => { o with code := none }) state
    | throw (IO.userError "failed to change method")
  let .unknown (.model "unverified Function.prototype.toString") _ := intrinsic (.obj y) [] stale
    | throw (IO.userError "answered a stale method")
  let .ok () stale := modifyObj y (fun o => { o with code := none }) state
    | throw (IO.userError "failed to change receiver")
  let .unknown (.model "unverified ordinary callable source") _ := intrinsic (.obj y) [] stale
    | throw (IO.userError "answered a stale receiver")
  if !edited.isEmpty then
    let .unknown (.model "stale callable display") _ := intrinsic (.obj y) [] { state with display := [] }
      | throw (IO.userError "answered with stale display")
  for name in ["x", "alias", "y", "maker"] do
    let some addr := run.address? name | throw (IO.userError s!"missing export {name}")
    let receiver := Val.obj addr
    let .ok method state := getProp (Machine.call 20) receiver (.str "toString") run.state
      | throw (IO.userError "lookup failed")
    unless method == .obj functionToString do throw (IO.userError "wrong intrinsic")
    let .ok key _ := CallableOrigin.lookup addr state | throw (IO.userError s!"no live site for {name}")
    unless CallableReceiver.keyAt? state addr == some key do throw (IO.userError "replay and call sites differ")
    unless (j.input.entries.lookup key).isNone == edited.contains name do
      throw (IO.userError s!"wrong source authorization for {name}")
    let result := LiveClosureSource.dispatch j 20 method receiver [] state
    if edited.contains name then
      let .unknown (.model "unverified ordinary callable source") _ := result
        | throw (IO.userError "answered an edited site")
    else
      let .ok (.str actual) _ := result | throw (IO.userError s!"no text for {name}")
      unless actual.toString? == some (if name == "maker" then factory left else if name == "y" then right else left) do
        throw (IO.userError "wrong raw text")

private inductive Case where
  | unchanged | tampered | omitted | empty | renamed | captured
  deriving BEq

private def outputParts (author : CallableReceiver.Plan) : IO (List OutputPart) :=
  author.final.checked.parts.mapM fun part => do
    let programs ← IO.ofExcept (ESTreeEmit.corePrograms ⟨part.file.name, part.modules⟩
      author.final.nodes part.file.source (some part.file.name) part.renames.display)
    pure ({ programs, source := part.file.source, sourceNodes := part.file.nodes,
            renames := part.renames } : OutputPart)

private def stage (root : System.FilePath) (label : String) (author p : CallableReceiver.Plan)
    (kind : Case) : IO Unit := do
  let parts ← outputParts author
  let out := root / label
  let verdict ← certifyOutput parts out (root / "work") fun tree => do
    let _ ← IO.ofExcept <| (GraphRealization.check p.input p.initial p.final tree).mapError
      fun reason => s!"{label}: {reason}"
    let joined := LiveClosureSource.check p tree
    if kind == .tampered then return joined.map fun _ => ()
    let j ← IO.ofExcept joined
    let rows := j.input.entries
    if kind == .omitted || kind == .empty then
      unless rows.length > 1 do throw (IO.userError "no sibling to omit")
      let fewer := if kind == .empty then [] else rows.drop 1
      let _ ← IO.ofExcept (CallablePromotion.check p tree fewer)
      return (InputSlices.checkRequired p tree fewer).map fun _ => ()
    let edited := match kind with
      | .captured => ["maker", "x", "alias"]
      | .renamed => ["maker"]
      | _ => []
    if !edited.isEmpty then
      let count := if kind == .captured then 1 else 2
      unless rows.length == count && (InputSlices.required p []).isNone do
        throw (IO.userError "stale view after rename")
    else
      unless rows.length == 3 do throw (IO.userError "incomplete view")
    let decoded ← IO.ofExcept (GraphRealization.decode p.input p.final tree)
    let installed ← IO.ofExcept (LinkedInput.installTemplates decoded p.final.templates)
    let some owner := installed.find target | throw (IO.userError "missing moved module")
    unless !owner.body.isEmpty do throw (IO.userError "empty split")
    answers j p.initial.installed edited
    answers j installed edited
    return .ok ()
  let accept := kind == .unchanged || kind == .renamed || kind == .captured
  unless verdict.isOk == accept && (← out.pathExists) == accept do
    throw (IO.userError s!"{label}: unexpected promotion {repr verdict}")

private def kept := "function kept(){ return 3; }"
private def callback (tag : String) := "function(){ /* 🌱 " ++ tag ++ " */ return 7; }"

private def apiPlan (root : System.FilePath) (tag : String) : IO CallableReceiver.Plan := do
  let source := "/* 🌱 */ const api = { read: " ++ callback tag ++ " }; " ++ kept ++
    " export const text = kept + ''; export const read = api.read;"
  IO.FS.writeFile (root / (tag ++ ".mjs")) source
  IO.ofExcept (CallableReceiver.prepare [(entry, source)] entry [.move ⟨entry, target, [0], .exact []⟩])

private def apiStage (root : System.FilePath) (label : String) (author p : CallableReceiver.Plan)
    (tag : String) (stale := false) : IO Unit := do
  let out := root / label
  let verdict ← certifyOutput (← outputParts author) out (root / "work") fun tree => do
    let _ ← IO.ofExcept (GraphRealization.check p.input p.initial p.final tree)
    -- This nonempty subset passes even on the other author's tree.
    let sibling := [((1, 1), kept)]
    let _ ← IO.ofExcept (CallablePromotion.check p tree sibling)
    if (InputSlices.checkRequired p tree sibling).isOk then
      throw (IO.userError "omitted the callback from the required view")
    let rows := ((0, 1), callback tag) :: sibling
    unless (InputSlices.checkRequired p tree rows).isOk == !stale do
      throw (IO.userError "wrong physical source verdict")
    let joined := LiveClosureSource.check p tree
    if let .ok view := joined then
      unless view.input.entries == rows do throw (IO.userError "wrong property source or site")
    return joined.map fun _ => ()
  unless verdict.isOk == !stale && (← out.pathExists) == !stale do
    throw (IO.userError s!"{label}: unexpected promotion {repr verdict}")

private def method (tag : String) := "read /* " ++ tag ++ " */ () { return 7; }"

private def methodPlan (root : System.FilePath) (tag : String) : IO CallableReceiver.Plan := do
  let source := "/* 🌱 */ const api = { " ++ method tag ++ " }; " ++ kept ++
    " export { kept }; export const read = api.read;"
  IO.FS.writeFile (root / (tag ++ ".mjs")) source
  IO.ofExcept (CallableReceiver.prepare [(entry, source)] entry [.move ⟨entry, target, [0], .exact []⟩])

private def getter (tag : String) := "get value /* " ++ tag ++ " */ () { return 4; }"
private def setter (tag : String) := "set value(v) { /* " ++ tag ++ " */ this.saved = v; }"
private def nested (tag : String) := "['inner'] /* " ++ tag ++ " */ () { return 8; }"
private def maker (tag : String) := "make() { return { " ++ nested tag ++ " }; }"

private def objectPlan (root : System.FilePath) (label g s n : String) : IO CallableReceiver.Plan := do
  let source := "/* 🌱 */ const api = { " ++ getter g ++ ", " ++ setter s ++ ", " ++ maker n ++
    " }; " ++ kept ++ " export { kept, api };"
  IO.FS.writeFile (root / (label ++ ".mjs")) source
  IO.ofExcept (CallableReceiver.prepare [(entry, source)] entry [.move ⟨entry, target, [0], .exact []⟩])

private def methodStage (root : System.FilePath) (label : String) (texts : List String)
    (author p : CallableReceiver.Plan)
    (stale := false) :
    IO Unit := do
  let out := root / label
  let verdict ← certifyOutput (← outputParts author) out (root / "work") fun tree => do
    let _ ← IO.ofExcept (GraphRealization.check p.input p.initial p.final tree)
    let decoded ← IO.ofExcept (GraphRealization.decode p.input p.final tree)
    let installed ← IO.ofExcept (LinkedInput.installTemplates decoded p.final.templates)
    let some owner := installed.find target | throw (IO.userError "missing method owner")
    let [(0, .decl _ _ (.obj props))] := owner.body
      | throw (IO.userError "expected the moved object")
    let funcs ← match props with
      | [.method _ f] => pure [f]
      | [.getter _ g, .setter _ s, .method _ f] => do
        let [.ret (.obj [.method _ inner])] := f.body
          | throw (IO.userError "missing nested method on installed reparse")
        pure [g, s, f, inner]
      | _ => throw (IO.userError "wrong installed property kinds")
    unless funcs.length == texts.length && funcs.all (fun f => f.kind == .method && f.sourceSite.isNone) do
      throw (IO.userError "unexpected ordinary source site")
    let sibling := [((1, 1), kept)]
    let _ ← IO.ofExcept (CallablePromotion.check p tree sibling)
    if (InputSlices.checkRequired p tree sibling).isOk then
      throw (IO.userError "accepted missing method")
    let methods := texts.zipIdx.map fun (text, i) => ((0, i + 1), text)
    let rows := methods ++ sibling
    if !stale then
      -- Even the nested site is required independently of its enclosing text.
      for i in [:methods.length] do
        let fewer := rows.eraseIdx i
        let _ ← IO.ofExcept (CallablePromotion.check p tree fewer)
        if (InputSlices.checkRequired p tree fewer).isOk then
          throw (IO.userError "accepted incomplete method rows")
      if let a :: b :: rest := methods then
        let swapped := (a.1, b.2) :: (b.1, a.2) :: rest ++ sibling
        if (InputSlices.checkRequired p tree swapped).isOk then
          throw (IO.userError "accepted swapped accessor text")
    unless (InputSlices.checkRequired p tree rows).isOk == !stale do
      throw (IO.userError "wrong physical method verdict")
    let joined := LiveClosureSource.check p tree
    if let .ok view := joined then
      unless view.input.entries == rows do throw (IO.userError "wrong method coordinate")
    return joined.map fun _ => ()
  unless verdict.isOk == !stale && (← out.pathExists) == !stale do
    throw (IO.userError s!"{label}: unexpected method promotion {repr verdict}")

public def main (args : List String) : IO Unit := do
  let [dir] := args | throw (IO.userError "expected output directory")
  let root := System.FilePath.mk dir
  let old ← methodPlan root "before"
  let new ← methodPlan root "change"
  methodStage root "before" [method "before"] old old
  methodStage root "change" [method "change"] new new
  methodStage root "crossed" [method "before"] new old true
  methodStage root "reverse" [method "change"] old new true
  let texts := fun g s n => [getter g, setter s, maker n, nested n]
  let base ← objectPlan root "access" "L" "L" "L"
  methodStage root "access" (texts "L" "L" "L") base base
  for (label, g, s, n) in [("get", "R", "L", "L"), ("set", "L", "R", "L"), ("inner", "L", "L", "R")] do
    let changed ← objectPlan root label g s n
    methodStage root label (texts g s n) changed changed
    methodStage root (label ++ "-cross") (texts "L" "L" "L") changed base true
    methodStage root (label ++ "-reverse") (texts g s n) base changed true
  let a ← apiPlan root "left"
  let b ← apiPlan root "edit"
  apiStage root "left" a a "left"
  apiStage root "edit" b b "edit"
  -- Cross-check a different, independently valid split against the first plan.
  apiStage root "stale" b a "left" (stale := true)
  let original ← IO.ofExcept (split left)
  stage root "moved" original original .unchanged
  stage root "omitted" original original .omitted
  stage root "empty" original original .empty
  let edited ← IO.ofExcept (split (left.replace "🌱 L" "🌱 X"))
  stage root "tampered" edited original .tampered
  let renamed ← IO.ofExcept (split left [.rename ⟨target, "make", "build"⟩])
  stage root "renamed" renamed renamed .renamed
  let captured ← IO.ofExcept (split left [.rename ⟨target, "seed", "initial"⟩])
  stage root "captured" captured captured .captured
