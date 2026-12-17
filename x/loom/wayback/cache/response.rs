use bytes::Bytes;
use http::{HeaderMap, HeaderValue, StatusCode, header};

use crate::RETRY_AFTER_SECONDS;
use crate::types::{StoredMetadata, StoredReplay};

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct ArchiveResponse {
    pub status: StatusCode,
    pub headers: HeaderMap,
    pub body: Bytes,
}

impl ArchiveResponse {
    pub(crate) fn text(status: StatusCode, text: impl Into<String>) -> Self {
        let mut headers = HeaderMap::new();
        headers.insert(
            header::CONTENT_TYPE,
            HeaderValue::from_static("text/plain; charset=utf-8"),
        );
        Self {
            status,
            headers,
            body: Bytes::from(text.into()),
        }
    }

    pub(crate) fn fill_timeout() -> Self {
        let mut response = Self::text(
            StatusCode::SERVICE_UNAVAILABLE,
            "archive acquisition is backing off\n",
        );
        response
            .headers
            .insert(header::RETRY_AFTER, HeaderValue::from(RETRY_AFTER_SECONDS));
        response
    }
}

pub(crate) fn stored_replay_response(replay: StoredReplay) -> ArchiveResponse {
    match replay {
        StoredReplay::Capture(record) => ArchiveResponse {
            status: record.status,
            headers: record.headers,
            body: record.body,
        },
        StoredReplay::BodyTooLarge { observed_size, .. } => ArchiveResponse::text(
            StatusCode::PAYLOAD_TOO_LARGE,
            format!("archived replay body is too large: {observed_size} bytes\n"),
        ),
    }
}

pub(crate) fn stored_metadata_response(metadata: StoredMetadata) -> ArchiveResponse {
    match metadata {
        StoredMetadata::Response(record) => ArchiveResponse {
            status: record.status,
            headers: record.headers,
            body: record.body,
        },
        StoredMetadata::BodyTooLarge { observed_size, .. } => ArchiveResponse::text(
            StatusCode::PAYLOAD_TOO_LARGE,
            format!("archived metadata response is too large: {observed_size} bytes\n"),
        ),
    }
}
