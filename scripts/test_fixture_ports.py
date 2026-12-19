import errno
import socket
import unittest
from contextlib import ExitStack
from unittest.mock import patch

from test_usage_settlement_e2e import reserve_port


class FixturePortsTest(unittest.TestCase):
    def test_guards_remain_bound_until_listeners_take_over(self):
        with ExitStack() as servers:
            with ExitStack() as guards:
                ports = [reserve_port(guards) for _ in range(5)]
                self.assertEqual(len(set(ports)), len(ports))
                for port in ports:
                    address = ("127.0.0.1", port)
                    with socket.socket() as contender:
                        with self.assertRaises(OSError) as error:
                            contender.bind(address)
                        self.assertEqual(error.exception.errno, errno.EADDRINUSE)
                    listener = servers.enter_context(socket.socket())
                    listener.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
                    listener.bind(address)
                    listener.listen()
            for port in ports:
                with socket.socket() as contender:
                    with self.assertRaises(OSError) as error:
                        contender.bind(("127.0.0.1", port))
                    self.assertEqual(error.exception.errno, errno.EADDRINUSE)

    def test_aborted_startup_releases_guard(self):
        guard = socket.socket()
        with patch("fixture_ports.socket.socket", return_value=guard), ExitStack() as stack:
            self.assertGreater(reserve_port(stack), 0)
        self.assertEqual(guard.fileno(), -1)
