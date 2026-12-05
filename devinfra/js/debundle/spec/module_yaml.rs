//! The authored YAML shape of a [`LogicalModule`]. Every claim is one
//! `source_matches[]` entry: one that lists `bindings` claims declarations
//! (or free identifiers, by use site); one with `claim_statement: true`
//! claims its final statement as an anonymous statement, the statements before
//! it being context. Anonymous statements are numbered by their order among
//! the `claim_statement` entries.
//!
//! CLEANUP(added 2026-12-05): drop the legacy `anonymous_statements:` list once
//! gaffer-private's `DUCKTAPE_COMMIT` includes this change and its specs are
//! migrated (`debundle spec migrate-selectors`).

use std::collections::BTreeMap;

use serde::{Deserialize, Serialize};

use crate::LogicalModule;
use crate::annotations::{
    AnonymousStatement, BindingAnnotation, NoReentryCall, SourceMatch, SourceMatchBinding,
    SourceMatchClaim,
};
use crate::member_selectors::Member;
use crate::{SourceMatchIdentifierMode, deserialize_unique_annotations};

#[derive(Deserialize, Serialize)]
#[serde(deny_unknown_fields)]
pub struct LogicalModuleYaml {
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    members: Vec<Member>,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    source_matches: Vec<SourceMatchEntry>,
    #[serde(
        default,
        deserialize_with = "deserialize_unique_annotations",
        skip_serializing_if = "BTreeMap::is_empty"
    )]
    annotations: BTreeMap<String, BindingAnnotation>,
    /// Legacy spelling of `claim_statement` entries.
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    anonymous_statements: Vec<AnonymousStatement>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    comment: Option<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    note: Option<String>,
}

/// One authored `source_matches[]` entry.
#[derive(Deserialize, Serialize)]
#[serde(deny_unknown_fields)]
struct SourceMatchEntry {
    #[serde(rename = "match")]
    match_source: String,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    bindings: Vec<SourceMatchBinding>,
    /// Claim the final statement of `match` as an anonymous statement.
    #[serde(default, skip_serializing_if = "std::ops::Not::not")]
    claim_statement: bool,
    /// Identifiers must equal the chunk's instead of alpha-renaming: a
    /// minified-name pin, which `selector-debt` lists.
    #[serde(default, skip_serializing_if = "std::ops::Not::not")]
    exact: bool,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    no_reentry_call: Option<NoReentryCall>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    note: Option<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    comment: Option<String>,
}

#[derive(Debug, thiserror::Error)]
pub enum ModuleYamlError {
    #[error(
        "source_matches entry with `claim_statement: true` claims its final statement; \
         claim `bindings` in a separate entry"
    )]
    StatementWithBindings,
    #[error("source_matches entry sets `{field}` without `claim_statement: true`")]
    StatementFieldWithoutClaim { field: &'static str },
    #[error(
        "module uses both `anonymous_statements:` and `claim_statement` entries; \
         use only `claim_statement` entries"
    )]
    MixedStatementSpellings,
}

impl TryFrom<LogicalModuleYaml> for LogicalModule {
    type Error = ModuleYamlError;

    fn try_from(yaml: LogicalModuleYaml) -> Result<Self, Self::Error> {
        let LogicalModuleYaml {
            members,
            source_matches: entries,
            annotations,
            anonymous_statements: legacy,
            comment,
            note,
        } = yaml;
        let mut source_matches = Vec::new();
        let mut anonymous_statements = Vec::new();
        for entry in entries {
            let SourceMatchEntry {
                match_source,
                bindings,
                claim_statement,
                exact,
                no_reentry_call,
                note,
                comment,
            } = entry;
            if claim_statement {
                if !bindings.is_empty() {
                    return Err(ModuleYamlError::StatementWithBindings);
                }
                let (match_source, source_match) = if exact {
                    (Some(match_source), None)
                } else {
                    (
                        None,
                        Some(SourceMatch {
                            identifiers: SourceMatchIdentifierMode::AlphaAll,
                            target_binding: None,
                            match_source,
                        }),
                    )
                };
                anonymous_statements.push(AnonymousStatement {
                    match_source,
                    source_match,
                    no_reentry_call,
                    note,
                    comment,
                });
                continue;
            }
            for (field, set) in [
                ("exact", exact),
                ("no_reentry_call", no_reentry_call.is_some()),
                ("comment", comment.is_some()),
            ] {
                if set {
                    return Err(ModuleYamlError::StatementFieldWithoutClaim { field });
                }
            }
            source_matches.push(SourceMatchClaim {
                identifiers: SourceMatchIdentifierMode::AlphaAll,
                match_source,
                bindings,
                note,
            });
        }
        if !legacy.is_empty() {
            if !anonymous_statements.is_empty() {
                return Err(ModuleYamlError::MixedStatementSpellings);
            }
            anonymous_statements = legacy;
        }
        Ok(LogicalModule {
            members,
            source_matches,
            annotations,
            anonymous_statements,
            comment,
            note,
        })
    }
}

impl From<LogicalModule> for LogicalModuleYaml {
    fn from(module: LogicalModule) -> Self {
        let LogicalModule {
            members,
            source_matches,
            annotations,
            anonymous_statements,
            comment,
            note,
        } = module;
        let mut entries = source_matches
            .into_iter()
            .map(|claim| SourceMatchEntry {
                match_source: claim.match_source,
                bindings: claim.bindings,
                claim_statement: false,
                exact: false,
                no_reentry_call: None,
                note: claim.note,
                comment: None,
            })
            .collect::<Vec<_>>();
        // A statement with both or neither selector has no entry spelling;
        // keep the module's statements in the legacy list so it still
        // round-trips for repair.
        let representable = anonymous_statements
            .iter()
            .all(|statement| statement.match_source.is_some() != statement.source_match.is_some());
        let legacy = if representable {
            entries.extend(anonymous_statements.into_iter().map(|statement| {
                let AnonymousStatement {
                    match_source,
                    source_match,
                    no_reentry_call,
                    note,
                    comment,
                } = statement;
                let (match_source, exact) = match (match_source, source_match) {
                    (Some(exact), None) => (exact, true),
                    (None, Some(source_match)) => (source_match.match_source, false),
                    _ => unreachable!("checked representable above"),
                };
                SourceMatchEntry {
                    match_source,
                    bindings: Vec::new(),
                    claim_statement: true,
                    exact,
                    no_reentry_call,
                    note,
                    comment,
                }
            }));
            Vec::new()
        } else {
            anonymous_statements
        };
        LogicalModuleYaml {
            members,
            source_matches: entries,
            annotations,
            anonymous_statements: legacy,
            comment,
            note,
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn parse(yaml: &str) -> Result<LogicalModule, serde_yaml::Error> {
        serde_yaml::from_str(yaml)
    }

    #[test]
    fn claim_statement_entries_equal_the_legacy_spelling() {
        let legacy = parse(
            "source_matches:\n\
             \x20 - match: 'const a = 1;'\n\
             \x20   bindings: [a]\n\
             anonymous_statements:\n\
             \x20 - match: 'register(a);'\n\
             \x20   comment: exact\n\
             \x20 - source_match:\n\
             \x20     match: 'setup(); register(b);'\n\
             \x20   no_reentry_call: {callback_arguments: [0]}\n\
             \x20   note: alpha\n",
        )
        .unwrap();
        let unified = parse(
            "source_matches:\n\
             \x20 - match: 'register(a);'\n\
             \x20   claim_statement: true\n\
             \x20   exact: true\n\
             \x20   comment: exact\n\
             \x20 - match: 'const a = 1;'\n\
             \x20   bindings: [a]\n\
             \x20 - match: 'setup(); register(b);'\n\
             \x20   claim_statement: true\n\
             \x20   no_reentry_call: {callback_arguments: [0]}\n\
             \x20   note: alpha\n",
        )
        .unwrap();
        assert_eq!(legacy, unified);
        let written = serde_yaml::to_string(&legacy).unwrap();
        assert!(!written.contains("anonymous_statements"), "{written}");
        assert_eq!(parse(&written).unwrap(), legacy);
    }

    #[test]
    fn statement_fields_require_claim_statement() {
        for (yaml, expected) in [
            (
                "source_matches: [{match: 'f();', claim_statement: true, bindings: [f]}]",
                "claim `bindings` in a separate entry",
            ),
            (
                "source_matches: [{match: 'f();', exact: true}]",
                "sets `exact` without",
            ),
            (
                "source_matches: [{match: 'f();', comment: c}]",
                "sets `comment` without",
            ),
            (
                "source_matches: [{match: 'f();', claim_statement: true}]\n\
                 anonymous_statements: [{match: 'g();'}]",
                "both `anonymous_statements:`",
            ),
        ] {
            let error = parse(yaml).unwrap_err().to_string();
            assert!(error.contains(expected), "{yaml}: {error}");
        }
    }

    #[test]
    fn an_unrepresentable_legacy_statement_round_trips_in_the_legacy_list() {
        let module = parse(
            "anonymous_statements:\n\
             \x20 - match: 'f();'\n\
             \x20   source_match: {match: 'g();'}\n",
        )
        .unwrap();
        let written = serde_yaml::to_string(&module).unwrap();
        assert!(written.contains("anonymous_statements"), "{written}");
        assert_eq!(parse(&written).unwrap(), module);
    }
}
