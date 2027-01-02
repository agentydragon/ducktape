use std::future::{Ready, ready};
use std::io;
use std::os::unix::net::UnixStream as InheritedStream;
use std::task::{Context, Poll};

pub use calls_proto::agentplane::code_mode::LimitReason;
pub use cell_proto::agentplane::code_mode::{
    Audio, GeneratedImage, Image, Output, image::Detail as ImageDetail,
    output::Content as OutputContent,
};
use hyper_util::rt::TokioIo;
use tokio::net::UnixStream;
use tonic::codegen::{Service, http::Uri};
use tonic::transport::{Channel, Endpoint};
use worker_proto::agentplane::code_mode::{
    CommandsRequest, CommandsResponse, WorkerStart, commands_response::Command,
    worker_service_client::WorkerServiceClient,
};

/// The peer is the other end of the inherited socketpair. This connector
/// cannot open a socket or reconnect when the supervisor closes it.
struct InheritedConnector(Option<UnixStream>);

impl Service<Uri> for InheritedConnector {
    type Response = TokioIo<UnixStream>;
    type Error = io::Error;
    type Future = Ready<Result<Self::Response, Self::Error>>;

    fn poll_ready(&mut self, _: &mut Context<'_>) -> Poll<io::Result<()>> {
        Poll::Ready(Ok(()))
    }

    fn call(&mut self, _: Uri) -> Self::Future {
        ready(
            self.0
                .take()
                .map(TokioIo::new)
                .ok_or_else(|| io::Error::new(io::ErrorKind::NotConnected, "worker socket closed")),
        )
    }
}

pub type Client = WorkerServiceClient<Channel>;

pub async fn connect(socket: InheritedStream, max_message_bytes: usize) -> anyhow::Result<Client> {
    socket.set_nonblocking(true)?;
    let socket = UnixStream::from_std(socket)?;
    // The URI supplies HTTP/2 authority only. The connector never resolves it.
    let channel = Endpoint::from_static("http://worker.invalid")
        .connect_with_connector(InheritedConnector(Some(socket)))
        .await?;
    Ok(WorkerServiceClient::new(channel)
        .max_decoding_message_size(max_message_bytes)
        .max_encoding_message_size(max_message_bytes))
}

pub async fn start(
    client: &mut Client,
) -> anyhow::Result<(WorkerStart, tonic::Streaming<CommandsResponse>)> {
    let mut commands = client.commands(CommandsRequest {}).await?.into_inner();
    let Some(Command::Start(start)) = commands.message().await?.and_then(|m| m.command) else {
        anyhow::bail!("supervisor did not send a start command");
    };
    anyhow::ensure!(
        start.heap_bytes > 0 && start.external_bytes > 0,
        "invalid cell memory limits"
    );
    Ok((start, commands))
}

mod callbacks;
pub use callbacks::{Callback, finish, send};
