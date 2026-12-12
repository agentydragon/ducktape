use std::sync::Arc;
use std::time::{Duration, Instant};

use anyhow::Result;
use http::{HeaderMap, HeaderName, StatusCode};
use log::warn;
use prometheus::{GaugeVec, Opts, Registry};

use crate::ia_client::{IaClient, UpstreamResponse};
use crate::limiter::{AcquisitionOutcome, AdaptiveLimiter, LimiterConfig};
use crate::metrics::{
    AcquisitionFailureReason, ArchiveMetrics, LimiterWaitOutcome, UpstreamFetchResult,
};
use crate::store::ArchiveStore;
use crate::types::{
    Endpoint, FillAttemptResult, FillRequest, MetadataRecord, ReplayRecord, StoredMetadata,
    StoredReplay,
};
use crate::util::sha256_hex;
use crate::{DEFAULT_MAX_BODY_BYTES, DEFAULT_MAX_METADATA_BYTES};

pub struct ArchiveService {
    store: Arc<dyn ArchiveStore>,
    client: Arc<dyn IaClient>,
    availability_limiter: Arc<AdaptiveLimiter>,
    cdx_limiter: Arc<AdaptiveLimiter>,
    replay_limiter: Arc<AdaptiveLimiter>,
    metrics: ArchiveMetrics,
    max_body_bytes: usize,
    max_metadata_bytes: usize,
}

impl ArchiveService {
    pub fn new(store: Arc<dyn ArchiveStore>, client: Arc<dyn IaClient>) -> Self {
        Self {
            store,
            client,
            availability_limiter: Arc::new(AdaptiveLimiter::new(LimiterConfig::availability())),
            cdx_limiter: Arc::new(AdaptiveLimiter::new(LimiterConfig::cdx())),
            replay_limiter: Arc::new(AdaptiveLimiter::new(LimiterConfig::replay())),
            metrics: ArchiveMetrics::default(),
            max_body_bytes: DEFAULT_MAX_BODY_BYTES,
            max_metadata_bytes: DEFAULT_MAX_METADATA_BYTES,
        }
    }

    pub fn with_endpoint_limiters(
        mut self,
        availability_limiter: Arc<AdaptiveLimiter>,
        cdx_limiter: Arc<AdaptiveLimiter>,
        replay_limiter: Arc<AdaptiveLimiter>,
    ) -> Self {
        self.availability_limiter = availability_limiter;
        self.cdx_limiter = cdx_limiter;
        self.replay_limiter = replay_limiter;
        self
    }

    pub fn with_max_body_bytes(mut self, max_body_bytes: usize) -> Self {
        self.max_body_bytes = max_body_bytes;
        self
    }

    pub fn with_max_metadata_bytes(mut self, max_metadata_bytes: usize) -> Self {
        self.max_metadata_bytes = max_metadata_bytes;
        self
    }

    pub async fn metrics(&self) -> Result<String> {
        let registry = Registry::new();
        let limit = GaugeVec::new(
            Opts::new(
                "wayback_cache_limiter_limit",
                "Current adaptive concurrency limit.",
            ),
            &["endpoint"],
        )?;
        let in_flight = GaugeVec::new(
            Opts::new(
                "wayback_cache_limiter_in_flight",
                "Current in-flight IA acquisitions.",
            ),
            &["endpoint"],
        )?;
        let limiter_queue_length = GaugeVec::new(
            Opts::new(
                "wayback_cache_limiter_queue_length",
                "Current requests waiting for endpoint limiter capacity or backoff.",
            ),
            &["cache_endpoint"],
        )?;
        let backoff_seconds = GaugeVec::new(
            Opts::new(
                "wayback_cache_limiter_backoff_seconds",
                "Remaining endpoint backoff seconds.",
            ),
            &["endpoint"],
        )?;
        let recent_events = GaugeVec::new(
            Opts::new(
                "wayback_cache_limiter_recent_events",
                "Recent limiter health samples.",
            ),
            &["endpoint"],
        )?;
        let recent_failures = GaugeVec::new(
            Opts::new(
                "wayback_cache_limiter_recent_failures",
                "Recent limiter failure samples.",
            ),
            &["endpoint"],
        )?;
        for endpoint in Endpoint::ALL {
            let snapshot = self.limiter(endpoint).snapshot().await;
            let labels = &[endpoint.as_str()];
            limit
                .with_label_values(labels)
                .set(snapshot.current_limit as f64);
            in_flight
                .with_label_values(labels)
                .set(snapshot.in_flight as f64);
            limiter_queue_length
                .with_label_values(labels)
                .set(snapshot.waiters as f64);
            backoff_seconds
                .with_label_values(labels)
                .set(snapshot.backoff_seconds.unwrap_or(0) as f64);
            recent_events
                .with_label_values(labels)
                .set(snapshot.recent_events as f64);
            recent_failures
                .with_label_values(labels)
                .set(snapshot.recent_failures as f64);
        }
        registry.register(Box::new(limit))?;
        registry.register(Box::new(in_flight))?;
        registry.register(Box::new(limiter_queue_length))?;
        registry.register(Box::new(backoff_seconds))?;
        registry.register(Box::new(recent_events))?;
        registry.register(Box::new(recent_failures))?;
        registry.register(Box::new(self.metrics.acquisition_attempts.clone()))?;
        registry.register(Box::new(self.metrics.acquisition_failures.clone()))?;
        registry.register(Box::new(self.metrics.upstream_fetch_duration.clone()))?;
        registry.register(Box::new(self.metrics.limiter_wait_duration.clone()))?;
        crate::metrics::encode(&registry)
    }

    fn limiter(&self, endpoint: Endpoint) -> &Arc<AdaptiveLimiter> {
        match endpoint {
            Endpoint::Availability => &self.availability_limiter,
            Endpoint::Cdx => &self.cdx_limiter,
            Endpoint::Replay => &self.replay_limiter,
        }
    }

    pub async fn process_fill_request(&self, request: FillRequest) -> FillAttemptResult {
        let endpoint = request.endpoint();
        let limiter = self.limiter(endpoint);
        let wait_started = Instant::now();
        let Some(permit) = limiter.clone().acquire().await else {
            self.metrics.record_limiter_wait_duration(
                endpoint,
                LimiterWaitOutcome::Timeout,
                wait_started.elapsed(),
            );
            let reason = AcquisitionFailureReason::LimiterQueueTimeout;
            warn!(
                "acquisition failed endpoint={} reason={} status=none key={request}",
                endpoint.as_str(),
                reason.as_str()
            );
            self.metrics
                .record_acquisition_failure(endpoint, reason, None);
            return backoff(endpoint, limiter.retry_after().await);
        };
        self.metrics.record_limiter_wait_duration(
            endpoint,
            LimiterWaitOutcome::Acquired,
            wait_started.elapsed(),
        );
        self.metrics.record_acquisition_attempt(endpoint);
        let started = Instant::now();
        let (upstream, limit) = match &request {
            FillRequest::Metadata(metadata) => (
                self.client
                    .fetch_metadata(metadata, self.max_metadata_bytes)
                    .await,
                self.max_metadata_bytes,
            ),
            FillRequest::Replay(key) => (
                self.client.fetch_replay(key, self.max_body_bytes).await,
                self.max_body_bytes,
            ),
        };
        let elapsed = started.elapsed();
        let response = match upstream {
            Ok(response) => response,
            Err(error) => {
                let reason = upstream_error_reason(&error);
                self.metrics.record_upstream_fetch_duration(
                    endpoint,
                    UpstreamFetchResult::from_upstream_failure(reason),
                    None,
                    elapsed,
                );
                warn!(
                    "acquisition failed endpoint={} reason={} status=none key={request} error={error:#}",
                    endpoint.as_str(),
                    reason.as_str()
                );
                self.metrics
                    .record_acquisition_failure(endpoint, reason, None);
                permit.record(AcquisitionOutcome::TransientFailure);
                return backoff(endpoint, None);
            }
        };

        let status = Some(response.status.as_u16());
        // An oversized body is a stable policy result even on a transient HTTP status.
        let too_large = response.body.len() > limit;
        let transient = match &request {
            FillRequest::Metadata(_) => is_transient_metadata_failure(&response),
            FillRequest::Replay(_) => is_transient_replay_failure(&response),
        };
        if !too_large && transient {
            let retry_after = retry_after_duration(&response.headers);
            let reason = if retry_after.is_some() {
                AcquisitionFailureReason::UpstreamRetryAfter
            } else {
                AcquisitionFailureReason::UpstreamTransientStatus
            };
            self.metrics.record_upstream_fetch_duration(
                endpoint,
                UpstreamFetchResult::from_upstream_failure(reason),
                status,
                elapsed,
            );
            warn!(
                "acquisition failed endpoint={} reason={} status={} key={request} retry_after={retry_after:?}",
                endpoint.as_str(),
                reason.as_str(),
                response.status.as_u16()
            );
            self.metrics
                .record_acquisition_failure(endpoint, reason, status);
            permit.record(
                retry_after
                    .map(AcquisitionOutcome::RetryAfter)
                    .unwrap_or(AcquisitionOutcome::TransientFailure),
            );
            return backoff(endpoint, retry_after);
        }

        self.metrics.record_upstream_fetch_duration(
            endpoint,
            if too_large {
                UpstreamFetchResult::BodyTooLarge
            } else {
                UpstreamFetchResult::Stored
            },
            status,
            elapsed,
        );
        permit.record(AcquisitionOutcome::Healthy);
        self.store_fill(request, response, too_large).await
    }

    async fn store_fill(
        &self,
        request: FillRequest,
        response: UpstreamResponse,
        too_large: bool,
    ) -> FillAttemptResult {
        let status = response.status;
        let body_size = response.body.len();
        let write = match request {
            FillRequest::Metadata(metadata) => {
                let key = metadata.key;
                let stored = if too_large {
                    StoredMetadata::BodyTooLarge {
                        key,
                        observed_size: body_size,
                    }
                } else {
                    StoredMetadata::Response(MetadataRecord {
                        key,
                        status,
                        headers: selected_metadata_headers(&response.headers),
                        sha256: sha256_hex(&response.body),
                        body_size,
                        body: response.body,
                    })
                };
                self.store.put_metadata(stored).await
            }
            FillRequest::Replay(key) => {
                let stored = if too_large {
                    StoredReplay::BodyTooLarge {
                        key,
                        observed_size: body_size,
                    }
                } else {
                    StoredReplay::Capture(ReplayRecord {
                        key,
                        status,
                        headers: selected_headers(&response.headers),
                        blob_key: None,
                        sha256: sha256_hex(&response.body),
                        body_size,
                        body: response.body,
                    })
                };
                self.store.put_replay(stored).await
            }
        };
        // Preserve the queue's status policy even for a stored historical error.
        // Replay records never forward the archived site's Retry-After header.
        let retry_status = if write.is_err() {
            StatusCode::BAD_GATEWAY
        } else if !too_large
            && matches!(
                status,
                StatusCode::BAD_GATEWAY
                    | StatusCode::SERVICE_UNAVAILABLE
                    | StatusCode::GATEWAY_TIMEOUT
            )
        {
            status
        } else {
            return FillAttemptResult::Completed;
        };
        FillAttemptResult::RetryAfter {
            status: Some(retry_status.as_u16()),
            retry_after: None,
        }
    }
}

fn backoff(endpoint: Endpoint, delay: Option<Duration>) -> FillAttemptResult {
    let seconds = delay
        .map(crate::util::ceil_seconds)
        .unwrap_or_else(|| endpoint.retry_after_seconds());
    FillAttemptResult::RetryAfter {
        status: Some(StatusCode::SERVICE_UNAVAILABLE.as_u16()),
        retry_after: Some(Duration::from_secs(seconds)),
    }
}

fn selected_headers(headers: &HeaderMap) -> HeaderMap {
    selected_header_names(headers, &["content-type", "location", "memento-datetime"])
}

fn selected_metadata_headers(headers: &HeaderMap) -> HeaderMap {
    selected_header_names(headers, &["content-type", "retry-after"])
}

fn selected_header_names(headers: &HeaderMap, names: &[&'static str]) -> HeaderMap {
    let mut selected = HeaderMap::new();
    for name in names {
        if let Some(value) = headers.get(*name) {
            selected.insert(HeaderName::from_static(name), value.clone());
        }
    }
    selected
}

fn is_transient_replay_failure(response: &UpstreamResponse) -> bool {
    (response.status.is_client_error() || response.status.is_server_error())
        && response.headers.get("memento-datetime").is_none()
}

fn is_transient_metadata_failure(response: &UpstreamResponse) -> bool {
    response.status == StatusCode::TOO_MANY_REQUESTS || response.status.is_server_error()
}

fn upstream_error_reason(error: &anyhow::Error) -> AcquisitionFailureReason {
    if error.chain().any(|cause| {
        cause
            .downcast_ref::<reqwest::Error>()
            .is_some_and(reqwest::Error::is_timeout)
    }) {
        AcquisitionFailureReason::UpstreamFetchTimeout
    } else {
        AcquisitionFailureReason::UpstreamFetchError
    }
}

fn retry_after_duration(headers: &HeaderMap) -> Option<Duration> {
    headers
        .get("retry-after")
        .and_then(|value| value.to_str().ok())
        .and_then(|value| value.parse::<u64>().ok())
        .map(Duration::from_secs)
}
