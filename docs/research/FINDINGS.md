# What did Workbench add?

In the CF7411 trial Workbench packaged the SQL, observed inputs, settings and server identity together and classified changes by key. Both independent reviewers reached the same answer without asking the author anything. The standard report saved writing a classifier. It did not save time overall in this trial.

## Full cycle on macOS arm64

| Measured work | Workbench | psql + Git |
|---|---:|---:|
| Author before first attempt | 31.55 s | 22.77 s |
| Remaining author work | 80.76 s | 14.24 s |
| Reviewer before first attempt | 21.56 s | 16.08 s |
| Remaining reviewer work | 41.71 s | 19.39 s |
| Sum of role durations | 175.59 s | 72.48 s |
| Shell command blocks, author + reviewer | 16 + 11 | 4 + 5 |
| Final reviewer classification errors | 0/24 | 0/24 |

Times run from the first file marker to the written answer. Totals use rounded role durations. They include model latency and debugging, excluding installation, question design and copying between roles. A shell block can contain many operations.

The Workbench author needed four attempts. A semicolon in a scalar check and an UPDATE bundled with DDL each blocked a run. Next, the author expected five digits for seconds and serialized inputs with an unsupported delimiter. All 24 keys were ambiguous. Correcting the expectation and supplying keyed inputs resolved that ambiguity. The reviewer also checked the earlier drafts. The psql author succeeded on the first attempt. Both reviewers succeeded on their first run. One pair cannot estimate the cost of reusing a mature template.

## Counterexamples and limits

* **Reading alone.** In three paired CF7411 readings each method scored 72/72 key classifications and 18/18 SQL or build distinctions. Median times from dispatch were 32.97 s and 30.40 s respectively. No questions were needed. Separate earlier readings of two SQL objections also tied on decisions.
* **Trust.** With an independent digest list, each method caught 9/9 changes. Without it, each caught 15/18, including masking a bad result with a good one. All three misses replaced both the packet and its reference. Neither method raised a false alarm on nine clean controls per condition. An internally consistent packet cannot establish what was originally sent.
* **Plan reading.** In CF4351, CF7310 and CF7755 the node locator added no new engineering conclusion beyond the saved JSON and Git comparison. In CF7755 equal plan trees coexisted with different execution times. CF4952 and CF5826 used unsupported log formats. Early AutoReviewer summaries provided historical context where available. There was no matched AutoReviewer rerun or timing comparison.

[Study design](INDEX.md) · [CF7411 evidence and replay](cf7411/README.md)
