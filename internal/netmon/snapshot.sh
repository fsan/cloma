# cloma network snapshot.
#
# Executed as root inside a sandbox by `sbx exec -u root <name> sh -c '<this>'`.
# It is read-only: it inspects sockets and processes, and never changes the
# sandbox. Output markers are parsed by internal/netmon.
#
# Preferred source is `ss` (iproute2), which gives socket state, owning
# process, inode and byte counters in one pass. When ss is missing or fails,
# fall back to /proc/net plus a /proc/<pid>/fd scan for the inode→process map.
# The default route is emitted too so traffic to the host gateway can be
# labelled host.docker.internal.

ss_ok=0
if command -v ss >/dev/null 2>&1; then
    if out=$(ss -H -tunapei 2>/dev/null); then
        printf '#SOURCE ss\n%s\n' "$out"
        ss_ok=1
    elif out=$(ss -H -tunap 2>/dev/null); then
        printf '#SOURCE ss\n%s\n' "$out"
        ss_ok=1
    fi
fi

if [ "$ss_ok" -ne 1 ]; then
    printf '#SOURCE proc\n'
    for f in tcp tcp6 udp udp6; do
        if [ -r "/proc/net/$f" ]; then
            printf '#PROC %s\n' "$f"
            cat "/proc/net/$f" 2>/dev/null
        fi
    done

    printf '#PROCS\n'
    for d in /proc/[0-9]*; do
        [ -d "$d" ] || continue
        pid=${d#/proc/}
        comm=
        [ -r "$d/comm" ] && IFS= read -r comm <"$d/comm"
        for fd in "$d"/fd/*; do
            link=$(readlink "$fd" 2>/dev/null) || continue
            case "$link" in
                "socket:["*"]")
                    inode=${link#socket:[}
                    inode=${inode%]}
                    printf '%s\t%s\t%s\n' "$inode" "$pid" "$comm"
                    ;;
            esac
        done
    done
fi

printf '#ROUTE\n'
if command -v ip >/dev/null 2>&1; then
    gw=$(ip route show default 2>/dev/null | head -n 1)
    [ -n "$gw" ] && printf '#GATEWAY %s\n' "$gw"
fi
cat /proc/net/route 2>/dev/null
