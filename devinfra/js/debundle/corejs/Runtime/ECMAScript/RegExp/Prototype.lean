module

public import CoreJS.Runtime.ECMAScript.SpecRealm.Heap

@[expose] public section

/-! The initial RegExp prototype and the functions backing its accessors. -/

namespace CoreJS

def regexpSplitHandle : HostIdentity := .intrinsic .«%RegExp.prototype[%Symbol.split%]%»

def regexpPrototype : Obj :=
  { proto := some objectProto, props := SpecRealm.propertiesFixed .«%RegExp.prototype%» }

def regexpGetterObject (name : String) (getter : RegExpGetter) : Obj :=
  let label := "get " ++ name
  let f := Func.mk (.fixed label) .method false [] [.ret (.prim (.regExpGet getter) [.this])]
  { proto := some functionProto, code := some (.closure f ⟨[], .undef, none⟩ []),
    props :=
      [("length", .data (.num 0) false false true), ("name", .data (.str label) false false true)] }

end CoreJS

end
