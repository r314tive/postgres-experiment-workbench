# Workbench review studies

[Findings and limits](FINDINGS.md) · [Recalculate the CF7411 comparison](cf7411/README.md)

These December 2026 studies asked what a reviewer gains over a prepared psql and Git workflow. The comparison included SQL, ordered results, binary fingerprints and explicit acceptance rules. Participants in timed trials were model sessions on macOS. No human usability or upstream acceptance was measured.

| Study | Design | What counted |
|---|---|---|
| Archived observations, 6b22bc2 | Five cases selected in two rounds. Compare saved evidence with the CLI and available early AutoReviewer summaries. | A new checkable conclusion beyond the raw evidence. Unsupported formats scored separately. |
| Handoff, 6b22bc2 | Two synthetic reproductions, four independent sessions reading prepared packets. | Correct decisions, elapsed time and questions. |
| Integrity | Three paired rounds per condition. Reviewers received clean and altered packets without advance warning. | Missed changes and false alarms relative to the issued packet. A faithfully recorded SQL failure counts as clean. |
| CF7411 reading, experimental ff3b45f | Three pairs of sessions. Each classified 24 keys and examined SQL and build changes in separate controls. | Per-key errors, incorrect attribution, time to first answer and requests for facts. |
| CF7411 full cycle, experimental ff3b45f | One author and one fresh reviewer per method. Authors wrote SQL independently from the same specification. Reviewers saw the packet and method, then used their own runners on fresh clusters. | Time to first attempted run, remaining work, retries, questions and agreement with archived observations. |

The experimental revision identifies a local build. Its source and PostgreSQL binaries are outside this dataset. The offline replay uses only the files here.
