module

@[expose] public section

/-! Uses of `import.meta` that a host promise makes the same in every module.

TODO: derive these from one model of `HostGetImportMetaProperties` instead of adding a case per host function:
`TODO.md` § One description of the module host. Do not add a case before that is settled. -/

namespace CoreJS

inductive SharedMeta where
  /-- `import.meta.<key>` is `undefined`. -/
  | absentKey (key : String)
  /-- `import.meta.require` called with a literal absolute path. Only the call is shared: the function
  itself may differ between modules. -/
  | absoluteRequire
  deriving DecidableEq

def SharedMeta.key : SharedMeta → String
  | .absentKey key => key
  | .absoluteRequire => "require"

end CoreJS

end
