module

public import NativeJs.Parser
public import NativeJs.Resolve
public import Hash.Sha256.Fast
public import Hash.Sha256.Hex

public section

namespace NativeJs

structure ResolvedSourceWithConstructorOffsets where
  source : String
  resolved : ResolvedProgram
  constructorOffsets : Array Nat

def resolveSource (source : String) (identifierSpans := false) : Except String ResolvedProgram :=
  parse source identifierSpans >>= resolve

def resolveSourceWithConstructorOffsets (source : String) : Except String ResolvedSourceWithConstructorOffsets := do
  let (parsed, constructorOffsets) ← parseWithConstructorOffsets source
  let resolved ← resolve parsed
  return { source, resolved, constructorOffsets }

private def readSource (path : System.FilePath) (sourceHash : Option String) : IO String := do
  let bytes ← IO.FS.readBinFile path
  if let some digest := sourceHash then
    unless Hash.Sha256.Hex.encode (Hash.Sha256.Fast.sha256 bytes) == digest do
      throw (IO.userError s!"{path}: resolved placement source_sha256 differs from source bytes")
  let some source := String.fromUTF8? bytes
    | throw (IO.userError s!"{path}: source is not UTF-8")
  return source

/-- Authenticate and decode the same bytes that supply the typed tree and its source spans. -/
def readModule (path : System.FilePath) (sourceHash : Option String := none) : IO ResolvedProgram := do
  let source ← readSource path sourceHash
  IO.ofExcept ((resolveSource source).mapError fun why => s!"{path}: {why}")

/-- Authenticate, decode and record constructor offsets in one parser pass. -/
def readModuleWithConstructorOffsets (path : System.FilePath) (sourceHash : Option String := none) :
    IO ResolvedSourceWithConstructorOffsets := do
  let source ← readSource path sourceHash
  IO.ofExcept ((resolveSourceWithConstructorOffsets source).mapError fun why => s!"{path}: {why}")

end NativeJs

end
