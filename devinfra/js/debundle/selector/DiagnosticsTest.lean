module

import NativeJS.Parser
import Selector.Diagnostics

open Selector.Diagnostics

private def checkFeatures (source : String) (expected : Array Feature) : IO Unit := do
  let program ← IO.ofExcept (NativeJS.parse source)
  let actual ← IO.ofExcept (featuresForStatement program 0)
  unless actual.size == expected.size && expected.all actual.contains do
    throw (IO.userError s!"{source}: expected {repr expected}, got {repr actual}")

public def main : IO Unit := do
  checkFeatures "api.tools.open?.(other.go(), api['dynamic']);" #[
    .topLevelKind .expressionStatement, .callCallee "api.tools.open", .callCallee "other.go",
    .memberProperty "tools", .memberProperty "open", .memberProperty "go", .stringLiteral "dynamic"]
  checkFeatures "class Box { #data; read(x) { return x.#data(); } ['key'] = 3; }" #[
    .topLevelKind .classDeclaration, .classMember "#data", .classMember "read",
    .memberProperty "#data", .callCallee "x.#data", .stringLiteral "key", .numberLiteral "3"]
  checkFeatures "const {'key': x} = {'key': false, 1: STR_LITERAL_MATCHING_RE('hidden')};" #[
    .topLevelKind .variableDeclaration, .varKind .const, .objectKey "key", .objectKey "1", .boolLiteral false]
  checkFeatures "import x from 'pkg';" #[.topLevelKind .importDeclaration, .importSource "pkg"]
  checkFeatures "export { x } from 'pkg';" #[.topLevelKind .moduleDeclaration]
  checkFeatures "import('pkg');" #[.topLevelKind .expressionStatement, .callCallee "import", .stringLiteral "pkg"]
