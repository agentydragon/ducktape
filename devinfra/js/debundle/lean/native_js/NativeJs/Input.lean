import NativeJs.Parser
import NativeJs.Resolve
import Hash.Sha256.Fast
import Hash.Sha256.Hex

namespace NativeJs

def resolveSource (source : String) (identifierSpans := false) : Except String ResolvedProgram :=
  parse source identifierSpans >>= resolve

/-- Authenticate and decode the same bytes that supply the typed tree and its source spans. -/
def readModule (path : System.FilePath) (sourceHash : Option String := none) : IO ResolvedProgram := do
  let bytes ← IO.FS.readBinFile path
  if let some digest := sourceHash then
    unless Hash.Sha256.Hex.encode (Hash.Sha256.Fast.sha256 bytes) == digest do
      throw (IO.userError s!"{path}: resolved placement source_sha256 differs from source bytes")
  let some source := String.fromUTF8? bytes
    | throw (IO.userError s!"{path}: source is not UTF-8")
  IO.ofExcept ((resolveSource source).mapError fun why => s!"{path}: {why}")

end NativeJs
