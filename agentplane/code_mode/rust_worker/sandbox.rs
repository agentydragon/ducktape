use std::io;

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
