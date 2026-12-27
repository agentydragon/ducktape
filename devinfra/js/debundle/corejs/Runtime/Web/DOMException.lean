module

public import CoreJS.Value.ObjectModel

@[expose] public section

/-! The Web IDL DOMException constructor, prototype, and legacy constants. -/

namespace CoreJS

@[match_pattern] abbrev DOMException.identity : HostIdentity := .embedder "DOMException"
@[match_pattern] abbrev DOMException.prototypeHandle : HostIdentity := .embedder "DOMException.prototype"

/-- Accessor keys and the corresponding native getter identities. -/
def DOMException.getters : List (String × String) :=
  ["code", "name", "message"].map fun key => (key, s!"get DOMException.prototype.{key}")

/-- Web IDL legacy constants, installed in the same order on both DOMException objects. -/
def domExceptionConstants : List (PropertyKey × Property) :=
  ["INDEX_SIZE_ERR", "DOMSTRING_SIZE_ERR", "HIERARCHY_REQUEST_ERR", "WRONG_DOCUMENT_ERR",
    "INVALID_CHARACTER_ERR", "NO_DATA_ALLOWED_ERR", "NO_MODIFICATION_ALLOWED_ERR", "NOT_FOUND_ERR",
    "NOT_SUPPORTED_ERR", "INUSE_ATTRIBUTE_ERR", "INVALID_STATE_ERR", "SYNTAX_ERR",
    "INVALID_MODIFICATION_ERR", "NAMESPACE_ERR", "INVALID_ACCESS_ERR", "VALIDATION_ERR",
    "TYPE_MISMATCH_ERR", "SECURITY_ERR", "NETWORK_ERR", "ABORT_ERR", "URL_MISMATCH_ERR",
    "QUOTA_EXCEEDED_ERR", "TIMEOUT_ERR", "INVALID_NODE_TYPE_ERR", "DATA_CLONE_ERR"].zipIdx.map
    fun (key, i) => (.str key, .data (.num (Float.ofNat (i + 1))) false true false)

def domExceptionPrototypeFor (errorPrototype : Addr) (domExceptionConstructor : Val) : Obj :=
  let getters := DOMException.getters.map fun (key, identity) =>
    (PropertyKey.str key, Property.accessor (.host (.embedder identity)) .undef true true)
  { proto := some errorPrototype,
    props := getters ++ domExceptionConstants ++
      [(PropertyKey.str "constructor", .data domExceptionConstructor true false true),
        stringTag "DOMException"] }

def domExceptionConstructorObjectFor (functionPrototype domExceptionPrototype : Addr) : Obj :=
  { proto := some functionPrototype, code := some (.host DOMException.identity),
    props :=
      [(PropertyKey.str "length", Property.data (.num 0) false false true),
        (.str "name", .data (.str "DOMException") false false true),
        (.str "prototype", .data (.obj domExceptionPrototype) false false false)] ++ domExceptionConstants }

end CoreJS

end
