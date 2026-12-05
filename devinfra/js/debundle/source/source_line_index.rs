use swc_common::sync::Lrc;
use swc_common::{BytePos, SourceFile, SourceMap};

#[derive(Clone, Debug)]
pub struct SourceLineIndex {
    files: Vec<Lrc<SourceFile>>,
}

impl SourceLineIndex {
    pub fn for_source_map(cm: &SourceMap) -> Self {
        Self {
            files: cm.files().to_vec(),
        }
    }

    pub fn line_for_span(&self, span: swc_common::Span) -> Option<usize> {
        if span.is_dummy() {
            return None;
        }
        self.line_for_pos(span.lo())
    }

    pub fn line_range_and_start_column_for_span(
        &self,
        span: swc_common::Span,
    ) -> Option<(usize, usize, usize)> {
        if span.is_dummy() {
            return None;
        }
        let (start_line, start_column) = self.line_and_column_for_pos(span.lo())?;
        let end_line = self.line_for_pos(span.hi())?;
        Some((start_line, end_line, start_column))
    }

    pub fn line_and_column_for_pos(&self, pos: BytePos) -> Option<(usize, usize)> {
        if pos == BytePos(0) {
            return None;
        }
        let (line, start) = self.locate_line(pos)?;
        let line_start = start?;
        Some((line, (pos.0 - line_start.0 + 1) as usize))
    }

    fn line_for_pos(&self, pos: BytePos) -> Option<usize> {
        if pos.is_dummy() {
            return None;
        }
        Some(self.locate_line(pos)?.0)
    }

    fn locate_line(&self, pos: BytePos) -> Option<(usize, Option<BytePos>)> {
        let index = self.files.partition_point(|file| file.start_pos <= pos);
        let file = self.files.get(index.checked_sub(1)?)?;
        let starts = &file.analyze().lines;
        let line = starts.partition_point(|&start| start <= pos);
        Some((line, line.checked_sub(1).map(|i| starts[i])))
    }
}
