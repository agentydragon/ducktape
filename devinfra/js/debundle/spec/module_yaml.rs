//! The authored YAML shape of a [`LogicalModule`]. Every claim is one
//! `source_matches[]` entry: one that lists `bindings` claims declarations
//! (or free identifiers, by use site); one with `claim_statement: true`
//! claims its final statement as an anonymous statement, the statements before
//! it being context. Anonymous statements are numbered by their order among
//! the `claim_statement` entries.

use std::collections::BTreeMap;

use serde::{Deserialize, Serialize};

use crate::annotations::{
    AnonymousStatement, BindingAnnotation, NoReentryCall, SourceMatchBinding, SourceMatchClaim,
};
use crate::member_selectors::Member;
use crate::{LogicalModule, ModuleImport, ResidualInterval};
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
    #[serde(default, skip_serializing_if = "Option::is_none")]
    comment: Option<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    note: Option<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    imports: Option<Vec<ModuleImport>>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    residual_interval: Option<ResidualInterval>,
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
    #[error("imports: an empty list; omit `imports` to derive the module's imports")]
    EmptyImports,
    #[error("imports: {entry:?} is listed more than once")]
    DuplicateImport { entry: ModuleImport },
}

impl TryFrom<LogicalModuleYaml> for LogicalModule {
    type Error = ModuleYamlError;

    fn try_from(yaml: LogicalModuleYaml) -> Result<Self, Self::Error> {
        let LogicalModuleYaml {
            members,
            source_matches: entries,
            annotations,
            comment,
            note,
            imports,
            residual_interval,
        } = yaml;
        if let Some(imports) = &imports {
            if imports.is_empty() {
                return Err(ModuleYamlError::EmptyImports);
            }
            let mut seen = std::collections::BTreeSet::new();
            for entry in imports {
                if !seen.insert(entry) {
                    return Err(ModuleYamlError::DuplicateImport {
                        entry: entry.clone(),
                    });
                }
            }
        }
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
                anonymous_statements.push(AnonymousStatement {
                    match_source,
                    identifiers: if exact {
                        SourceMatchIdentifierMode::Exact
                    } else {
                        SourceMatchIdentifierMode::AlphaAll
                    },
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
        Ok(LogicalModule {
            members,
            source_matches,
            annotations,
            anonymous_statements,
            comment,
            note,
            imports,
            residual_interval,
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
            imports,
            residual_interval,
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
        entries.extend(anonymous_statements.into_iter().map(|statement| {
            let AnonymousStatement {
                match_source,
                identifiers,
                no_reentry_call,
                note,
                comment,
            } = statement;
            SourceMatchEntry {
                match_source,
                bindings: Vec::new(),
                claim_statement: true,
                exact: identifiers == SourceMatchIdentifierMode::Exact,
                no_reentry_call,
                note,
                comment,
            }
        }));
        LogicalModuleYaml {
            members,
            source_matches: entries,
            annotations,
            comment,
            note,
            imports,
            residual_interval,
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
    fn claim_statement_entries_round_trip_in_statement_order() {
        let module = parse(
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
        assert_eq!(
            module
                .anonymous_statements
                .iter()
                .map(|statement| (statement.match_source.as_str(), statement.identifiers))
                .collect::<Vec<_>>(),
            [
                ("register(a);", SourceMatchIdentifierMode::Exact),
                ("setup(); register(b);", SourceMatchIdentifierMode::AlphaAll),
            ]
        );
        let written = serde_yaml::to_string(&module).unwrap();
        assert_eq!(parse(&written).unwrap(), module);
    }

    #[test]
    fn imports_round_trip_in_order() {
        let module = parse(
            "imports:\n\
             \x20 - module: features/views/table\n\
             \x20 - chunk: vendor\n\
             \x20 - {chunk: vendor, module: generated/runtime}\n",
        )
        .unwrap();
        assert_eq!(
            module.imports,
            Some(vec![
                ModuleImport::Module {
                    module: crate::ModulePath::parse("features/views/table", "").unwrap(),
                },
                ModuleImport::Chunk {
                    chunk: "vendor".to_owned(),
                },
                ModuleImport::Qualified {
                    chunk: "vendor".to_owned(),
                    module: crate::ModulePath::parse("generated/runtime", "").unwrap(),
                },
            ])
        );
        let written = serde_yaml::to_string(&module).unwrap();
        assert_eq!(parse(&written).unwrap(), module);
    }

    #[test]
    fn imports_reject_empty_duplicate_and_unknown_entries() {
        for (yaml, expected) in [
            ("imports: []", "omit `imports`"),
            ("imports: [{chunk: a}, {chunk: a}]", "listed more than once"),
            ("imports: [{file: a}]", "did not match any variant"),
            (
                "imports: [{module: a, chunk: b, file: c}]",
                "did not match any variant",
            ),
        ] {
            let error = parse(yaml).unwrap_err().to_string();
            assert!(error.contains(expected), "{yaml}: {error}");
        }
    }

    #[test]
    fn module_entries_name_another_module_of_the_chunk() {
        let chunk = |entry: &str| {
            BTreeMap::from([(
                "main".to_owned(),
                BTreeMap::from([
                    (
                        "a".to_owned(),
                        parse(&format!("imports: [{entry}]")).unwrap(),
                    ),
                    ("b".to_owned(), LogicalModule::default()),
                ]),
            )])
        };
        assert!(crate::validate_module_imports(&chunk("{module: b}")).is_ok());
        for (entry, expected) in [
            ("{module: a}", "lists the module itself"),
            ("{module: c}", "unknown module `c`"),
            (
                "{chunk: other, module: b}",
                "unknown qualified module `other::b`",
            ),
        ] {
            let error = crate::validate_module_imports(&chunk(entry)).unwrap_err();
            assert!(error.contains(expected), "{entry}: {error}");
        }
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
        ] {
            let error = parse(yaml).unwrap_err().to_string();
            assert!(error.contains(expected), "{yaml}: {error}");
        }
    }
}
