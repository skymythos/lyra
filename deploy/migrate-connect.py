import ctypes
import os
from pathlib import Path
import subprocess
import sys
import time


class ConnectionOption(ctypes.Structure):
    _fields_ = [
        ("keyword", ctypes.c_char_p),
        ("envvar", ctypes.c_char_p),
        ("compiled", ctypes.c_char_p),
        ("val", ctypes.c_char_p),
        ("label", ctypes.c_char_p),
        ("dispchar", ctypes.c_char_p),
        ("dispsize", ctypes.c_int),
    ]


def wait_for_database(env):
    deadline = time.monotonic() + 30
    for attempt in range(6):
        if attempt:
            time.sleep(1)
        remaining = deadline - time.monotonic()
        if remaining <= 0:
            break
        try:
            probe = subprocess.run(
                ["pg_isready", "-q", "-t", "2"], env=env, stdin=subprocess.DEVNULL, timeout=remaining
            )
        except subprocess.TimeoutExpired:
            sys.exit("PostgreSQL readiness probe timed out before migration")
        except OSError:
            sys.exit("Cannot run the PostgreSQL readiness probe")
        if probe.returncode == 0:
            return
        if probe.returncode not in (1, 2):
            sys.exit("Invalid PostgreSQL readiness probe configuration")
    sys.exit("PostgreSQL is not ready for migration")


def main():
    library = ctypes.CDLL("libpq.so.5")
    library.PQconninfoParse.argtypes = [ctypes.c_char_p, ctypes.c_void_p]
    library.PQconninfoParse.restype = ctypes.POINTER(ConnectionOption)
    library.PQconninfoFree.argtypes = [ctypes.POINTER(ConnectionOption)]
    dsn = Path("/run/secrets/lyra/postgres-dsn").read_bytes().strip()
    if not dsn or b"\0" in dsn:
        raise ValueError()
    options = library.PQconninfoParse(dsn, None)
    if not options:
        raise ValueError()
    env = {key: value for key, value in os.environb.items() if not key.startswith(b"PG")}
    try:
        for option in options:
            if not option.keyword:
                break
            if option.val is not None:
                if not option.envvar:
                    raise ValueError()
                env[option.envvar] = option.val
    finally:
        library.PQconninfoFree(options)
    wait_for_database(env)
    os.execvpe("psql", ["psql", "-X", "--set=ON_ERROR_STOP=1"], env)


if __name__ == "__main__":
    try:
        main()
    except (OSError, ValueError):
        sys.exit("Cannot load the PostgreSQL migration connection file")
