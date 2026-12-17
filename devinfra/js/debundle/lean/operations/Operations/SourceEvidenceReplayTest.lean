module

import Operations.SourceAllocation
import Operations.SourceMethod
import Operations.SourceStartupOrigin
import Operations.SourceEvidenceReplay
import Operations.SourceReplayWorld
import EsmSplit.ESTreeEmit
import EsmSplit.ModuleFiles

open EsmSplit EsmSplit.Approaches.Operations ModuleFiles CoreJS

private def entry := "entry.mjs"
private def target := "parts/factory.mjs"
private def left := "function () { /* 🌱 L */ return 7; }"
private def right := "function () { /* 🌱 R */ return 7; }"

private def helpers :=
  "function show(fn){return fn.toString();}" ++
  "function read(fn, again){return (again ? read : show)(again ? fn[0] : fn, false);}"

private def source (first : String) :=
  "function marker() {} function make(){return [" ++ first ++ "," ++ right ++ "];}" ++
  "const pair = make(); let current = pair[0]; const alias = current; current = pair[1];" ++
  "let order = ''; const saved = alias.toString;" ++
  "const box = { get value(){ order += 'g'; return current; } };" ++
  helpers ++
  "export const a = read(pair, true);" ++
  "export const b = box.value.toString((order += 'a', current = alias));" ++
  "if (a !== '" ++ left ++ "' || b !== '" ++ right ++ "' || order !== 'ga') throw 'wrong receiver';" ++
  "alias.toString = function(){order += 'o'; return this === alias ? 'override' : 'wrong';};" ++
  "export const custom = alias.toString();" ++
  "if (custom !== 'override' || order !== 'gao') throw 'override';" ++
  "pair[1].other = saved; const again = pair[1].other();" ++
  "if (again !== b) throw 'alias';" ++
  "export const label = marker.name; export const answer = alias() + pair[1](); export { order };"

private def plan (first : String) (edit := false) (tail := "") : Except String CallableReceiver.Plan :=
  let ops : List Operation := [.move ⟨entry, target, [1], .exact []⟩, .rename ⟨entry, "marker", "shown"⟩]
  let tail := if edit then "const text = read([make], true);" else tail
  let ops := if edit then ops ++ [.rename ⟨target, "make", "build"⟩] else ops
  CallableReceiver.prepare [(entry, source first ++ tail)] entry ops

private def capture (readEdited : Bool) : Except String CallableReceiver.Plan :=
  let first := "function () { return seed; }"
  let source := "const seed = 7; function make(){return [" ++ first ++ "," ++ right ++ "];}" ++
    helpers ++ "const pair = make(); const captured = pair[0]; export { captured as read };" ++
    "export const sibling = read([pair[1]], true);" ++
    "if (sibling !== '" ++ right ++ "') throw 'wrong sibling';" ++
    (if readEdited then "const text = read(pair, true);" else "")
  CallableReceiver.prepare [(entry, source)] entry
    [.move ⟨entry, target, [0, 1], .exact []⟩, .rename ⟨target, "seed", "initial"⟩]

private def firstReader := "function () { /* A */ return value; }"
private def secondReader := "function () { /* B */ return value; }"

private def allocationSource :=
  "function makeA(value){return " ++ firstReader ++ ";}" ++
  "function makeB(value){return " ++ secondReader ++ ";}" ++
  "function marker(){} function show(fn){return fn.toString();}" ++
  "export const a = makeA(7); export const b = makeA(9); export const c = makeB(7);" ++
  "export const leftText = show(a); export const rightText = show(c);" ++
  "export const first = a.toString(); export const repeat = b.toString();" ++
  "export const fresh = makeA(11); const alias = fresh; export const refs = [alias, fresh];" ++
  "export const via = fresh.toString();" ++
  "export const patched = makeA(11); patched.note = 1; export const changed = patched.toString();" ++
  "export const kept = makeA(13); export const shownText = show(kept);" ++
  "export const extra = makeA(14); export const keptText = kept.toString();" ++
  "function touch(fn){const other = fn; other.note = 2; return leftText;}" ++
  "export const written = makeA(13); export const sameText = touch(written);" ++
  "export const writtenText = written.toString();"

/-- Even an inherited getter returning the right method must leave the
state intact. Its receiver is the reader, not the prototype. -/
private def methodControl (s : State World.probe) (receiver getter : Addr) : IO Unit := do
  let .ok () changed := modifyObj functionProto (fun o =>
      { o with props := (.str "toString", .accessor (.obj getter) .undef false true) :: o.props }) s
    | throw (IO.userError "could not install inherited method getter")
  let dispatch (writes : Bool) : Call World.probe := fun f base args => do
    unless f == .obj getter && base == .obj receiver && args.isEmpty do
      unknown "incorrect method getter call"
    if writes then modifyState fun t => { t with region := t.region + 1 }
    return .obj functionToString
  unless (SourceMethod.intrinsic? s receiver).isSome && (SourceMethod.intrinsic? changed receiver).isNone do
    throw (IO.userError "ordinary method evidence must stop at an inherited getter")
  let check := fun writes => SourceMethod.checked? (dispatch writes) receiver changed
  unless (check false).isSome && (check true).isNone do
    throw (IO.userError "failed to distinguish a getter write from an inert read")

private def linkedReads {p tree} {cert : SourceReplayWorld.Certified p tree}
    (site other : SourceAllocation.Origin cert) (program : Program)
    (side : program = p.initial.installed ∨ program = cert.candidate) : IO Unit := do
  let some h := SourceLinkOrigin.hoist? site program side | throw (IO.userError "missing linked factory")
  let some wrong := SourceLinkOrigin.hoist? other program side | throw (IO.userError "missing second hoist")
  -- Read an external binding and allocate an array in the next unit.
  let some carried := SourceStartupOrigin.startup? h 194 11 14 .independentDecls
    | throw (IO.userError "independent declarations did not carry the reader")
  unless carried.read.pre.map LinkedUnit.id == [12, 13] && carried.arg == 11 do
    throw (IO.userError "wrong prefix for carried reader")
  -- A successful write to the protected closure can leave its source
  -- unchanged. The declaration frame must still reject that prefix.
  if (SourceStartupOrigin.startup? h 194 15 17 .independentDecls).isSome then
    throw (IO.userError "accepted a competing object write")
  if (SourceStartupOrigin.startup? h 194 4 9 .independentDecls).isSome then
    throw (IO.userError "silently fell back to receiver revalidation")
  -- Units 4 and 5 call the same factory. Units 9 and 10 read those readers
  -- directly after the other allocations and two intervening calls to show.
  let some a := SourceStartupOrigin.startup? h 194 4 9 .checkedCalls | throw (IO.userError "first startup read")
  let some b := SourceStartupOrigin.startup? h 194 5 10 .revalidate | throw (IO.userError "second startup read")
  unless a.arg == 7 && b.arg == 9 && a.allocation.addr != b.allocation.addr &&
      a.read.pre.map LinkedUnit.id == [5, 6, 7, 8] do
    throw (IO.userError "missing distinct allocations or intervening units")
  methodControl b.read.inside b.allocation.addr a.allocation.addr
  -- A returned intrinsic read followed by a second factory allocation.
  let some kept := SourceStartupOrigin.startup? h 194 18 21 .checkedCalls
    | throw (IO.userError "reader did not survive show and factory")
  unless kept.read.pre.map LinkedUnit.id == [19, 20] && kept.arg == 13 do
    throw (IO.userError "missing call prefix")
  for r in [a, b, carried, kept] do
    let .ok (value, text) after := r.allocation.readBoth 194 r.read.inside
      | throw (IO.userError "startup reader or verified source stopped")
    unless value == .num r.arg && text == .str firstReader &&
        (StateMatch.probe r.read.inside after).isSome do
      throw (IO.userError "wrong startup capture, source or state")
  -- The alias write returns exactly the same text as show. It does not
  -- qualify for the frame even though normal startup succeeds.
  if (SourceStartupOrigin.startup? h 194 23 25 .checkedCalls).isSome then
    throw (IO.userError "accepted a write through the reader alias")
  if (SourceStartupOrigin.startup? wrong 194 4 9).isSome then
    throw (IO.userError "accepted wrong linked factory")
  if (a.allocation.check? a.read.inside b.allocation.addr 197).isSome then
    throw (IO.userError "accepted same-code different receiver")
  -- Synthetic change to a captured cell, leaving code and the receiver untouched.
  let some cell := a.allocation.env.vars.lookup site.d.param | throw (IO.userError "missing capture")
  let stale := a.read.inside.assign cell (.num 9)
  unless (a.allocation.check? stale a.allocation.addr 197).isSome &&
      (a.allocation.observe? stale a.allocation.addr 197).isNone do
    throw (IO.userError "stale capture was not distinguished from intact code")

private def allocations {p tree} (cert : SourceReplayWorld.Certified p tree)
    (s : State World.probe) : IO Unit := do
  let some leftSite := SourceAllocation.origin? cert 0 | throw (IO.userError "missing first factory")
  let some rightSite := SourceAllocation.origin? cert 1 | throw (IO.userError "missing second factory")
  linkedReads leftSite rightSite p.initial.installed (.inl rfl)
  linkedReads leftSite rightSite cert.candidate (.inr rfl)
  unless leftSite.text == firstReader && rightSite.text == secondReader do
    throw (IO.userError "unexpected reader text")
  let program := p.initial.installed
  let .ok linked _ := link program (initialState World.probe program.regions p.final.startupDisplay)
    | throw (IO.userError "missing factory scopes")
  let some (_, env) := linked.find? fun pair => (pair.2.vars.lookup "makeA").isSome
    | throw (IO.userError "missing factory module")
  let .ok (.obj f) _ := readVar env "makeA" s | throw (IO.userError "missing makeA")
  let .ok (.obj g) _ := readVar env "makeB" s | throw (IO.userError "missing makeB")
  let some a := SourceAllocation.allocate? leftSite s f (.num 7) | throw (IO.userError "first allocation")
  let some b := SourceAllocation.allocate? leftSite a.state f (.num 9) | throw (IO.userError "repeat allocation")
  let some c := SourceAllocation.allocate? rightSite b.state g (.num 7) | throw (IO.userError "other allocation")
  let live := c.state
  unless a.addr != b.addr && (a.env.vars.lookup "value") != (b.env.vars.lookup "value") do
    throw (IO.userError "reused capture")
  unless (a.observe? live a.addr 8).isSome && (b.observe? live b.addr 8).isSome &&
      (c.observe? live c.addr 8).isSome do throw (IO.userError "lost allocation evidence")
  for (addr, value, text) in [(a.addr, Val.num 7, firstReader), (b.addr, .num 9, firstReader),
      (c.addr, .num 7, secondReader)] do
    let .ok got after := Machine.call 12 (.obj addr) .undef [] live | throw (IO.userError "reader call failed")
    unless got == value && (StateMatch.probe live after).isSome do throw (IO.userError "wrong capture")
    let .ok (.str source) final :=
        SourceEvidenceReplay.invoke cert.view 9 (.obj functionToString) (.obj addr) [] after
      | throw (IO.userError "source read failed")
    unless source == .text text && (StateMatch.probe after final).isSome do
      throw (IO.userError "unexpected source after call")
  -- A reachable same-site receiver is still a different allocation.
  if (a.observe? live b.addr 8).isSome then throw (IO.userError "accepted wrong receiver")
  -- Synthetic state corruption, not an evaluator transition. Change only
  -- the key; an unguarded lookup would return a different approved row.
  let some obj := live.objAt a.addr | throw (IO.userError "missing reader")
  let some (.closure (.mk name kind self params body _) closed fields) := obj.code
    | throw (IO.userError "missing closure")
  let swapped := Func.mk name kind self params body (some rightSite.d.key)
  let .ok () forged := modifyObj a.addr (fun o =>
      { o with code := some (.closure swapped closed fields) }) live | throw (IO.userError "swap failed")
  let .ok (.str wrong) _ :=
      SourceEvidenceReplay.invoke cert.view 9 (.obj functionToString) (.obj a.addr) [] forged
    | throw (IO.userError "sibling key was not verified")
  unless wrong == .text secondReader && (a.check? forged a.addr 8).isNone do
    throw (IO.userError "accepted swapped valid key")
  if (a.check? { live with display := [] } a.addr 8).isSome then throw (IO.userError "accepted stale display")

private inductive Case where
  | normal | tamper | omitted | edited | wrong | fuel | stale | mismatch | stripped | earlier | staleGraph | captured | allocation
  deriving BEq

private def hiddenRow {p tree fuel} (c : SourceEvidenceReplay.Checked p tree fuel) : IO Unit := do
  let program := p.initial.installed
  let .ok linked _ := link program (initialState World.probe program.regions p.final.startupDisplay)
    | throw (IO.userError "link failed")
  let some (_, env) := linked.find? fun pair => (pair.2.vars.lookup "read").isSome
    | throw (IO.userError "missing reader")
  let .ok fn _ := readVar env "read" c.state | throw (IO.userError "missing read")
  let .ok pair _ := readVar env "pair" c.state | throw (IO.userError "missing pair")
  let .ok receiver _ := getProp (Machine.call fuel) pair (.str "1") c.state
    | throw (IO.userError "missing second closure")
  let args := [receiver, Val.bool false]
  let r := c.state.heap.size
  unless c.state.cells.size == r do throw (IO.userError "unaligned private rows")
  let hidden : Addr := ⟨r, 0⟩
  let s := { c.state with
    heap := c.state.heap.push #[{ proto := none, props := [] }]
    cells := c.state.cells.push #[⟨some (.obj hidden), true⟩] }
  -- Same visible arguments, but a captured binding now points into the private row.
  let some slot := env.vars.lookup "show" | throw (IO.userError "missing captured show binding")
  if SourceEvidenceReplay.canAdvance (s.assign slot (.obj hidden)) hidden fn .undef args then
    throw (IO.userError "accepted a visible reference into the hidden row")
  if (c.privateCall? s r (.obj hidden) .undef args).isSome then
    throw (IO.userError "accepted a callee in the hidden row")
  if (c.privateCall? s r fn (.obj hidden) args).isSome then
    throw (IO.userError "accepted a receiver in the hidden row")
  if (c.privateCall? s r fn .undef [receiver, .obj hidden]).isSome then
    throw (IO.userError "accepted an argument in the hidden row")
  let some result := c.privateCall? s r fn .undef args
    | throw (IO.userError "independent row rejected")
  let .ok (.str text) after := result.val | throw (IO.userError "recursive read failed")
  unless text == .text right && after.cellAt hidden == s.cellAt hidden do
    throw (IO.userError "wrong authenticated source or changed hidden binding")
  -- Test the successful swap covered by advance_write, including the final heap.
  unless SourceEvidenceReplay.canAdvance s hidden fn .undef args do
    throw (IO.userError "independent write move rejected")
  let .ok () late := writeCell hidden (.num 42) after | throw (IO.userError "late write failed")
  let .ok () early := writeCell hidden (.num 42) s | throw (IO.userError "early write failed")
  let .ok (.str moved) final := SourceEvidenceReplay.invoke c.view fuel fn .undef args early
    | throw (IO.userError "advanced write stopped recursive read")
  unless moved == text && (StateMatch.probe late final).isSome do
    throw (IO.userError "write did not commute with recursive read")
  let objects : Array Obj := #[]
  let bindings : Array CoreJS.Binding := #[⟨some (.num 42), false⟩]
  let .ok (.str other) actual :=
      SourceEvidenceReplay.invoke c.view fuel fn .undef args (s.put r objects bindings)
    | throw (IO.userError "replaced row stopped recursive read")
  unless other == text && (StateMatch.probe actual (after.put r objects bindings)).isSome do
    throw (IO.userError "recursive read depended on hidden state")

private def stage (root : System.FilePath) (name : String) (author p : CallableReceiver.Plan)
    (kind : Case) : IO Unit := do
  let parts ← author.final.checked.parts.mapM fun part => do
    let programs ← IO.ofExcept (ESTreeEmit.corePrograms ⟨part.file.name, part.modules⟩
      author.final.nodes part.file.source (some part.file.name) part.renames.display)
    pure ({ programs, source := part.file.source, sourceNodes := part.file.nodes,
            renames := part.renames } : OutputPart)
  let out := root / name
  let verdict ← certifyOutput parts out (root / "work") fun tree => do
    let universal := SourceReplayWorld.check p tree
    if kind == .staleGraph then
      discard <| IO.ofExcept (SourceReplayWorld.check author tree)
      if (GraphRealization.check p.input p.initial p.final tree).isOk then
        throw (IO.userError "stale graph passed physical realization")
      return universal.map fun _ => ()
    let checked := SourceEvidenceReplay.check p tree (if kind == .fuel then 0 else 200)
    let accept := checked.map fun _ => ()
    if kind == .tamper then
      -- The changed comment is invisible to lowered program identity.
      discard <| IO.ofExcept (GraphRealization.check p.input p.initial p.final tree)
      let .error "missing or changed physical callable source" := universal |
        throw (IO.userError "expected physical slice mismatch")
      return accept
    let certificate ← IO.ofExcept universal
    let some moved := certificate.candidate.find target | throw (IO.userError "missing split")
    if moved.body.isEmpty then throw (IO.userError "empty split")
    let view := certificate.view
    if kind == .stripped then
      let some file := tree.files.get? target | throw (IO.userError "missing moved file")
      let stripped := { tree with files := tree.files.insert target { file with sourceText := none } }
      return (SourceReplayWorld.check p stripped).map fun _ => ()
    if kind == .omitted then
      let fewer := view.input.entries.drop 1
      discard <| IO.ofExcept (CallablePromotion.check p tree fewer)
      return (InputSlices.checkRequired p tree fewer).map fun _ => ()
    if kind == .edited || kind == .wrong then
      let (.unknown (.model "unverified ordinary callable source") _,
           .unknown (.model "unverified ordinary callable source") _) ←
          IO.ofExcept (LiveClosureSource.replay view 200 SourceEvidenceReplay.invoke) |
        throw (IO.userError "unverified receiver did not stop both runs")
      return accept
    if kind == .earlier then
      let (.throw (.str (.text "before")) _, .throw (.str (.text "before")) _) ←
          IO.ofExcept (LiveClosureSource.replay view 200 SourceEvidenceReplay.invoke) |
        throw (IO.userError "argument throw did not precede dispatch")
      return accept
    if kind == .fuel then
      let (.fuel, .fuel) ← IO.ofExcept (LiveClosureSource.replay view 0 SourceEvidenceReplay.invoke) |
        throw (IO.userError "expected exhaustion")
      return accept
    let (.unknown .., .unknown ..) ← IO.ofExcept (LiveClosureSource.replay view 200) |
      throw (IO.userError "outer-only dispatch unexpectedly answered a returned call")
    let witness ← IO.ofExcept checked
    if kind == .stale then
      let decoded ← IO.ofExcept (GraphRealization.decode p.input p.final tree)
      let installed ← IO.ofExcept (LinkedInput.installTemplates decoded p.final.templates)
      let stale := LiveClosureSource.run (SourceEvidenceReplay.invoke view) [] 200 installed
      let .unknown (.model "stale callable display") _ := stale |
        throw (IO.userError "expected stale display refusal")
      return (SourceEvidenceReplay.agree (.ok () witness.state) stale).map fun _ => ()
    if kind == .mismatch then
      -- Alter just the region of an otherwise identical normal state.
      let changed := { witness.state with region := witness.state.region + 1 }
      let bad := SourceEvidenceReplay.agree (.ok () witness.state) (.ok () changed)
      let .error "startup states differ" := bad | throw (IO.userError "expected state mismatch")
      return bad.map fun _ => ()
    unless witness.state.display == p.final.startupDisplay && !p.final.startupDisplay.isEmpty do
      throw (IO.userError "expected a nonempty final display")
    if kind == .normal then hiddenRow witness
    if kind == .allocation then allocations certificate witness.state
    return accept
  let expected := kind == .normal || kind == .captured || kind == .allocation
  unless verdict.isOk == expected && (← out.pathExists) == expected do
    throw (IO.userError s!"{name}: unexpected promotion {repr verdict}")

public def main (args : List String) : IO Unit := do
  let [dir] := args | throw (IO.userError "expected test output directory")
  let root := System.FilePath.mk dir
  let original ← IO.ofExcept (plan left)
  IO.FS.writeFile (root / entry) (source left)
  let .unknown .. := runProgram World.probe original.final.startupDisplay 200 original.initial.installed |
    throw (IO.userError "stock evaluator did not stop")
  let .unknown .. := Machine.runProgram World.probe original.final.startupDisplay 200 original.initial.installed |
    throw (IO.userError "stock machine did not stop")
  stage root "split" original original .normal
  stage root "omitted" original original .omitted
  stage root "fuel" original original .fuel
  stage root "stale" original original .stale
  let altered ← IO.ofExcept (plan (left.replace "🌱 L" "🌱 X"))
  stage root "tamper" altered original .tamper
  let edited ← IO.ofExcept (plan left true)
  stage root "edited" edited edited .edited
  let wrong ← IO.ofExcept (plan left false "const text = read([{toString: saved}], true);")
  stage root "wrong" wrong wrong .wrong
  stage root "stripped" original original .stripped
  stage root "mismatch" original original .mismatch
  let earlier ← IO.ofExcept (plan left false
    "function fail(){ throw 'before'; } const late = pair[1].toString(fail());")
  stage root "earlier" earlier earlier .earlier
  let captured ← IO.ofExcept (capture false)
  stage root "capture" captured captured .captured
  let requested ← IO.ofExcept (capture true)
  stage root "capture-edited" requested requested .edited
  stage root "stale-graph" captured requested .staleGraph
  let factory ← IO.ofExcept (CallableReceiver.prepare [(entry, allocationSource)] entry
    [.move ⟨entry, target, [0, 1], .exact []⟩, .rename ⟨entry, "marker", "shown"⟩])
  stage root "allocation" factory factory .allocation
