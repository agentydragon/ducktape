use std::collections::HashMap;
use std::os::fd::{FromRawFd, RawFd};
use std::os::unix::net::UnixStream;
use std::sync::mpsc as thread_channel;
use std::time::Duration;

use clap::Parser;
use runtime::{FromIsolate, Input, MemoryLimit, Request, ToIsolate};
use tokio::sync::{mpsc, oneshot, watch};
use tokio::task::{AbortHandle, JoinSet};
use transport::{Callback, LimitReason};

#[derive(Parser)]
struct Args {
    #[arg(long)]
    socket_fd: RawFd,
    #[arg(long)]
    supervisor_pid: libc::pid_t,
    #[arg(long)]
    max_message_bytes: usize,
    #[arg(long)]
    max_pending: usize,
    #[arg(long)]
    max_timers: usize,
}

fn main() -> anyhow::Result<()> {
    let args = Args::parse();
    anyhow::ensure!(args.socket_fd >= 3, "worker needs an inherited socket");
    anyhow::ensure!(
        args.max_message_bytes > 0 && args.max_pending > 0 && args.max_timers > 0,
        "worker limits are required"
    );
    // The current-thread reactor creates its private signal wakeup pair at
    // construction, before any operation is spawned or any JavaScript is read.
    let runtime = tokio::runtime::Builder::new_current_thread()
        .enable_io()
        .enable_time()
        .build()?;
    if let Err(err) = sandbox::restrict() {
        eprintln!("Code Mode worker seccomp setup failed: {err}");
        std::process::exit(70);
    }
    // SAFETY: getppid returns only the kernel's parent PID. Check it after
    // exec to close the race before the launcher installed the death signal.
    anyhow::ensure!(
        unsafe { libc::getppid() } == args.supervisor_pid,
        "supervisor exited during worker launch"
    );
    runtime::initialize();
    // Landlock confines the caller and threads created afterward. Refuse
    // startup if the reactor or V8 has started an unconfined thread.
    let threads = std::fs::read_dir("/proc/self/task")?.collect::<std::io::Result<Vec<_>>>()?;
    anyhow::ensure!(
        threads.len() == 1,
        "worker must enter Landlock before starting threads"
    );
    if let Err(err) = sandbox::lockdown() {
        eprintln!("Code Mode worker Landlock setup failed: {err}");
        std::process::exit(71);
    }
    // SAFETY: the launcher inherits this descriptor exclusively for the worker.
    let socket = unsafe { UnixStream::from_raw_fd(args.socket_fd) };
    runtime.block_on(run(
        socket,
        args.max_message_bytes,
        args.max_pending,
        args.max_timers,
    ))
}

async fn run(
    socket: UnixStream,
    max_message_bytes: usize,
    max_pending: usize,
    max_timers: usize,
) -> anyhow::Result<()> {
    let mut client = transport::connect(socket, max_message_bytes).await?;
    let (start, mut commands) = transport::start(&mut client).await?;

    let (to_v8, inbound) = thread_channel::channel();
    let (outbound, mut from_v8) = mpsc::unbounded_channel();
    let (mark_started, started) = oneshot::channel();
    let input = Input {
        source: start.source,
        session_id: start.session_id,
        tools_json: start.tools_json,
        heap_bytes: start.heap_bytes.try_into()?,
        external_bytes: start.external_bytes.try_into()?,
        max_pending,
        max_timers,
    };
    let mut isolate =
        tokio::task::spawn_blocking(move || runtime::run(input, mark_started, outbound, inbound));
    let terminator = started.await?;

    let mut tasks = JoinSet::new();
    let mut scheduled = HashMap::<u64, AbortHandle>::new();
    let mut ordered_output: Option<watch::Receiver<bool>> = None;
    let outcome = loop {
        tokio::select! {
            result = &mut isolate => break result?,
            command = commands.message() => {
                tasks.abort_all();
                let _ = to_v8.send(ToIsolate::Stop);
                terminator.terminate_execution();
                let _ = isolate.await;
                // The supervisor decides the outcome of a stopped cell.
                command?;
                return Ok(());
            }
            Some(work) = from_v8.recv() => match work {
                FromIsolate::Abandon(id) => {
                    if let Some(task) = scheduled.remove(&id) {
                        task.abort();
                    }
                }
                FromIsolate::Request { id, request } => {
                    let client = client.clone();
                    let mut prior_output = ordered_output.clone();
                    let next_output = if matches!(&request, Request::Callback(Callback::Output(_) | Callback::Yield)) {
                        let (finished, pending) = watch::channel(false);
                        ordered_output = Some(pending);
                        Some(finished)
                    } else {
                        None
                    };
                    let task = tasks.spawn(async move {
                        let result = match request {
                            Request::Timer(millis) => {
                                tokio::time::sleep(Duration::from_millis(millis)).await;
                                Ok(None)
                            }
                            Request::Callback(callback) => {
                                if let Some(prior) = &mut prior_output {
                                    let _ = prior.wait_for(|done| *done).await;
                                }
                                transport::send(client, callback).await.map_err(|err| err.to_string())
                            }
                        };
                        if let Some(finished) = next_output {
                            finished.send_replace(true);
                        }
                        (id, result)
                    });
                    scheduled.insert(id, task);
                }
            },
            Some(reply) = tasks.join_next() => {
                if let Ok((id, answer)) = reply {
                    scheduled.remove(&id);
                    let _ = to_v8.send(ToIsolate::Result {id, answer});
                }
            }
        }
    };
    tasks.shutdown().await;
    let reason = if outcome.as_ref().is_err_and(|err| err.is::<MemoryLimit>()) {
        LimitReason::Memory
    } else {
        LimitReason::Unspecified
    };
    transport::finish(client, outcome.map_err(|err| err.to_string()), reason).await
}
