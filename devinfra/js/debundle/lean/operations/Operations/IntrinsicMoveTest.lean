module

import Operations.IntrinsicMove
import Operations.Rename
import Operations.Reference
import EsmSplit.CoreJS.EqualArguments
import EsmSplit.CoreJS.SyntaxMatch
import EsmSplit.CoreJS.ConstructedOutput
import EsmSplit.ESTreeUnits
import NativeJs.Input

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink
open EsmSplit EsmSplit.Approaches.Operations EsmSplit.Approaches.Operations.IntrinsicMove

private def requests : List Operation :=
  [.move ⟨"entry.mjs", "handles.mjs", [0, 1, 2, 3], .exact []⟩,
   .rename ⟨"handles.mjs", "saved", "byteConstructor"⟩]

private def readOutput (next : GraphState) (dir : String) : IO ESTree.Files := do
  let [part] := next.checked.parts | throw (IO.userError "expected one original module")
  let mut files : ESTree.Files := ∅
  for name in ["entry.mjs", "handles.mjs"] do
    let source ← IO.FS.readFile (System.FilePath.mk dir / name)
    let read ← IO.ofExcept (NativeJs.resolveSource source)
    files := files.insert name (restoreProgram part.renames.restore (· == "handles.mjs") name read.program)
  return files

private def probe (w : World) {p q : Program} {d : Display}
    (transfer : ∀ {n site l tail} {s : State w},
      AtCall p d n site l tail s → Transfer p q d n site l tail s) : IO Unit := do
  let n := 100
  let source := (← IO.ofExcept (checkLink p)).forWorld w d
  let pre := (executableUnits source).take 4
  let u :: first :: second :: rest := (executableUnits source).drop 4
    | throw (IO.userError "missing callback and lookups")
  let l : Lookups :=
    ⟨first.id, first.env, "fresh", .uint8, second.id, second.env, "freshNext", "target"⟩
  let some ⟨cut⟩ := SyntaxMatch.listEq EqualArguments.unitMatch (executableUnits source)
      (pre ++ u :: l.global :: l.method :: rest) | throw (IO.userError "unexpected schedule")
  if root : source.ready.region = 0 then
    match ran : DirectCallSchedule.run callFn (n + 4) pre source.ready with
    | .ok () s =>
      match checked : directInitializer? s u with
      | some site =>
        have hit : AtCall p d n site l rest {s with region := site.id + 1} := by
          obtain ⟨env, x, f, arg, shape, reached⟩ :=
            suspend_checked (n := n) ran checked (l.global :: l.method :: rest)
          exact ⟨source, pre, env, x, .var f, [.var arg], _, root, by rw [← shape]; exact cut, reached⟩
        have replies := transfer hit
        let atCall := {s with region := site.id + 1}
        match answer : callFn (n + 2) site.callee .undef [site.argument] atCall with
        | .ok v mid =>
          let after := put mid site.result v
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
          let old := Val.obj (integerViewConstructor .uint8)
          let some ⟨original⟩ := checkOwn atCall globalObject l.kind.name old false
            | throw (IO.userError "unexpected original constructor")
          -- The fresh initializer's captured environment omits the saved
          -- variable. Compare through the enclosing linked module scope.
          let [(_, env)] := source.linked | throw (IO.userError "expected a single source scope")
          if saved : linkedValue atCall env "saved" = some old ∧
              linkedValue after env "saved" = some old then
            have _flip := hoistGlobal (kind := .uint8) (new := integerViewConstructor .uint16)
              n original glob saved.1 saved.2 (by decide)
            pure ()
          else throw (IO.userError "saved constructor changed")
          let some ⟨next⟩ := checkOwn after iter "next" method true
            | throw (IO.userError "expected own next")
          if ids : l.globalEnv.vars.lookup l.globalName = some a ∧
              l.methodEnv.vars.lookup l.methodName = some b ∧
              linkedValue (put after a ctor) l.methodEnv l.receiver = some (.obj iter) then
            have live : Fresh l after ctor method a b iter := ⟨ids.1, ids.2.1, glob, ids.2.2, next⟩
            match done : DirectCallSchedule.run callFn (n + 4) rest (put (put after a ctor) b method) with
            | .ok () final =>
              have _ends := replies.2.2 v mid ctor method a b iter (.ok ()) final answer live done
              let target := (← IO.ofExcept (checkLink q)).forWorld w d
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
              let .ok restored _ := getProp (callFn n) (.obj iter) (.str "next") final
                | throw (IO.userError "missing restored next")
              unless restored == arrayIteratorNextValue do throw (IO.userError "wrong restored next")
            | _ => throw (IO.userError "suffix failed")
          else throw (IO.userError "unstable receiver")
        | _ => throw (IO.userError "callback failed")
      | none => throw (IO.userError "missing direct call")
    | _ => throw (IO.userError "prefix failed")
  else throw (IO.userError "unexpected initial region")

public def main (args : List String) : IO Unit := do
  let [file, out, stale, unseen] := args | throw (IO.userError "expected source, output and two mutants")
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
      let decode files := ConstructedOutput.decodeConstructedOutput files moved.checked.program
        .standaloneECMAScript (some (.single "entry.mjs" file.nodes)) ["entry.mjs"]
      let actual := decode (← readOutput moved out)
      let ⟨decoded⟩ ← IO.ofExcept (ConstructedOutput.checkDecodedOutput actual moved.checked.program)
      let ⟨eq⟩ ← IO.ofExcept (moved.checkInstallation actual)
      for mutant in [stale, unseen] do
        let .error "reread output differs from the constructed CoreJS program" :=
            ConstructedOutput.checkDecodedOutput (decode (← readOutput moved mutant)) moved.checked.program
          | throw (IO.userError s!"expected CoreJS mismatch on {mutant}")
      if ordered : (moved.layout.proof matches .ordered _) = true then
        probe (referenceWorld []) (p := graph.installed) (q := moved.layout.installed)
          (d := moved.startupDisplay) (by
            obtain ⟨output, install, _, behavior⟩ := IntrinsicMove.installed initialized accepted ordered decoded
            have same := Except.ok.inj (install.symm.trans eq)
            subst output
            intro n site l tail s hit
            exact behavior hit)
      else throw (IO.userError "expected an ordered move")
