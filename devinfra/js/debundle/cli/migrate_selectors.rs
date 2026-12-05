//! `debundle spec migrate-selectors`: rewrite legacy `anonymous_statements:`
//! lists as `source_matches[]` entries with `claim_statement: true`, in place.
//!
//! Only the legacy blocks are rewritten (a `#` comment inside one is
//! dropped); every other line is kept. A file is written only when it parses to the same typed
//! spec before and after.
//!
//! CLEANUP(added 2026-12-05): delete with the legacy `anonymous_statements:`
//! spelling (`spec/module_yaml.rs`).

use std::collections::BTreeMap;
use std::path::{Path, PathBuf};

use anyhow::{Context, Result, bail, ensure};
use clap::Args as ClapArgs;
use serde::Deserialize;
use serde_yaml::{Mapping, Value};

use spec::LogicalModule;
use spec_modules::collect_module_files;

#[derive(Debug, ClapArgs)]
pub struct MigrateSelectorsArgs {
    /// Modules tree root; every module file under it is migrated.
    #[arg(
        long = "modules",
        conflicts_with = "spec",
        required_unless_present = "spec"
    )]
    modules_root: Option<PathBuf>,
    /// A flat spec file.
    #[arg(long)]
    spec: Option<PathBuf>,
    /// Report the files that would change and fail if any would; write nothing.
    #[arg(long)]
    check: bool,
}

pub fn run(args: MigrateSelectorsArgs, output: &mut dyn std::io::Write) -> Result<()> {
    let files = match (&args.modules_root, &args.spec) {
        (Some(root), None) => collect_module_files(root)?
            .into_iter()
            .map(|path| (path, Kind::Module))
            .collect(),
        (None, Some(spec)) => vec![(spec.clone(), Kind::Flat)],
        _ => bail!("pass exactly one of --modules or --spec"),
    };
    let mut changed = 0;
    for (path, kind) in files {
        let before = std::fs::read_to_string(&path)
            .with_context(|| format!("reading {}", path.display()))?;
        let Some(after) =
            migrate_text(&before).with_context(|| format!("migrating {}", path.display()))?
        else {
            continue;
        };
        kind.ensure_same_spec(&path, &before, &after)?;
        changed += 1;
        writeln!(output, "{}", path.display())?;
        if !args.check {
            yaml_edit::write_bytes_atomic(&path, after.as_bytes())?;
        }
    }
    ensure!(
        !args.check || changed == 0,
        "{changed} file(s) still use `anonymous_statements:`"
    );
    Ok(())
}

/// The part of a flat spec the migration touches. Other fields are ignored,
/// so partial specs (e2e cases, whose harness supplies `inputs`) also check.
#[derive(Deserialize, PartialEq)]
struct FlatModules {
    #[serde(default)]
    logical_modules: BTreeMap<String, BTreeMap<String, LogicalModule>>,
}

#[derive(Clone, Copy)]
enum Kind {
    Module,
    Flat,
}

impl Kind {
    fn ensure_same_spec(self, path: &Path, before: &str, after: &str) -> Result<()> {
        let same = match self {
            Kind::Module => {
                serde_yaml::from_str::<LogicalModule>(before)?
                    == serde_yaml::from_str::<LogicalModule>(after)
                        .with_context(|| format!("re-reading migrated {}", path.display()))?
            }
            Kind::Flat => {
                serde_yaml::from_str::<FlatModules>(before)?
                    == serde_yaml::from_str::<FlatModules>(after)
                        .with_context(|| format!("re-reading migrated {}", path.display()))?
            }
        };
        ensure!(
            same,
            "{}: the migrated text reads as a different spec",
            path.display()
        );
        Ok(())
    }
}

/// The text with every block-style `anonymous_statements:` list folded into
/// its sibling `source_matches:` list, or `None` when there is none.
fn migrate_text(text: &str) -> Result<Option<String>> {
    let mut lines = text.lines().map(str::to_owned).collect::<Vec<_>>();
    let mut migrated = false;
    while let Some(key) = lines
        .iter()
        .position(|line| key_of(line) == Some("anonymous_statements"))
    {
        let indent = indent_of(&lines[key]);
        ensure!(
            lines[key].trim_end() == format!("{}anonymous_statements:", " ".repeat(indent)),
            "line {}: only a block-style `anonymous_statements:` list can be migrated",
            key + 1
        );
        let end = block_end(&lines, key, indent);
        let entries = statement_entries(&lines[key..end], indent)?;
        lines.drain(key..end);
        let (parent_start, parent_end) = parent_range(&lines, key, indent);
        let sibling = (parent_start..parent_end).find(|&line| {
            indent_of(&lines[line]) == indent && key_of(&lines[line]) == Some("source_matches")
        });
        match sibling {
            Some(sibling) => {
                ensure!(
                    lines[sibling].trim() == "source_matches:",
                    "line {}: only a block-style `source_matches:` list can take migrated entries",
                    sibling + 1
                );
                let at = block_end(&lines, sibling, indent);
                lines.splice(at..at, entries);
            }
            None => {
                let mut block = vec![format!("{}source_matches:", " ".repeat(indent))];
                block.extend(entries);
                lines.splice(key..key, block);
            }
        }
        migrated = true;
    }
    Ok(migrated.then(|| {
        let mut out = lines.join("\n");
        if text.ends_with('\n') {
            out.push('\n');
        }
        out
    }))
}

/// `claim_statement` entries for the legacy list in `block` (its key line
/// first), indented as list items of a key at `indent`.
fn statement_entries(block: &[String], indent: usize) -> Result<Vec<String>> {
    // Each line keeps its newline: a block scalar ending the list keeps its
    // final line break.
    let text = block
        .iter()
        .map(|line| format!("{}\n", line.get(indent..).unwrap_or("")))
        .collect::<String>();
    let document: Mapping = serde_yaml::from_str(&text)?;
    let Some(Value::Sequence(statements)) = document.get("anonymous_statements") else {
        bail!("`anonymous_statements:` is not a list");
    };
    let entries = statements
        .iter()
        .map(|statement| {
            let Value::Mapping(statement) = statement else {
                bail!("an `anonymous_statements` entry is not a mapping");
            };
            let mut entry = Mapping::new();
            match (statement.get("match"), statement.get("source_match")) {
                (Some(exact), None) => {
                    entry.insert("match".into(), exact.clone());
                    entry.insert("claim_statement".into(), true.into());
                    entry.insert("exact".into(), true.into());
                }
                (None, Some(Value::Mapping(source_match))) => {
                    ensure!(
                        source_match.len() == 1,
                        "a `source_match` with fields beside `match` has no entry spelling"
                    );
                    let template = source_match
                        .get("match")
                        .context("`source_match` without `match`")?;
                    entry.insert("match".into(), template.clone());
                    entry.insert("claim_statement".into(), true.into());
                }
                _ => bail!(
                    "an `anonymous_statements` entry needs exactly one of `match` or `source_match`"
                ),
            }
            for (field, value) in statement {
                let name = field.as_str().context("non-string key")?;
                if !matches!(name, "match" | "source_match") {
                    entry.insert(field.clone(), value.clone());
                }
            }
            Ok(Value::Mapping(entry))
        })
        .collect::<Result<Vec<_>>>()?;
    let pad = " ".repeat(indent + 2);
    Ok(serde_yaml::to_string(&entries)?
        .lines()
        .map(|line| {
            if line.is_empty() {
                String::new()
            } else {
                format!("{pad}{line}")
            }
        })
        .collect())
}

fn indent_of(line: &str) -> usize {
    line.len() - line.trim_start_matches(' ').len()
}

/// The mapping key a line starts, if any.
fn key_of(line: &str) -> Option<&str> {
    let trimmed = line.trim_start_matches(' ');
    let (key, _) = trimmed.split_once(':')?;
    (!key.is_empty()
        && key
            .chars()
            .all(|ch| ch.is_ascii_alphanumeric() || ch == '_'))
    .then_some(key)
}

/// One past the last line of the block under the key at `key`: lines indented
/// deeper, blank lines, and `- ` items at the key's own indent.
fn block_end(lines: &[String], key: usize, indent: usize) -> usize {
    let mut end = key + 1;
    for (index, line) in lines.iter().enumerate().skip(key + 1) {
        let trimmed = line.trim_start_matches(' ');
        let line_indent = indent_of(line);
        if trimmed.is_empty() {
            continue;
        }
        if line_indent > indent || (line_indent == indent && trimmed.starts_with("- ")) {
            end = index + 1;
        } else {
            break;
        }
    }
    end
}

/// The lines of the mapping that holds a key at `indent` near `at`.
fn parent_range(lines: &[String], at: usize, indent: usize) -> (usize, usize) {
    let shallower = |line: &String| {
        let trimmed = line.trim_start_matches(' ');
        !trimmed.is_empty() && !trimmed.starts_with('#') && indent_of(line) < indent
    };
    let start = lines[..at.min(lines.len())]
        .iter()
        .rposition(shallower)
        .map_or(0, |line| line + 1);
    let end = lines
        .iter()
        .enumerate()
        .skip(at)
        .find(|(_, line)| shallower(line))
        .map_or(lines.len(), |(line, _)| line);
    (start, end)
}

#[cfg(test)]
mod tests {
    use super::*;

    fn migrate(text: &str) -> String {
        let after = migrate_text(text).unwrap().expect("migrated");
        assert_eq!(
            serde_yaml::from_str::<LogicalModule>(text).unwrap(),
            serde_yaml::from_str::<LogicalModule>(&after).unwrap(),
            "{after}"
        );
        after
    }

    #[test]
    fn statements_join_existing_source_matches_and_keep_other_lines() {
        let after = migrate(
            "# provenance\n\
             anonymous_statements:\n\
             \x20 - match: 'register(a);'\n\
             \x20   note: exact pin\n\
             \x20 - source_match:\n\
             \x20     match: |\n\
             \x20       setup();\n\
             \x20       register(b);\n\
             source_matches:\n\
             \x20 - match: 'const a = 1;' # kept\n\
             \x20   bindings: [a]\n\
             note: module\n",
        );
        assert!(
            after.starts_with("# provenance\nsource_matches:\n  - match: 'const a = 1;' # kept\n"),
            "{after}"
        );
        assert!(!after.contains("anonymous_statements"), "{after}");
        assert!(after.ends_with("note: module\n"), "{after}");
    }

    #[test]
    fn a_module_without_source_matches_gets_the_list() {
        let after = migrate("anonymous_statements:\n- match: f();\n  comment: c\n");
        assert!(after.starts_with("source_matches:\n"), "{after}");
    }

    #[test]
    fn flat_spec_lists_are_rewritten_per_logical_module() {
        let text = "logical_modules:\n\
                    \x20 static/app:\n\
                    \x20   a:\n\
                    \x20     anonymous_statements:\n\
                    \x20       - { match: 'f();' }\n\
                    \x20   b:\n\
                    \x20     source_matches:\n\
                    \x20       - { match: 'const x = 1;', bindings: [x] }\n\
                    \x20     anonymous_statements:\n\
                    \x20       - source_match: { match: 'g(x);' }\n";
        let after = migrate_text(text).unwrap().unwrap();
        let doc: Value = serde_yaml::from_str(&after).unwrap();
        let modules = &doc["logical_modules"]["static/app"];
        assert_eq!(modules["a"]["source_matches"][0]["exact"], true);
        assert_eq!(modules["b"]["source_matches"][1]["match"], "g(x);");
        assert_eq!(modules["b"]["source_matches"][1]["claim_statement"], true);
        assert!(!after.contains("anonymous_statements"), "{after}");
    }

    #[test]
    fn a_file_without_legacy_lists_is_unchanged() {
        assert_eq!(migrate_text("source_matches: []\n").unwrap(), None);
    }

    #[test]
    fn flow_style_lists_are_refused() {
        assert!(migrate_text("anonymous_statements: [{match: 'f();'}]\n").is_err());
    }
}
