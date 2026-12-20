module

import Operations.CheckpointSelection
import Operations.IntrinsicMove
import Operations.Rename
import Operations.Reference
import EsmSplit.CoreJS.Equivalence.SyntaxMatch
import EsmSplit.CoreJS.Modules.ConstructedOutput
import EsmSplit.ESTreeUnits
import NativeJs.Input

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink
open EsmSplit EsmSplit.Approaches.Operations EsmSplit.Approaches.Operations.IntrinsicMove

private def requests : List Operation :=
  [.move ⟨"entry.mjs", "handles.mjs", [0, 1, 2, 3, 4], .exact []⟩,
   .rename ⟨"handles.mjs", "saved", "byteConstructor"⟩]

private def readOutput (next : GraphState) (dir : String) : IO ESTree.Files := do
  let [part] := next.checked.parts | throw (IO.userError "expected one original module")
  let mut files : ESTree.Files := ∅
  for name in ["entry.mjs", "handles.mjs"] do
    let source ← IO.FS.readFile (System.FilePath.mk dir / name)
    let read ← IO.ofExcept (NativeJs.resolveSource source)
    files := files.insert name (restoreProgram part.renames.restore (· == "handles.mjs") name read.program)
  return files

/-- Take the two live lookups from the reached suffix. Keep both scopes,
the unit identities and the untouched tail by construction. -/
private def lookups? : (us : List LinkedUnit) →
    Option (Σ l : Lookups, {rest : List LinkedUnit // us = l.global :: l.method :: rest ∧ l.kind = .uint8})
  | (i, a, e) :: (j, b, d) :: rest => do
    let l : Lookups := ⟨i, e, "fresh", .uint8, j, d, "freshNext", "target"⟩
    let ⟨first⟩ ← SyntaxMatch.stmtEq a l.global.stmt
    let ⟨second⟩ ← SyntaxMatch.stmtEq b l.method.stmt
    return ⟨l, rest, by rw [first, second]; exact ⟨rfl, rfl⟩⟩
  | _ => none

private def probe (w : World) {p q : Program} {d : Display}
    (ordered : OrderedLinks p q) (suspends expectThrow : Bool) : IO Unit := do
  let n := 497 -- 512 ticks on both sides, including the full verification function
  let source := (← IO.ofExcept (checkLink p)).forWorld w d
  let target := (← IO.ofExcept (checkLink q)).forWorld w d
  let .error _ := locate ordered source target n 3 | throw (IO.userError "accepted non-call")
  let .error _ := MachineCheckpoint.select (beforeJobs w d 0 p) none
    | throw (IO.userError "accepted exhaustion")
  let ⟨c, transfer⟩ ← IO.ofExcept (locate ordered source target n 4)
  let some ⟨l, rest, cut, kind⟩ := lookups? c.rest | throw (IO.userError "unexpected lookup schedule")
  let atCall := c.atCall
  let exports ← IO.ofExcept (EntryExports.resolve "entry.mjs" source.linked)
  let some pending := exports.lookup "pending" | throw (IO.userError "missing promise binding")
  let queued (s : State w) : IO Addr := do
    let some (.obj promise) := (s.cellAt pending).bind (·.value)
      | throw (IO.userError "missing promise")
    unless s.jobs.size == 1 && (s.objAt promise).bind Obj.promise == some (.pending []) do
      throw (IO.userError "premature drain")
    return promise
  match answer : c.production with
  | .throw e mid =>
    unless expectThrow && e == .str "callback" do throw (IO.userError "unexpected throw")
    have _target := transfer.production.symm.trans (transfer.source.thrown answer).2
    let _ ← queued mid
    let .error _ := MachineCheckpoint.select (.throw e mid) none | throw (IO.userError "accepted throw")
    let some a := l.globalEnv.vars.lookup l.globalName | throw (IO.userError "missing fresh binding")
    unless (mid.cellAt a).bind (·.value) == none do throw (IO.userError "read after throw")
  | .ok v mid =>
    if expectThrow then throw (IO.userError "expected callback throw")
    if suspends then discard (queued mid)
    let after := c.after v mid
    let some a := l.globalEnv.vars.lookup l.globalName | throw (IO.userError "missing fresh binding")
    let some b := l.methodEnv.vars.lookup l.methodName | throw (IO.userError "missing method binding")
    let ctor := Val.obj (integerViewConstructor .uint16)
    let some (.obj iter) := linkedValue after l.methodEnv l.receiver
      | throw (IO.userError "missing iterator")
    let some obj := after.objAt iter | throw (IO.userError "lost iterator")
    let some (.data method ..) := obj.props.lookup (.str "next")
      | throw (IO.userError "missing replacement")
    unless method != arrayIteratorNextValue do throw (IO.userError "stale method")
    let some ⟨glob⟩ := checkOwn after globalObject l.kind.name ctor false
      | throw (IO.userError "stale constructor")
    let old := Val.obj (integerViewConstructor l.kind)
    let some ⟨original⟩ := checkOwn atCall globalObject l.kind.name old false
      | throw (IO.userError "unexpected original constructor")
    -- The fresh initializer's captured environment omits the saved
    -- variable. Compare through the enclosing linked module scope.
    let [(_, env)] := source.linked | throw (IO.userError "expected a single source scope")
    if saved : linkedValue atCall env "saved" = some old ∧
        linkedValue after env "saved" = some old then
      have _flip := hoistGlobal (kind := l.kind) (new := integerViewConstructor .uint16)
        n original glob saved.1 saved.2 (by rw [kind]; decide)
      pure ()
    else throw (IO.userError "saved constructor changed")
    let some ⟨next⟩ := checkOwn after iter "next" method true
      | throw (IO.userError "expected own next")
    if ids : l.globalEnv.vars.lookup l.globalName = some a ∧
        l.methodEnv.vars.lookup l.methodName = some b ∧
        linkedValue (put after a ctor) l.methodEnv l.receiver = some (.obj iter) then
      have live : Fresh l after ctor method a b iter := ⟨ids.1, ids.2.1, glob, ids.2.2, next⟩
      match done : Machine.runUnits (n+15) rest (put (put after a ctor) b method) with
      | .ok () paused =>
        have hit := (returned transfer.source cut answer live).trans done
        if suspends then discard (queued paused)
        match drain : Machine.drainJobs (n+15) (n+15) paused with
        | .ok () final =>
          have left := MachineCheckpoint.of_drain (error := none) (s := paused) hit drain
          have _target := transfer.production.symm.trans left
          if suspends then
            let promise ← queued mid
            unless final.jobs.isEmpty && (final.objAt promise).bind Obj.promise == some (.fulfilled (.num 99)) do
              throw (IO.userError "promise did not settle")
          for scope in [source.linked, target.linked] do
            let cells ← IO.ofExcept (EntryExports.resolve "entry.mjs" scope)
            for (name, expected) in [("saved", Val.obj (integerViewConstructor .uint8)),
                ("savedNext", arrayIteratorNextValue), ("fresh", ctor), ("freshNext", method),
                ("replace", method)] do
              let some addr := cells.lookup name | throw (IO.userError s!"missing export {name}")
              unless (final.cellAt addr).bind (·.value) == some expected do
                throw (IO.userError s!"wrong exported value for {name}")
          let some _ := checkOwn final globalObject l.kind.name (.obj (integerViewConstructor .uint8)) false
            | throw (IO.userError "constructor was not restored")
          let .ok restored _ := getProp (Machine.call n) (.obj iter) (.str "next") final
            | throw (IO.userError "missing restored next")
          unless restored == arrayIteratorNextValue do throw (IO.userError "wrong restored next")
        | _ => throw (IO.userError "drain failed")
      | .fuel => throw (IO.userError "verification exhausted its budget")
      | _ => throw (IO.userError "suffix failed")
    else throw (IO.userError "unstable receiver")
  | _ => throw (IO.userError "callback stopped")

private def run (file : String) (expectThrow : Bool) (outputs : Option (String × String × String)) : IO Unit := do
  let text ← IO.FS.readFile file
  let parsed ← IO.ofExcept (NativeJs.resolveSource text)
  let file ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program)
  let input ← IO.ofExcept (({ profile := .standaloneECMAScript } : GraphInput).push file)
  match initialized : GraphState.init [] "entry.mjs" input with
  | .error why => throw (IO.userError why)
  | .ok graph =>
    match accepted : applyAll (·.apply · []) graph requests with
    | .error failure => throw (IO.userError failure.refusal.reason)
    | .ok moved =>
      let some (out, stale, unseen) := outputs | do
        if ordered : (moved.layout.proof matches .ordered _) = true then
          return ← probe (referenceWorld []) (d := moved.startupDisplay)
            (GraphState.applyAll_orderedLinks accepted ordered) true expectThrow
        throw (IO.userError "expected ordered move")
      let decode files := ConstructedOutput.decodeConstructedOutput files moved.checked.program
        .standaloneECMAScript (some (.single "entry.mjs" file.nodes)) ["entry.mjs"]
      let actual := decode (← readOutput moved out)
      let ⟨decoded⟩ ← IO.ofExcept (ConstructedOutput.checkDecodedOutput actual moved.checked.program)
      let ⟨eq⟩ ← IO.ofExcept (moved.checkInstallation actual)
      for (mutant, expected) in [(stale, "reread output differs from the constructed CoreJS program"),
          (unseen, "entry.mjs: emitted syntax differs from original closure unit 11")] do
        match ConstructedOutput.checkDecodedOutput (decode (← readOutput moved mutant)) moved.checked.program with
        | .error why => unless why == expected do throw (IO.userError s!"unexpected refusal: {why}")
        | .ok _ => throw (IO.userError s!"accepted mutant {mutant}")
      if ordered : (moved.layout.proof matches .ordered _) = true then
        probe (referenceWorld []) (p := graph.installed) (q := moved.layout.installed)
          (d := moved.startupDisplay) (by
            obtain ⟨output, install, _, behavior⟩ := IntrinsicMove.installed initialized accepted ordered decoded
            have same := Except.ok.inj (install.symm.trans eq)
            subst output
            exact behavior) false false
      else throw (IO.userError "expected an ordered move")

public def main (args : List String) : IO Unit := do
  let [file, out, stale, unseen, suspended, throwing] := args | throw (IO.userError "missing fixtures")
  run file false (some (out, stale, unseen))
  run suspended false none
  run throwing true none
