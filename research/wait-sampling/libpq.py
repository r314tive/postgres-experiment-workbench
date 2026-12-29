"""Small, synchronous libpq client with a separate send/receive for one UPDATE."""

import ctypes as c
import os
from pathlib import Path
import subprocess
import sys


def load():
    # Match the installation selected for the disposable server. On Debian
    # only the versioned shared object is present without libpq-dev.
    bindir = Path(os.environ["PGWORKBENCH_NATIVE_BINDIR"])
    config = bindir / "pg_config"
    try:
        directory = Path(subprocess.check_output(
            [str(config) if config.is_file() else "pg_config", "--libdir"], text=True
        ).strip())
    except FileNotFoundError:
        # A distribution may install the server and client runtime without pg_config.
        return c.CDLL("libpq.5.dylib" if sys.platform == "darwin" else "libpq.so.5")
    files = ("libpq.5.dylib", "libpq.dylib") if sys.platform == "darwin" else ("libpq.so.5", "libpq.so")
    for name in files:
        if (directory / name).is_file():
            return c.CDLL(str(directory / name))
    raise RuntimeError(f"No libpq in {directory}. Check pg_config --libdir.")


def bind(library, name, result, *args):
    function = getattr(library, "PQ" + name)
    function.restype, function.argtypes = result, args
    return function


class Client:
    def __init__(self, library, role, cluster):
        ptr, integer, string = c.c_void_p, c.c_int, c.c_char_p
        connect = bind(library, "connectdb", ptr, string)
        status = bind(library, "status", integer, ptr)
        self._query = bind(library, "exec", ptr, ptr, string)
        self._send = bind(library, "sendQuery", integer, ptr, string)
        self._read = bind(library, "getResult", ptr, ptr)
        self._status = bind(library, "resultStatus", integer, ptr)
        self._error = bind(library, "errorMessage", string, ptr)
        self._clear = bind(library, "clear", None, ptr)
        self._rows = bind(library, "ntuples", integer, ptr)
        self._fields = bind(library, "nfields", integer, ptr)
        self._value = bind(library, "getvalue", string, ptr, integer, integer)
        self._count = bind(library, "cmdTuples", string, ptr)
        self._finish = bind(library, "finish", None, ptr)
        self.conn = connect(f"connect_timeout=5 application_name=sample_{role}".encode())
        if not self.conn:
            raise RuntimeError("libpq could not allocate a connection")
        try:
            if status(self.conn) != 0:
                raise RuntimeError(self.error())
            self.pid = bind(library, "backendPID", integer, ptr)(self.conn)
            if Path(self.scalar("SHOW data_directory")).resolve() != cluster:
                raise RuntimeError("Unexpected data directory. Refusing to modify this cluster.")
            self.sql("SET statement_timeout='45s'; SET synchronous_commit=off; "
                     "SET jit=off; SET deadlock_timeout='2s'")
        except BaseException:
            self.close()
            raise

    def close(self):
        self._finish(self.conn)

    def error(self):
        return self._error(self.conn).decode(errors="replace").strip()

    def send(self, command):
        if self._send(self.conn, command) != 1:
            raise RuntimeError(self.error())

    def receive(self, *, update=False):
        self._result(self._read(self.conn), update)
        extra = self._read(self.conn)
        if extra:
            self._clear(extra)
            raise RuntimeError("Unexpected extra SQL result")

    def sql(self, command, *, update=False):
        return self._result(self._query(self.conn, command.encode()), update)

    def scalar(self, command):
        (value,), = self.sql(command)
        return value

    def _result(self, result, update):
        if not result:
            raise RuntimeError(self.error() or "Missing SQL result")
        try:
            if self._status(result) not in (1, 2):  # PGRES_COMMAND_OK, PGRES_TUPLES_OK
                raise RuntimeError(self.error())
            if update and self._count(result) != b"1":
                raise RuntimeError("Expected one affected row")
            # The only nullable fields here are observations, where '' means absent.
            return [[self._value(result, row, col).decode()
                     for col in range(self._fields(result))]
                    for row in range(self._rows(result))]
        finally:
            self._clear(result)
