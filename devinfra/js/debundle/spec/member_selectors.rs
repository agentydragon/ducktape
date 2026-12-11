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
        self.binding
            .clone()
            .map(MemberSelectorSpec::Binding)
            .ok_or(MemberSelectorError::MissingSelector)
    }
}

#[derive(Debug, Clone, Eq, PartialEq, Ord, PartialOrd)]
pub enum MemberSelectorSpec {
    Binding(BindingSelector),
}

#[derive(
    Debug, Clone, Copy, Eq, PartialEq, Ord, PartialOrd, Serialize, Deserialize, thiserror::Error,
)]
#[serde(rename_all = "snake_case")]
pub enum MemberSelectorError {
    #[error("members[].selector must include `binding`")]
    MissingSelector,
}
