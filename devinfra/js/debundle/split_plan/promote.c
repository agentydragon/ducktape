// Publish a staged sibling directory in one operation. Never emulate exclusive
// rename with a separate existence check, even on an unsupported filesystem.
#if defined(__linux__)
#ifndef _GNU_SOURCE
#define _GNU_SOURCE
#endif
#include <fcntl.h>
#include <sys/syscall.h>
#include <unistd.h>
#elif defined(_WIN32)
#include <windows.h>
#endif

#include <errno.h>
#include <stdio.h>
#include <lean/lean.h>

#if defined(__linux__) && !defined(RENAME_NOREPLACE)
// Linux UAPI value, also for libc headers predating the renameat2 wrapper.
#define RENAME_NOREPLACE 1
#endif

#if defined(_WIN32)
static DWORD promote(const char *stage, const char *out) {
    wchar_t from[32768], to[32768];
    if (!MultiByteToWideChar(CP_UTF8, MB_ERR_INVALID_CHARS, stage, -1, from, 32768) ||
        !MultiByteToWideChar(CP_UTF8, MB_ERR_INVALID_CHARS, out, -1, to, 32768))
        return GetLastError();
    return MoveFileW(from, to) ? ERROR_SUCCESS : GetLastError();
}
#else
static int promote(const char *stage, const char *out) {
#if defined(__linux__) && defined(SYS_renameat2)
    // Some libc versions lack the wrapper even when the kernel supports it.
    return syscall(SYS_renameat2, AT_FDCWD, stage, AT_FDCWD, out, RENAME_NOREPLACE) == 0 ? 0 : errno;
#elif defined(__APPLE__) && defined(RENAME_EXCL)
    return renamex_np(stage, out, RENAME_EXCL) == 0 ? 0 : errno;
#else
    return ENOTSUP;
#endif
}
#endif

lean_obj_res debundle_promote_exclusive(b_lean_obj_arg stage, b_lean_obj_arg out) {
    uint32_t error = promote(lean_string_cstr(stage), lean_string_cstr(out));
    return lean_io_result_mk_ok(lean_box_uint32(error));
}
