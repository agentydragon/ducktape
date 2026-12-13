import Lake
open Lake DSL System

package esm_split

require hash from git "https://github.com/pure-algebra/lean4-hash.git" @ "ab7eda433f0390fde7aa240189761540c9744c79"

/-- Writes `Selector/Globals.lean` from the resolver's global-name list, as the
`//devinfra/js/debundle/lean/selectors:globals_source` genrule does for Bazel. -/
target selectorGlobals pkg : FilePath := do
  let json := pkg.dir / ".." / "selectors" / "resolution" / "selector_resolve" / "globals.json"
  let out := pkg.buildDir / "gen" / "Selector" / "Globals.lean"
  let src ← inputTextFile json
  src.mapM fun json => do
    buildFileUnlessUpToDate' out do
      createParentDirs out
      IO.FS.writeFile out <| s!"module\n\n@[expose] public def Selector.Globals.names : Array String := #" ++ (← IO.FS.readFile json)
    return out

lean_lib Selector where
  srcDir := "selectors"
  globs := #[.submodules `Selector]

-- Declared after `Selector`: Lake resolves a module in the last library that claims it.
lean_lib SelectorGlobals where
  srcDir := defaultBuildDir / "gen"
  roots := #[`Selector.Globals]
  extraDepTargets := #[`selectorGlobals]

lean_lib SelectorRegex where
  srcDir := "selector_regex"
  roots := #[`SelectorRegex]

-- Footprint analysis (`lower`) and translation validator (`translate`).
lean_lib TranslationValidation where
  srcDir := "x/translation_validation"
  roots := #[`Effects, `Intrinsics, `IntrinsicMembers, `LowerMain, `Translate, `TranslateInput, `TranslateMain]

@[default_target]
lean_lib EsmSplit

lean_lib Operations where
  srcDir := "operations"
  globs := #[.submodules `Operations]

lean_lib NativeJs where
  srcDir := "native_js"
  globs := #[.submodules `NativeJs]

lean_exe native_js where
  root := `NativeJs.Main
  srcDir := "native_js"

lean_exe operations where
  root := `Operations.Main
  srcDir := "operations"

lean_exe lower where
  root := `LowerMain
  srcDir := "x/translation_validation"

lean_exe evalorder where
  root := `EvalOrder
  srcDir := "x/es_order"

lean_exe translate where
  root := `TranslateMain
  srcDir := "x/translation_validation"

lean_exe corejs where
  root := `EsmSplit.CoreJSMain

lean_exe analysis_inventory where
  root := `AnalysisInventory
  srcDir := "x/translation_validation"
