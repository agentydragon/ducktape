use std::fs::File;
use std::io;
use std::path::Path;

fn main() -> io::Result<()> {
    let fixture = std::env::args_os().nth(1).expect("fixture path");
    // A container entry point can be PID 1. Fork while single-threaded to
    // give the sandboxed child a visible parent without relying on newer
    // glibc process-spawn interfaces absent from the supervisor image.
    // SAFETY: this standalone binary has not started any threads or workers.
    let child = unsafe { libc::fork() };
    if child < 0 {
        return Err(io::Error::last_os_error());
    }
    if child == 0 {
        return run_probe(Path::new(&fixture));
    }
    let mut status = 0;
    loop {
        // SAFETY: child is the positive PID returned by fork and status is writable.
        if unsafe { libc::waitpid(child, &mut status, 0) } >= 0 {
            break;
        }
        let err = io::Error::last_os_error();
        if err.kind() != io::ErrorKind::Interrupted {
            return Err(err);
        }
    }
    if !libc::WIFEXITED(status) {
        return Err(io::Error::other(
            "Landlock probe child terminated by a signal",
        ));
    }
    let code = libc::WEXITSTATUS(status);
    if code != 0 {
        std::process::exit(code);
    }
    println!("Landlock preflight denied file access and signaling the parent");
    Ok(())
}

fn run_probe(fixture: &Path) -> io::Result<()> {
    // SAFETY: getppid has no arguments. The parent waits for this process.
    let parent = unsafe { libc::getppid() };
    assert!(parent > 0, "probe child requires a visible parent");
    File::open(fixture)?;
    sandbox::restrict()?;
    if let Err(err) = sandbox::lockdown() {
        if err.kind() == io::ErrorKind::Unsupported {
            // Preserve the distinction between a runner without Landlock and
            // a failure of a security assertion on a supported kernel.
            std::process::exit(77);
        }
        return Err(err);
    }
    assert_eq!(
        File::open(fixture).unwrap_err().raw_os_error(),
        Some(libc::EACCES)
    );
    // SAFETY: SIGCONT is harmless to the running test parent if the probe
    // unexpectedly succeeds. Both arguments are scalar values.
    assert_eq!(unsafe { libc::kill(parent, libc::SIGCONT) }, -1);
    assert_eq!(io::Error::last_os_error().raw_os_error(), Some(libc::EPERM));
    Ok(())
}
