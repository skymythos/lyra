import ctypes
import os
from pathlib import Path
import sys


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
    os.execvpe("psql", ["psql", "-X", "--set=ON_ERROR_STOP=1"], env)


if __name__ == "__main__":
    try:
        main()
    except (OSError, ValueError):
        sys.exit("Cannot load the PostgreSQL migration connection file")
