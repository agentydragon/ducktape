use std::fs::File;
use std::io;

fn main() -> io::Result<()> {
    let fixture = std::env::args_os().nth(1).expect("fixture path");
    File::open(&fixture)?;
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
    assert_eq!(unsafe { libc::kill(libc::getppid(), libc::SIGCONT) }, -1);
    assert_eq!(io::Error::last_os_error().raw_os_error(), Some(libc::EPERM));
    Ok(())
}
