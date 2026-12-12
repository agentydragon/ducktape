module

public import NativeJs.Parser
public import NativeJs.Resolve

public section

namespace NativeJs

structure ResolvedSourceWithConstructorOffsets where
  resolved : ResolvedProgram
  constructorOffsets : Array Nat

def resolveSource (source : String) (identifierSpans := false) (sourceRanges := false) : Except String ResolvedProgram :=
  parse source identifierSpans (sourceRanges := sourceRanges) >>= resolve

def resolveSourceWithConstructorOffsets (source : String) (identifierSpans := false) :
    Except String ResolvedSourceWithConstructorOffsets := do
  let (parsed, constructorOffsets) ← parseWithConstructorOffsets source identifierSpans
  let resolved ← resolve parsed
  return { resolved, constructorOffsets }

private def readSource (path : System.FilePath) : IO String := do
  let bytes ← IO.FS.readBinFile path
  let some source := String.fromUTF8? bytes
    | throw (IO.userError s!"{path}: source is not UTF-8")
  return source

/-- Decode the bytes that supply the typed tree and its source spans. -/
def readModule (path : System.FilePath) (identifierSpans := false) (sourceRanges := false) : IO ResolvedProgram := do
  let source ← readSource path
  IO.ofExcept ((resolveSource source identifierSpans sourceRanges).mapError fun why => s!"{path}: {why}")

/-- Decode and record constructor offsets in one parser pass. -/
def readModuleWithConstructorOffsets (path : System.FilePath) (identifierSpans := false) :
    IO ResolvedSourceWithConstructorOffsets := do
  let source ← readSource path
  IO.ofExcept ((resolveSourceWithConstructorOffsets source identifierSpans).mapError fun why => s!"{path}: {why}")

end NativeJs

end
