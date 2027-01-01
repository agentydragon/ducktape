use std::fs::File;
use std::io;
use std::path::Path;
use std::process::Command;

fn main() -> io::Result<()> {
    let mut args = std::env::args_os().skip(1);
    let fixture = args.next().expect("fixture path");
    if args.next().is_some_and(|arg| arg == "--probe-child") {
        return run_probe(Path::new(&fixture));
    }
    // PID 1 has no visible parent; give the restricted probe one.
    let status = Command::new(std::env::current_exe()?)
        .arg(fixture)
        .arg("--probe-child")
        .status()?;
    if !status.success() {
        std::process::exit(status.code().unwrap_or(1));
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
