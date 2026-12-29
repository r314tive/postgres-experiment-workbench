# CF7411 round-trip probe

Does a timestamp survive formatting and parsing with the same mask? The fixture crosses six masks, January 1 and 3 of 2024, and seconds 0 and 1. Each of the 24 keys records the timestamp, mask and exact rendered string before the update. The two PostgreSQL 20devel binaries are identified by their SHA-256 digests in the JSON files.

From the repository root, offline with Python 3.8 or later:

```sh
python3 -IB docs/research/cf7411/check.py
```

The check compares the ordered psql CSV files with observations extracted from the two Workbench handoffs. It checks row counts and recorded condition digests. Both independent reruns agreed with their authors. Only one copy of matching observations is included. This checks consistency, not authenticity.

| v2 → v3 | IDs |
|---|---|
| ok → 22008 | 13 |
| 22008 → ok | 2, 10 |
| 22008 → 22008 | 6, 14 |
| 22007 → 22007 | 21, 22 |
| ok → ok | remaining 17 |

The net count falls from six failures to five while key 13 starts failing. Keys 9 and 13 have the same rendered text, including four spaces before the hyphen. Their masks differ in quoting. The difference appears during parsing. The data cannot isolate a particular source change or establish that every mask must round-trip.

[probe.sql](probe.sql) is the original psql-side synthetic probe. For a fresh observation, run it with psql -X and ON_ERROR_STOP=1 against a disposable local database in a new empty working directory per build. It creates session-local objects and writes inputs.csv and results.csv in the working directory. Compare inputs before outcomes. The archived results apply only to the recorded builds. The offline check requires no server.
