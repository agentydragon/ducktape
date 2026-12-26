module

@[expose] public section

/-! Uses of `import.meta` and `import()` that the `host` section makes the same in every module. -/

namespace CoreJS

inductive SharedMeta where
  /-- `import.meta.<key>` is `undefined`. -/
  | absentKey (key : String)
  /-- `import.meta.require` called with a literal absolute path. Only the call is shared: the function
  itself may differ between modules. -/
  | absoluteRequire
  /-- `import()` of the host module `specifier`, or of any specifier that begins with it if it ends in `/`. -/
  | hostImport (specifier : String)
  deriving DecidableEq

/-- The key of `import.meta` that the use reads. -/
def SharedMeta.key? : SharedMeta → Option String
  | .absentKey key => some key
  | .absoluteRequire => some "require"
  | .hostImport _ => none

end CoreJS

end
