import socket
import sys
from contextlib import ExitStack


def reserve_port(stack: ExitStack) -> int:
    guard = stack.enter_context(socket.socket(socket.AF_INET, socket.SOCK_STREAM))
    host = "0.0.0.0" if sys.platform == "darwin" else "127.0.0.1"
    guard.bind((host, 0))
    guard.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
    return guard.getsockname()[1]
