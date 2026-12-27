// Publish a staged sibling directory in one operation. Never emulate exclusive
// rename with a separate existence check, even on an unsupported filesystem.
#include <lean/lean.h>

#if defined(__linux__) && !defined(__ANDROID__)
// leanc's Linux sysroot omits fcntl.h and sys/syscall.h. Use the Linux
// UAPI numbers for the two 64-bit Lean targets and libc's syscall entry.
extern long syscall(long, ...);
extern int *__errno_location(void);
#if defined(__x86_64__) && defined(__LP64__)
#define DEBUNDLE_RENAMEAT2 316
#elif defined(__aarch64__) && defined(__LP64__)
#define DEBUNDLE_RENAMEAT2 276
#endif
#elif defined(_WIN32)
#include <windows.h>
#else
#include <errno.h>
#include <stdio.h>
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
#if defined(DEBUNDLE_RENAMEAT2)
    const long cwd = -100; // AT_FDCWD
    const long no_replace = 1; // RENAME_NOREPLACE
    return syscall(DEBUNDLE_RENAMEAT2, cwd, stage, cwd, out, no_replace) == 0 ? 0 : *__errno_location();
#elif defined(__linux__)
    return 95; // EOPNOTSUPP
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
