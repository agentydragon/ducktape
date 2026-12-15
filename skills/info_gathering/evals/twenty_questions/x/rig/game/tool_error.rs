//! Error type shared by all game tools.

use std::fmt;

#[derive(Debug)]
pub(crate) struct ToolCallError(pub(crate) String);

impl fmt::Display for ToolCallError {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        write!(f, "tool call error: {}", self.0)
    }
}

impl std::error::Error for ToolCallError {}
