"""Two writers and a sampler. Only run through this study's isolated native pack."""

from contextlib import ExitStack
import hashlib
import json
import os
from pathlib import Path
import random
import sys
import threading
from time import monotonic_ns as now, sleep

sys.path.insert(0, str(Path(__file__).resolve().parent))
import libpq

MS = 1_000_000
PERIOD = 20 * MS
UPDATE = "UPDATE locks.accounts SET balance=balance+1 WHERE id=1"
SELECT = "SELECT wait_event_type, wait_event FROM pg_catalog.pg_stat_activity WHERE pid=%d"
JOIN = """
    SELECT a.wait_event_type, a.wait_event, l.transactionid::text
    FROM pg_catalog.pg_stat_activity a
    LEFT JOIN pg_catalog.pg_locks l
      ON l.pid=a.pid AND NOT l.granted AND l.locktype='transactionid'
    WHERE a.pid=%d
"""


def until(deadline):
    remaining = deadline - now()
    if remaining > 0:
        sleep(remaining / 1e9)


def begin(client, target=0):
    client.scalar(f"SELECT locks.wl_begin({target})")


def finish(client):
    header, data = client.scalar("SELECT locks.wl_end()").split("\n", 1)
    count, seq = map(int, header.split(","))
    rows = [list(map(int, row.split(","))) for row in data.splitlines()]
    if len(rows) != count:
        raise RuntimeError("Incomplete trace")
    return seq, rows


class Sampler(threading.Thread):
    def __init__(self, client, first, count):
        super().__init__()
        self.client, self.first, self.count = client, first, count
        self.done = threading.Event()
        self.rows = []
        self.failure = None

    def run(self):
        try:
            for slot in range(self.count):
                due = self.first + slot * PERIOD
                until(due)
                if self.done.is_set():
                    break
                before = now()
                if before >= due + PERIOD:
                    continue  # preserve the hole rather than polling in a burst
                (kind, event, *xid), = self.client.sql("EXECUTE observe")
                if kind == "Lock" and event != "transactionid":
                    raise RuntimeError(f"Unexpected lock event {event}")
                self.rows.append((slot, before, now(), kind == "Lock", *xid))
        except BaseException as exc:
            self.failure = exc

    def collect(self, stop=False):
        if stop:
            self.done.set()
        self.join()
        if self.failure:
            raise self.failure
        return self.rows


def pulse(holder, writer, start, end, same_row, stock):
    until(start - 1_400_000)
    statement = "EXECUTE bump" if same_row else UPDATE.replace("id=1", "id=2")
    if stock:
        xid = holder.scalar("BEGIN; " + statement + "; SELECT pg_current_xact_id()::text")
    else:
        holder.sql("BEGIN; " + statement, update=True)
        xid = None
    until(start)
    writer.send(b"EXECUTE bump")
    until(end)
    holder.sql("COMMIT")
    writer.receive(update=True)
    return xid


def trial(clients, name, schedule, phase, slots, stock):
    holder, writer, observer = clients
    if not stock:
        begin(writer)
        begin(observer, writer.pid)
    origin = now() + 45 * MS
    # Slot 0 and slot N+1 bracket the N scheduled reads.
    sampler = Sampler(observer, origin + phase - PERIOD, slots + 2)
    sampler.start()
    try:
        xids = [pulse(holder, writer, origin + at, origin + at + width,
                      name != "free", stock) for at, width in schedule]
    except BaseException:
        sampler.collect(stop=True)
        raise
    samples = sampler.collect()
    record = dict(case=name, attempts=len(schedule), slots=slots, phase=phase)
    if stock:
        # In a disposable cluster the xid8 values fit in pg_locks' 32-bit xid.
        record["holders"] = xids
        record["samples"] = [[i, a-origin, b-origin, hit, xid] for i, a, b, hit, xid in samples]
        return record

    total, events = finish(writer)
    count, marks = finish(observer)
    if count != len(marks) or count != len(samples):
        raise RuntimeError("Expected one server-side mark per stats read")
    reads = []
    for index, (sample, mark) in enumerate(zip(samples, marks), 1):
        slot, before, after, hit = sample
        seq, code, lo, hi, _, _ = mark
        if seq != index or not before <= lo <= hi <= after or (code >> 24 == 3) != hit:
            raise RuntimeError("SQL answer and marked stats read disagree")
        reads.append([slot, lo-origin, hi-origin, code])
    record.update(requests=total, samples=reads,
                  waits=[[k, code, lo-origin, s-origin, e-origin, hi-origin]
                         for k, code, lo, s, e, hi in events])
    return record


def grid(clients, stock, phase_ms):
    rng = random.Random(67424 if stock else 67417)
    pulses = [(i * PERIOD + 3 * MS, 14 * MS) for i in range(17)]
    fast = [(i * 10 * MS + 7 * MS, 6 * MS) for i in range(33)]
    cases = {"long": [(0, 340 * MS)], "pulse17": pulses, "pulse33": fast, "free": pulses}
    for _ in range(5 if stock else 10):
        order = list(cases)
        rng.shuffle(order)
        for name in order:
            yield trial(clients, name, cases[name], phase_ms * MS, 17, stock)


def random_gaps(clients, seed):
    rng = random.Random(seed)
    for _ in range(12):
        widths = [350_000, MS, 2*MS, 4*MS, 8*MS, 12*MS, 16*MS, 20*MS, 25*MS, 40*MS] * 10
        rng.shuffle(widths)
        start, schedule = 0, []
        for width in widths:
            schedule.append((start, width))
            start += width + rng.randint(2_800_000, 22_800_000)
        yield trial(clients, "gaps", schedule, rng.randrange(PERIOD), 1 + start // PERIOD, False)


def overhead(clients, blocks, seed):
    """Fixed work. Extract and format both traces outside the timed interval."""
    a, b, observer = clients
    a.sql(f"""CREATE PROCEDURE locks.turns(n int) LANGUAGE plpgsql AS $$
        BEGIN
        FOR j IN 1..n LOOP
            {UPDATE};
            COMMIT;
        END LOOP;
        END $$""")
    rng = random.Random(seed)
    for block in range(blocks + 1):
        modes = ["sample", "marked", "both", "all"]
        if block:
            rng.shuffle(modes)
        n = 12000 if block else 1800
        elapsed = {}
        for index, mode in enumerate(modes):
            record_writer = mode in ("both", "all")
            record_read = mode in ("marked", "all")
            if record_writer:
                begin(b)
            if record_read:
                begin(observer, b.pid)
            order = (a, b) if (block or index) % 2 == 0 else (b, a)
            sql = f"CALL locks.turns({n})".encode()
            sampler = Sampler(observer, now() + 10 * MS, 5000)
            sampler.start()
            try:
                start = now()
                for client in order:
                    client.send(sql)
                for client in order:
                    client.receive()
                elapsed[mode] = now() - start
            finally:
                samples = sampler.collect(stop=True)
            if record_read and finish(observer)[0] != len(samples):
                raise RuntimeError("Missing observer marks")
            if record_writer and not finish(b)[0]:
                raise RuntimeError("Writer never waited in the contention control")
        yield dict(case="cost", block=block, elapsed=elapsed, attempts=4*n)


def run(clients, mode, phase_ms):
    a, b, observer = clients
    print("SERVER_VERSION", a.scalar("SHOW server_version"), "period_ns", PERIOD)
    a.sql("ALTER TABLE locks.accounts SET (autovacuum_enabled=false, fillfactor=75); "
          "CREATE TABLE locks.receipt(updates bigint)")
    stock = mode == "stock"
    if not stock:
        a.sql("""CREATE FUNCTION locks.wl_begin(integer) RETURNS integer
                 AS '$libdir/waitlab','wl_begin' LANGUAGE C STRICT VOLATILE PARALLEL UNSAFE;
                 CREATE FUNCTION locks.wl_end() RETURNS text
                 AS '$libdir/waitlab','wl_end' LANGUAGE C VOLATILE PARALLEL UNSAFE""")
    observer.sql("PREPARE observe AS " + (JOIN if stock else SELECT) % b.pid)
    for _ in range(3):
        observer.sql("EXECUTE observe")
    for client in (a, b):
        client.sql("PREPARE bump AS " + UPDATE)
        client.sql("EXECUTE bump", update=True)

    def balance():
        return int(a.scalar("SELECT sum(balance)::bigint FROM locks.accounts"))

    before = balance()
    series = {
        "stock": lambda: grid(clients, True, phase_ms),
        "aligned": lambda: grid(clients, False, phase_ms),
        "gaps-a": lambda: random_gaps(clients, 67418),
        "gaps-b": lambda: random_gaps(clients, 67423),
        "cost-a": lambda: overhead(clients, 16, 67425),
        "cost-b": lambda: overhead(clients, 48, 67428),
    }
    digest = hashlib.sha256()
    updates = 0
    with open("observations.jsonl", "xb") as file:
        for i, row in enumerate(series[mode](), 1):
            updates += 2 * row["attempts"]
            line = (json.dumps(dict(run=mode, trial=i, **row), separators=(",", ":")) + "\n").encode()
            file.write(line)
            digest.update(line)
    if balance() - before != updates:
        raise RuntimeError("Unexpected final balance")
    a.sql(f"INSERT INTO locks.receipt VALUES ({updates})")
    print("OBSERVATIONS_SHA256", digest.hexdigest(), "trials", i, "updates", updates)


if __name__ == "__main__":
    pack = Path(__file__).resolve().parents[2]
    if (os.environ.get("PGHOST") != "127.0.0.1" or os.environ.get("PGWORKBENCH_RUNTIME") != "native"
            or Path.cwd().resolve() != pack or Path(os.environ["REPO_DIR"]).resolve() != pack):
        sys.exit("Run this workload through the study's isolated Workbench runner.")
    library = libpq.load()
    with ExitStack() as stack:
        connections = []
        for role in ("holder", "writer", "observer"):
            connection = libpq.Client(library, role, pack / ".tmp/native/single/data")
            stack.callback(connection.close)
            connections.append(connection)
        run(connections, sys.argv[1], int(sys.argv[2]))
