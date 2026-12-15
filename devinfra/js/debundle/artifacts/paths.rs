//! Canonical module-path and JS-list parsing helpers shared by artifact
//! loading, import resolution, report generation, and script output.

use std::collections::HashSet;
use std::path::{Path, PathBuf};

use anyhow::{Context, Result, bail};
use relative_path::RelativePath;

/// Whether a source starts with a path prefix recognized by the artifact resolver.
pub fn is_path_specifier(source: &str) -> bool {
    source.starts_with('.') || source.starts_with('/')
}

fn explicit_relative_specifier(path: String) -> String {
    if path.is_empty() {
        ".".to_string()
    } else if matches!(path.as_str(), "." | "..")
        || path.starts_with("./")
        || path.starts_with("../")
    {
        path
    } else {
        format!("./{path}")
    }
}

pub fn relative_module_specifier(from_dir: &str, to_path: &str) -> String {
    explicit_relative_specifier(relative_module_path(from_dir, to_path))
}

pub fn relative_module_path(from_dir: &str, to_path: &str) -> String {
    let relative = RelativePath::new(from_dir)
        .relative(RelativePath::new(to_path))
        .to_string();
    if relative.is_empty() {
        ".".to_string()
    } else {
        relative
    }
}

/// Normalize a module specifier that may have been built by string
/// concatenation (e.g. `"../" + "./foo.js"` → `".././foo.js"`). Collapses
/// `./` segments and resolves interior `..` traversals, returning a
/// canonical spelling like `"../foo.js"`. Unlike [`normalize_module_path`]
/// this preserves leading `..` components — they are legal in a relative
/// import specifier.
pub fn normalize_relative_module_specifier(value: &str) -> String {
    explicit_relative_specifier(RelativePath::new(value).normalize().to_string())
}

pub fn chunk_id_for_js_path(js_path: &str) -> Result<String> {
    let normalized = normalize_asset_path(js_path)?;
    Ok(normalized
        .strip_suffix(".js")
        .context("expected normalized .js path")?
        .to_string())
}

fn normalize_asset_path(path: &str) -> Result<String> {
    let normalized = normalize_module_path(&path.replace('\\', "/"))?;
    if !normalized.ends_with(".js") {
        bail!("Expected a .js path in JS list: {path}");
    }
    Ok(normalized)
}

#[derive(Debug, Clone, Eq, PartialEq)]
pub struct JsListEntry {
    /// Path of the file to load; also determines the stable chunk ID.
    pub path: String,
    /// Original path used by imports inside the extracted source.
    pub source_path: String,
}

pub fn parse_js_list(text: &str) -> Result<Vec<JsListEntry>> {
    let mut out = Vec::new();
    let mut seen_paths = HashSet::new();
    let mut seen_source_paths = HashSet::new();
    for line in text.lines() {
        let trimmed = line.trim();
        if trimmed.is_empty() || trimmed.starts_with('#') {
            continue;
        }
        let (path, source_path) = match trimmed.split_once('\t') {
            Some((path, source_path)) if !source_path.contains('\t') => (path, source_path),
            Some(_) => bail!("JS list entry must have at most two tab-separated paths"),
            None => (trimmed, trimmed),
        };
        let path = normalize_asset_path(path)?;
        let source_path = normalize_asset_path(source_path)?;
        if !seen_paths.insert(path.clone()) {
            bail!("JS list contains duplicate paths: {path}");
        }
        if !seen_source_paths.insert(source_path.clone()) {
            bail!("JS list contains duplicate source paths: {source_path}");
        }
        out.push(JsListEntry { path, source_path });
    }
    Ok(out)
}

pub fn normalize_module_path(value: &str) -> Result<String> {
    if value.is_empty() || value.starts_with('/') {
        bail!("Expected a non-empty relative path");
    }
    let normalized = RelativePath::new(value).normalize();
    if normalized.as_str().is_empty() || normalized.components().any(|part| part.as_str() == "..") {
        bail!("Invalid relative path: {value}");
    }
    Ok(normalized.to_string())
}

pub fn path_from_module_path(path: &str) -> PathBuf {
    RelativePath::new(path).to_path("")
}

pub fn module_path_from_path(path: &Path) -> String {
    path.to_string_lossy().replace('\\', "/")
}

/// Render `target` as a path string for inclusion in a manifest serialized at
/// `manifest_path`. If `target` is under `manifest_path`'s parent, the result
/// is relative to that parent (so the manifest tree is portable). Otherwise
/// `target` is returned verbatim. The two paths must share an anchor —
/// either both absolute or both relative to the same cwd; mixing the two
/// produces a degenerate "no common prefix" result and `target` falls
/// through unchanged.
pub fn manifest_relative_path(manifest_path: &Path, target: &Path) -> String {
    let Some(manifest_dir) = manifest_path.parent() else {
        return module_path_from_path(target);
    };
    if let Ok(rel) = target.strip_prefix(manifest_dir) {
        if rel.as_os_str().is_empty() {
            return ".".to_string();
        }
        return module_path_from_path(rel);
    }
    module_path_from_path(target)
}

pub fn join_module_path(parts: &[&str]) -> String {
    parts
        .iter()
        .fold(relative_path::RelativePathBuf::new(), |base, part| {
            base.join_normalized(RelativePath::new(part))
        })
        .to_string()
}

pub fn module_path_dirname(path: &str) -> String {
    let path = path.replace('\\', "/");
    let normalized = RelativePath::new(&path).normalize();
    normalized
        .parent()
        .map(RelativePath::as_str)
        .unwrap_or("")
        .to_string()
}

/// Output-tree-rooted path of an emitted file: `<chunk_dir>/<file_path>`, where
/// the chunk dir is the chunk's source path with the `.js` suffix dropped.
/// Imports resolve against this same coordinate system (see
/// [`resolve_specifier`]).
pub fn emitted_file_abs_path(chunk_source_path: &str, file_path: &str) -> String {
    let chunk_dir = chunk_source_path
        .strip_suffix(".js")
        .unwrap_or(chunk_source_path);
    join_module_path(&[chunk_dir, file_path])
}

/// Resolve a relative module specifier against the importing file's absolute
/// path, normalizing `.` / `..` so the result is directly comparable to a
/// target file's [`emitted_file_abs_path`].
pub fn resolve_specifier(specifier: &str, importer_abs: &str) -> String {
    let dir = module_path_dirname(importer_abs);
    join_module_path(&[dir.as_str(), specifier])
}

/// First segment of a module path; for an app-relative output file, its chunk id.
pub fn module_path_first_segment(path: &str) -> Option<&str> {
    RelativePath::new(path).iter().next()
}

/// The directory containing `path` and each of its ancestors, root (`""`) first.
pub fn module_path_directory_ancestors(path: &str) -> Vec<String> {
    let dir = module_path_dirname(path);
    let mut ancestors: Vec<String> =
        std::iter::successors(Some(RelativePath::new(&dir)), |dir| dir.parent())
            .map(|dir| dir.as_str().to_string())
            .collect();
    ancestors.reverse();
    ancestors
}

/// Whether `path` is `directory` or lies under it, comparing whole segments.
pub fn module_path_is_within(path: &str, directory: &str) -> bool {
    RelativePath::new(path).starts_with(directory)
}

/// The first segment of `path` below `directory`, and whether further segments
/// follow it (i.e. the child is a directory).
pub fn module_path_child_of<'a>(directory: &str, path: &'a str) -> Option<(&'a str, bool)> {
    let mut rest = RelativePath::new(path).strip_prefix(directory).ok()?.iter();
    let child = rest.next()?;
    Some((child, rest.next().is_some()))
}

pub fn resolve_chunk_source_path_reference(
    source: &str,
    caller_source_path: &str,
) -> Option<String> {
    let imported_path = if source.starts_with('/') {
        normalize_module_path(source.trim_start_matches('/')).ok()?
    } else {
        normalize_module_path(&join_module_path(&[
            module_path_dirname(caller_source_path).as_str(),
            source,
        ]))
        .ok()?
    };
    imported_path.ends_with(".js").then_some(imported_path)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn directory_ancestors_start_at_root() {
        for (path, expected) in [
            ("entry.js", vec![""]),
            ("chunk/entry.js", vec!["", "chunk"]),
            (
                "chunk/a/b/file.js",
                vec!["", "chunk", "chunk/a", "chunk/a/b"],
            ),
        ] {
            assert_eq!(module_path_directory_ancestors(path), expected, "{path:?}");
        }
    }

    #[test]
    fn within_compares_whole_segments() {
        assert!(module_path_is_within("chunk/a/file.js", ""));
        assert!(module_path_is_within("chunk/a", "chunk/a"));
        assert!(module_path_is_within("chunk/a/file.js", "chunk/a"));
        assert!(!module_path_is_within("chunk/ab/file.js", "chunk/a"));
    }

    #[test]
    fn child_of_reports_first_segment_below_directory() {
        assert_eq!(
            module_path_child_of("", "chunk/a.js"),
            Some(("chunk", true))
        );
        assert_eq!(
            module_path_child_of("chunk", "chunk/a.js"),
            Some(("a.js", false))
        );
        assert_eq!(
            module_path_child_of("chunk", "chunk/sub/a.js"),
            Some(("sub", true))
        );
        assert_eq!(module_path_child_of("chunk", "chunkier/a.js"), None);
    }

    #[test]
    fn first_segment_is_chunk_id() {
        assert_eq!(module_path_first_segment("chunk/a/b.js"), Some("chunk"));
        assert_eq!(module_path_first_segment("b.js"), Some("b.js"));
    }
    #[test]
    fn module_path_dirname_cases() {
        for (path, expected) in [
            ("static\\app\\entry.js", "static/app"),
            ("static/./app/entry.js", "static/app"),
            ("entry.js", ""),
        ] {
            assert_eq!(module_path_dirname(path), expected, "{path:?}");
        }
    }

    #[test]
    fn parse_js_list_rejects_duplicates() {
        let err = parse_js_list("a.js\na.js\n").expect_err("expected duplicate rejection");
        assert!(err.to_string().contains("duplicate"));
    }

    #[test]
    fn parse_js_list_ignores_comments_and_blank_lines() {
        let parsed = parse_js_list("\n# comment\nfoo.js\nbar.js\n").expect("parse list");
        assert_eq!(
            parsed,
            vec![
                JsListEntry {
                    path: "foo.js".into(),
                    source_path: "foo.js".into(),
                },
                JsListEntry {
                    path: "bar.js".into(),
                    source_path: "bar.js".into(),
                },
            ]
        );
    }

    #[test]
    fn parse_js_list_preserves_aliased_source_path() {
        let parsed = parse_js_list("provider.js\t$bunfs/root/chunk.js\n").expect("parse alias");
        assert_eq!(
            parsed,
            vec![JsListEntry {
                path: "provider.js".into(),
                source_path: "$bunfs/root/chunk.js".into(),
            }]
        );
        let err = parse_js_list("provider.js\toriginal.js\noriginal.js\n")
            .expect_err("source path must have one canonical chunk");
        assert!(err.to_string().contains("duplicate source paths"));
    }
}
