use std::io;
use std::os::fd::{AsRawFd, FromRawFd, OwnedFd};

/// Install on the initial thread before spawning any Tokio or V8 threads.
/// Both the filter and no_new_privs are inherited by those threads.
pub fn restrict() -> io::Result<()> {
    const LOAD_WORD: u16 = (libc::BPF_LD | libc::BPF_W | libc::BPF_ABS) as u16;
    const JUMP_EQUAL: u16 = (libc::BPF_JMP | libc::BPF_JEQ | libc::BPF_K) as u16;
    const JUMP_BITS_SET: u16 = (libc::BPF_JMP | libc::BPF_JSET | libc::BPF_K) as u16;
    const RETURN: u16 = (libc::BPF_RET | libc::BPF_K) as u16;
    const AUDIT_ARCH_X86_64: u32 = 0xc000_003e;
    const X32_SYSCALL_BIT: u32 = 0x4000_0000;
    const DENIED: u32 = libc::SECCOMP_RET_ERRNO | libc::EPERM as u32;

    fn instruction(code: u16, k: u32, jt: u8, jf: u8) -> libc::sock_filter {
        libc::sock_filter { code, jt, jf, k }
    }

    let mut filter = vec![
        // seccomp_data.arch, then seccomp_data.nr.
        instruction(LOAD_WORD, 4, 0, 0),
        instruction(JUMP_EQUAL, AUDIT_ARCH_X86_64, 1, 0),
        instruction(RETURN, libc::SECCOMP_RET_KILL_PROCESS, 0, 0),
        instruction(LOAD_WORD, 0, 0, 0),
        instruction(JUMP_BITS_SET, X32_SYSCALL_BIT, 0, 1),
        instruction(RETURN, DENIED, 0, 0),
    ];
    // No new sockets of any family. I/O on the inherited descriptor can use
    // sendmsg/recvmsg, but the worker must not obtain one through io_uring.
    for syscall in [
        libc::SYS_socket,
        libc::SYS_socketpair,
        libc::SYS_execve,
        libc::SYS_execveat,
        libc::SYS_ptrace,
        libc::SYS_pidfd_getfd,
        libc::SYS_process_vm_readv,
        libc::SYS_process_vm_writev,
        libc::SYS_io_uring_setup,
        libc::SYS_io_uring_enter,
        libc::SYS_io_uring_register,
    ] {
        filter.extend([
            instruction(JUMP_EQUAL, syscall as u32, 0, 1),
            instruction(RETURN, DENIED, 0, 0),
        ]);
    }
    filter.push(instruction(RETURN, libc::SECCOMP_RET_ALLOW, 0, 0));
    let program = libc::sock_fprog {
        len: filter.len().try_into().expect("fixed filter fits u16"),
        filter: filter.as_mut_ptr(),
    };
    // SAFETY: prctl consumes the fixed BPF program synchronously. The filter
    // buffer outlives the syscall and all four varargs are supplied.
    if unsafe { libc::prctl(libc::PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0) } != 0
        || unsafe {
            libc::prctl(
                libc::PR_SET_SECCOMP,
                libc::SECCOMP_MODE_FILTER,
                std::ptr::from_ref(&program),
                0,
                0,
            )
        } != 0
    {
        return Err(io::Error::last_os_error());
    }
    // Keep the filter storage alive through both calls.
    drop(filter);
    Ok(())
}

/// Deny filesystem access and signals to any process outside this worker's
/// Landlock domain. Call after trusted V8 initialization, before any thread
/// starts. A kernel without ABI 6 cannot run a worker.
pub fn lockdown() -> io::Result<()> {
    const QUERY_ABI: u32 = 1;
    const REQUIRED_ABI: libc::c_long = 6;
    // Linux Landlock ABI 6 includes all filesystem bits through IOCTL_DEV.
    const FILESYSTEM_RIGHTS: u64 = (1 << 16) - 1;
    const SCOPE_SIGNAL: u64 = 1 << 1;

    #[repr(C)]
    struct Rules {
        handled_access_fs: u64,
        handled_access_net: u64,
        scoped: u64,
    }

    // SAFETY: the version query accepts a null attribute address and size 0.
    let abi = unsafe {
        libc::syscall(
            libc::SYS_landlock_create_ruleset,
            std::ptr::null::<Rules>(),
            0usize,
            QUERY_ABI,
        )
    };
    if abi < 0 {
        return Err(io::Error::last_os_error());
    }
    if abi < REQUIRED_ABI {
        return Err(io::Error::new(
            io::ErrorKind::Unsupported,
            "Code Mode requires Landlock ABI 6",
        ));
    }
    let rules = Rules {
        handled_access_fs: FILESYSTEM_RIGHTS,
        handled_access_net: 0,
        scoped: SCOPE_SIGNAL,
    };
    // SAFETY: Rules has the C layout and initialized fields of the ABI 6
    // landlock_ruleset_attr structure. The kernel copies the given size.
    let fd = unsafe {
        libc::syscall(
            libc::SYS_landlock_create_ruleset,
            std::ptr::from_ref(&rules),
            std::mem::size_of::<Rules>(),
            0u32,
        )
    };
    if fd < 0 {
        return Err(io::Error::last_os_error());
    }
    // SAFETY: create_ruleset returned a fresh owned descriptor.
    let fd = unsafe { OwnedFd::from_raw_fd(fd as libc::c_int) };
    // An empty ruleset grants none of the handled filesystem rights.
    // SAFETY: restrict_self accepts an open ruleset fd and reserved flags 0.
    if unsafe { libc::syscall(libc::SYS_landlock_restrict_self, fd.as_raw_fd(), 0u32) } != 0 {
        return Err(io::Error::last_os_error());
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    use std::io::{Read, Write};
    use std::os::unix::net::UnixStream;

    #[test]
    fn inherited_stream_works_after_socket_creation_is_denied() {
        let (mut sender, mut receiver) = UnixStream::pair().unwrap();
        super::restrict().unwrap();

        for family in [libc::AF_UNIX, libc::AF_INET, libc::AF_INET6] {
            // SAFETY: socket() takes plain integer arguments.
            let fd = unsafe { libc::socket(family, libc::SOCK_STREAM, 0) };
            assert_eq!(fd, -1, "created a socket in family {family}");
            assert_eq!(
                std::io::Error::last_os_error().raw_os_error(),
                Some(libc::EPERM)
            );
        }
        let mut fds = [-1; 2];
        // SAFETY: the kernel can write two integers into fds.
        assert_eq!(
            unsafe { libc::socketpair(libc::AF_UNIX, libc::SOCK_STREAM, 0, fds.as_mut_ptr()) },
            -1
        );
        assert_eq!(
            std::io::Error::last_os_error().raw_os_error(),
            Some(libc::EPERM)
        );

        sender.write_all(b"fixture").unwrap();
        let mut received = [0; 7];
        receiver.read_exact(&mut received).unwrap();
        assert_eq!(&received, b"fixture");
    }
}
