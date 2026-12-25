#!/bin/bash
# Chrome supplies the invoking extension's origin as argv[1]. Its native host
# manifest restricts this program to the extension packaged by Attendant.
set -eu
exec /usr/bin/socat STDIO "UNIX-CONNECT:${ATTENDANT_KEY_SOCKET}"
