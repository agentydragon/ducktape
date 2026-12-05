use crate::BindingSourceKind;
use serde::{Deserialize, Serialize};

#[derive(Debug, Clone, Deserialize, Serialize, PartialEq, Eq)]
#[serde(deny_unknown_fields)]
pub struct Member {
    /// Public export name. Defaults to the bound `selector.binding.name`.
    #[serde(skip_serializing_if = "Option::is_none")]
    #[serde(default)]
    pub name: Option<String>,
    /// Raw authored selector syntax. Keep this permissive so invalid YAML can
    /// still be listed and repaired; semantic code validates it before use.
    pub selector: RawMemberSelector,
}

/// The permissive selector shape stored in module YAML. It preserves missing
/// and conflicting selector keys for validation diagnostics and repair tools.
#[derive(Debug, Clone, Default, Deserialize, Serialize, PartialEq, Eq)]
#[serde(deny_unknown_fields)]
pub struct RawMemberSelector {
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub binding: Option<BindingSelector>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub reads_member: Option<ReadsMemberSelector>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub makes_decorate_call: Option<MakesDecorateCallSelector>,
}

/// Pin a member by the **member it reads** off an object, instead of by this
/// member's own (re-minify-fragile) minified name. The canonical shape is a TS
/// codegen helper `function ls(c){ return c.uniqueId }` whose stable identity is
/// "the function that reads `.uniqueId` off the codegen context" — pinned by the
/// invariant property name `.uniqueId` (and optionally the object it reads off),
/// never by the minified `ls`. Resolved through the dependency graph's `reads_member`
/// EDB: the unique declaring source_unit whose body reads the named member.
#[derive(Debug, Clone, Deserialize, Serialize, Eq, PartialEq, Ord, PartialOrd)]
#[serde(deny_unknown_fields)]
pub struct ReadsMemberSelector {
    /// The property name `X` the target reads (`obj.X`). Required — the relation
    /// is "reads member `.member`".
    pub member: String,
    /// Optional object constraint: the readable `name:` of another member the
    /// property is read off (`@object.member`). Narrows "the source_unit that reads
    /// `.X`" to "the source_unit that reads `.X` **off `@object`**" — the codegen
    /// context being the canonical object. The object anchor resolves first:
    /// the object's already-resolved minified binding rides the relational edge.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub object: Option<String>,
    /// Optional statement-kind constraint disambiguating when several source_units read
    /// the member (e.g. `function_declaration`).
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub kind: Option<BindingSourceKind>,
}

/// `makes_decorate_call` EDB: the unique declaring source_unit whose binding is the
/// **callee** of an esbuild/TypeScript `__decorate`-style decorator application.
/// The byte-identical-across-modules helper copies have
/// no anchor in their own body; this selector pins each by the **class it
/// decorates** — a separately-pinned entity — so the edge survives a rebuild
/// while the helper's minified name does not.
#[derive(Debug, Clone, Deserialize, Serialize, Eq, PartialEq, Ord, PartialOrd)]
#[serde(deny_unknown_fields)]
pub struct MakesDecorateCallSelector {
    /// The decorated class: the readable `name:` of another member that is the base
    /// of the decorator application's 2nd argument (`C.prototype` or bare `C`).
    /// Required — it is the re-minify-invariant anchor the selector rides ("the
    /// helper that decorates `@ClassAnchor`"). Resolved like a `reads_member`
    /// object anchor: the class's already-resolved minified binding rides the edge.
    pub class: String,
    /// Optional decorated **member name** (the 3rd-argument string literal,
    /// `"isVisible"`). Narrows "the helper that decorates `@C`" to "the helper that
    /// decorates `@C`'s `isVisible`" when needed. Absent ⟹ any decorated member of
    /// the class (the common case — one helper decorates many members of one class).
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub member: Option<String>,
    /// Optional statement-kind constraint. The esbuild decorate helper is always a
    /// `variable_declarator`; the constraint narrows past any non-var source_unit that
    /// spuriously shares the class anchor on a full bundle.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub kind: Option<BindingSourceKind>,
}

#[derive(Debug, Clone, Deserialize, Serialize, Eq, PartialEq, Ord, PartialOrd)]
#[serde(deny_unknown_fields)]
pub struct BindingSelector {
    pub name: String,
    #[serde(skip_serializing_if = "Option::is_none")]
    #[serde(default)]
    pub kind: Option<BindingSourceKind>,
}

impl RawMemberSelector {
    /// Normalize authored selector syntax into the existing semantic union.
    /// This is intentionally fallible: callers that edit specs can retain the
    /// raw value after reporting the error, while semantic consumers require
    /// the returned `MemberSelectorSpec`.
    pub fn validate(&self) -> std::result::Result<MemberSelectorSpec, MemberSelectorError> {
        match (&self.binding, &self.reads_member, &self.makes_decorate_call) {
            (Some(binding), None, None) => Ok(MemberSelectorSpec::Binding(binding.clone())),
            (None, Some(reads_member), None) => {
                Ok(MemberSelectorSpec::ReadsMember(reads_member.clone()))
            }
            (None, None, Some(makes_decorate_call)) => Ok(MemberSelectorSpec::MakesDecorateCall(
                makes_decorate_call.clone(),
            )),
            (None, None, None) => Err(MemberSelectorError::MissingSelector),
            _ => Err(MemberSelectorError::MultipleSelectors),
        }
    }
}

#[derive(Debug, Clone, Eq, PartialEq, Ord, PartialOrd)]
pub enum MemberSelectorSpec {
    Binding(BindingSelector),
    ReadsMember(ReadsMemberSelector),
    MakesDecorateCall(MakesDecorateCallSelector),
}

#[derive(
    Debug, Clone, Copy, Eq, PartialEq, Ord, PartialOrd, Serialize, Deserialize, thiserror::Error,
)]
#[serde(rename_all = "snake_case")]
pub enum MemberSelectorError {
    #[error(
        "members[].selector must include one of `binding`, \
             `reads_member`, or `makes_decorate_call`"
    )]
    MissingSelector,
    #[error(
        "members[].selector must use exactly one of `binding`, \
             `reads_member`, or `makes_decorate_call`"
    )]
    MultipleSelectors,
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn selector_kinds_conflict() {
        let selector: RawMemberSelector = serde_json::from_str(
            r#"{ "binding": { "name": "x" }, "reads_member": { "member": "m" } }"#,
        )
        .unwrap();
        assert!(
            selector.validate().is_err(),
            "a member must use exactly one selector kind",
        );
    }
}
