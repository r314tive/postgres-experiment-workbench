package warmup

import (
	"fmt"
	"html/template"
	"io"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/r314tive/postgres-experiment-workbench/internal/hostseries"
)

type probeRow struct {
	Probe, Height                        int
	TPS, Bounds, Mean, Slope, CV, Streak string
	State, Reason                        string
}

type warmupReport struct {
	Status, Summary, Measurement, Rule, Server string
	Rows                                       []probeRow
	Dataset                                    *Dataset
	HostRows                                   []hostRow
	Bookends                                   []hostBookendRow
	RecoveryText                               string
}

type hostRow struct {
	Phase, Duration, Coverage, Gap, ReadTime, Load, Pageouts, Swapouts string
	Samples                                                            int
}

type hostBookendRow struct {
	When, Load, Pageouts, Swapouts string
}

const datasetNote = "Writes and DDL are cumulative since initialization. Dataset scans can warm caches before the probes and the measurement."
const hostNote = "Host-wide observations, not a pass/fail gate. The peak is the highest sampled 1-minute load average, not CPU utilization or load attributable to pgbench. Pageouts and swapouts are differences between sampled counters, in pages, not bytes. The separate recovery window does not establish that the host was idle or had returned to baseline."
const bookendNote = "Snapshot page counters are cumulative; they are not the phase deltas above."
const method = "Each probe starts a new pgbench process for one nominal second. Probe numbers do not include startup time or gaps. TPS excludes initial connection time."
const workload = "Select-only, simple protocol, scale 1, one client and one thread, no pre-run vacuum."
const interpretation = "Local diagnostic only. Stability applies to these probes, not to performance on other runs."
const legend = "Slope is the signed linear trend per nominal second as a percentage of mean TPS. CV is the population standard deviation as a percentage of the same mean."

func tpsLabel(v float64) string {
	if v < 100 {
		return strconv.FormatFloat(v, 'g', 4, 64)
	}
	return strconv.FormatFloat(v, 'f', 0, 64)
}

// PercentLabel avoids rounding a rejected observation into apparent equality.
func PercentLabel(v, limit float64) string {
	label := strconv.FormatFloat(v, 'g', 3, 64)
	if rounded, _ := strconv.ParseFloat(label, 64); (math.Abs(rounded) > limit) != (math.Abs(v) > limit) {
		label = strconv.FormatFloat(v, 'g', -1, 64)
	}
	return label + "%"
}

func prepareReport(p Policy, r Result) (warmupReport, error) {
	out := warmupReport{Status: r.Decision.Status, Server: r.ServerVersion}
	if err := p.Validate(); err != nil {
		return out, err
	}
	if len(r.TPS) < p.MinSeconds || len(r.Decision.Windows) != len(r.TPS)-p.MinSeconds+1 {
		return out, fmt.Errorf("warmup report requires one window per eligible probe")
	}
	if (out.Status != Stable && out.Status != Inconclusive) || (out.Status == Stable) != (r.MeasuredTPS != nil) {
		return out, fmt.Errorf("warmup report requires a terminal decision and a measurement only for stable runs")
	}
	out.Rule = fmt.Sprintf("Starting at probe %d, check the last %d probes each time. Require %d consecutive windows with absolute slope ≤ %g%%/s and CV ≤ %g%%.", p.MinSeconds, p.Window, p.Consecutive, p.MaxSlopePct, p.MaxCVPct)
	var peak float64
	for _, v := range r.TPS {
		peak = max(peak, v)
	}
	longest := 0
	for i, v := range r.TPS {
		end := i + 1
		row := probeRow{
			Probe: end, Height: int(math.Round(v / peak * 100)), TPS: tpsLabel(v),
			Bounds: "—", Mean: "—", Slope: "—", CV: "—", Streak: "—",
			State: "early", Reason: "Before first check",
		}
		if end >= p.MinSeconds {
			window := r.Decision.Windows[end-p.MinSeconds]
			row.Bounds = fmt.Sprintf("%d–%d", window.EndSecond-p.Window+1, window.EndSecond)
			row.Mean = tpsLabel(window.MeanTPS)
			row.Slope = PercentLabel(window.SlopePct, p.MaxSlopePct) + "/s"
			row.CV = PercentLabel(window.CVPct, p.MaxCVPct)
			row.Streak = strconv.Itoa(window.Streak)
			longest = max(longest, window.Streak)
			row.State, row.Reason = "pass", "Within limits"
			if !window.Stable {
				var reasons []string
				if math.Abs(window.SlopePct) > p.MaxSlopePct {
					reasons = append(reasons, fmt.Sprintf("Absolute slope above %g%%/s", p.MaxSlopePct))
				}
				if window.CVPct > p.MaxCVPct {
					reasons = append(reasons, fmt.Sprintf("CV above %g%%", p.MaxCVPct))
				}
				row.State, row.Reason = "miss", strings.Join(reasons, "; ")
			}
		}
		out.Rows = append(out.Rows, row)
	}
	if r.MeasuredTPS != nil {
		out.Summary = fmt.Sprintf("%d consecutive windows met both limits. Warmup stopped at probe %d of %d.", longest, len(r.TPS), p.MaxSeconds)
		out.Measurement = tpsLabel(*r.MeasuredTPS) + " TPS in a separate 2-second run after warmup."
	} else {
		out.Summary = fmt.Sprintf("Used all %d probes. Longest streak: %d of %d required windows.", len(r.TPS), longest, p.Consecutive)
		out.Measurement = "No measurement was run."
	}
	return out, nil
}

func (c Checkpoint) PhaseLabel() string {
	switch c.Phase {
	case beforeWarmup:
		return "Before warmup"
	case afterWarmup:
		return "After warmup"
	case afterMeasurement:
		return "After measurement"
	default:
		return "Unknown"
	}
}

func (c Checkpoint) GuardLabel() string {
	if c.GuardOK {
		return "OK"
	}
	return "Failed"
}

func hostStatus(status string) string {
	switch status {
	case hostseries.Complete:
		return "Complete"
	case hostseries.Incomplete:
		return "Incomplete"
	case hostseries.CounterReset:
		return "Counter reset"
	default:
		return "Unavailable"
	}
}

func hostCounter(s hostseries.CounterSummary) string {
	if s.Status != hostseries.Complete {
		return hostStatus(s.Status)
	}
	return hostPages(s.Delta)
}

func hostPages(v *uint64) string {
	if v == nil {
		return "Unavailable"
	}
	return strconv.FormatUint(*v, 10)
}

func hostLoad(v *float64) string {
	if v == nil {
		return "Unavailable"
	}
	return strconv.FormatFloat(*v, 'g', -1, 64)
}

func appendHostRow(rows []hostRow, name string, p hostseries.PhaseSummary) []hostRow {
	row := hostRow{
		Phase: name, Duration: time.Duration(p.DurationNS).String(),
		Samples: p.Samples, Coverage: hostStatus(p.Coverage), Gap: time.Duration(p.MaxGapNS).String(),
		ReadTime: time.Duration(p.MaxSampleNS).String(),
		Load:     hostStatus(p.Load1.Status), Pageouts: hostCounter(p.Pageouts), Swapouts: hostCounter(p.Swapouts),
	}
	if p.Load1.Status == hostseries.Complete {
		row.Load = hostLoad(p.Load1.Max)
	}
	return append(rows, row)
}

func hostSamplingNote() string {
	return fmt.Sprintf("Sampling interval: %s. The gap bound includes read duration and phase edges. Coverage is incomplete if that bound exceeds %s, a read takes longer than one interval, or fewer than two samples were taken.", hostseries.Interval, hostseries.MaxGap)
}

func hostBookend(when string, s hostseries.Sample) hostBookendRow {
	r := s.Reading
	return hostBookendRow{when, hostLoad(r.Load1), hostPages(r.Pageouts), hostPages(r.Swapouts)}
}

// Load verifies the journal. Keep the report fail-closed if a caller mixes
// a failed observation or an incomplete dataset with a throughput result.
func (o Observation) report() (warmupReport, error) {
	d := o.Dataset
	h := o.Host
	if (o.HostBookends == nil) != (h == nil) {
		return warmupReport{}, fmt.Errorf("host series requires both bookends")
	}
	if h != nil && (d == nil || o.Status == Failed || (o.Status == Stable) != (h.Measure != nil)) {
		return warmupReport{}, fmt.Errorf("host series disagrees with warmup outcome")
	}
	if o.Status == Failed && o.Result == nil && d != nil {
		view := warmupReport{Status: Failed, Measurement: "No verified TPS.", Dataset: d}
		switch d.Status {
		case "changed":
			view.Summary = "The dataset failed the integrity checks."
		case "incomplete":
			view.Summary = "The diagnostic ended before all checks completed."
		default:
			return warmupReport{}, fmt.Errorf("invalid dataset status for failed warmup")
		}
		return view, nil
	}
	if o.Result == nil || o.Status != o.Result.Decision.Status {
		return warmupReport{}, fmt.Errorf("warmup status and result disagree")
	}
	if d != nil {
		want := 2
		if o.Status == Stable {
			want = 3
		}
		if d.Status != "unchanged" || len(d.Changes) != 0 || len(d.Checkpoints) != want {
			return warmupReport{}, fmt.Errorf("warmup result requires a complete, unchanged dataset")
		}
		for _, c := range d.Checkpoints {
			if !c.GuardOK || c.Writes != 0 || c.DDL != 0 || c.Digest != d.Checkpoints[0].Digest {
				return warmupReport{}, fmt.Errorf("warmup result conflicts with dataset checkpoints")
			}
		}
	}
	view, err := prepareReport(o.Policy, *o.Result)
	view.Dataset = d
	if h != nil {
		view.HostRows = appendHostRow(nil, "Warmup", h.Warmup)
		if h.Measure != nil {
			view.HostRows = appendHostRow(view.HostRows, "Measurement", *h.Measure)
		}
		view.HostRows = appendHostRow(view.HostRows, "Recovery", h.Recovery)
		switch hostseries.RecoveryMemory(h.Recovery) {
		case "activity_observed":
			view.RecoveryText = "Recovery: pageouts or swapouts increased between sampled readings."
		case "no_increase_observed":
			view.RecoveryText = "Recovery: no increase in pageouts or swapouts between sampled readings."
		default:
			view.RecoveryText = "Recovery: insufficient comparable page or swap counter readings."
		}
		view.Bookends = []hostBookendRow{
			hostBookend("Before warmup", o.HostBookends.Before),
			hostBookend("After recovery", o.HostBookends.After),
		}
	}
	return view, err
}

func RenderMarkdown(w io.Writer, p Policy, r Result) error {
	return Observation{Policy: p, Status: r.Decision.Status, Result: &r}.RenderMarkdown(w)
}

func (d Dataset) writeMarkdown(b *strings.Builder) {
	fmt.Fprintf(b, "### Dataset · %s\n\n", d.Status)
	for _, change := range d.Changes {
		fmt.Fprintf(b, "- **%s**\n", change)
	}
	if len(d.Changes) > 0 {
		fmt.Fprintln(b)
	}
	if len(d.Checkpoints) == 0 {
		fmt.Fprintln(b, "No checkpoint was recorded.")
	} else {
		fmt.Fprintln(b, "| Phase | Accounts | Branches | Tellers | History | Writes | DDL | Guard | Snapshot digest |")
		fmt.Fprintln(b, "| --- | ---: | ---: | ---: | ---: | ---: | ---: | --- | --- |")
		for _, c := range d.Checkpoints {
			s := c.Snapshot
			fmt.Fprintf(b, "| %s | %d | %d | %d | %d | %d | %d | %s | `%s` |\n", c.PhaseLabel(), s.Accounts, s.Branches, s.Tellers, s.History, c.Writes, c.DDL, c.GuardLabel(), c.Digest)
		}
	}
	fmt.Fprintf(b, "\n%s\n\n", datasetNote)
}

func (o Observation) RenderMarkdown(w io.Writer) error {
	view, err := o.report()
	if err != nil {
		return err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "## Warmup diagnostic · %s\n\n%s\n\n**Measurement:** %s\n\n", view.Status, view.Summary, view.Measurement)
	if view.Dataset != nil {
		view.Dataset.writeMarkdown(&b)
		if len(view.Rows) == 0 {
			_, err = io.WriteString(w, b.String())
			return err
		}
		if len(view.HostRows) != 0 {
			fmt.Fprintln(&b, "### macOS host observations")
			fmt.Fprintln(&b)
			fmt.Fprintln(&b, "| Phase | Duration | Samples | Coverage | Gap upper bound | Longest read | Peak 1-minute load | Pageouts (pages) | Swapouts (pages) |")
			fmt.Fprintln(&b, "| --- | ---: | ---: | --- | ---: | ---: | ---: | ---: | ---: |")
			for _, row := range view.HostRows {
				fmt.Fprintf(&b, "| %s | %s | %d | %s | %s | %s | %s | %s | %s |\n", row.Phase, row.Duration, row.Samples, row.Coverage, row.Gap, row.ReadTime, row.Load, row.Pageouts, row.Swapouts)
			}
			fmt.Fprintf(&b, "\n%s\n\n%s\n\n%s\n\n", hostSamplingNote(), hostNote, view.RecoveryText)
			fmt.Fprintln(&b, "#### Host snapshots")
			fmt.Fprintln(&b)
			fmt.Fprintln(&b, "| When | 1-minute load | Total pageouts (pages) | Total swapouts (pages) |")
			fmt.Fprintln(&b, "| --- | ---: | ---: | ---: |")
			for _, row := range view.Bookends {
				fmt.Fprintf(&b, "| %s | %s | %s | %s |\n", row.When, row.Load, row.Pageouts, row.Swapouts)
			}
			fmt.Fprintf(&b, "\n%s\n\n", bookendNote)
		}
		fmt.Fprint(&b, "### One-second probes\n\n")
	}
	fmt.Fprintf(&b, "%s\n\n", interpretation)
	// Keep the server label on one line and inside its Markdown code span.
	quoted := strconv.Quote(view.Server)
	server := strings.ReplaceAll(quoted[1:len(quoted)-1], "`", "\\x60")
	fmt.Fprintf(&b, "PostgreSQL `%s` · %s\n\n%s\n\n%s\n\n", server, workload, method, view.Rule)
	fmt.Fprintln(&b, "| Probe | TPS | Window | Mean TPS | Slope | CV | Streak | Check |")
	fmt.Fprintln(&b, "| ---: | ---: | ---: | ---: | ---: | ---: | ---: | --- |")
	for _, row := range view.Rows {
		fmt.Fprintf(&b, "| %d | %s | %s | %s | %s | %s | %s | %s |\n", row.Probe, row.TPS, row.Bounds, row.Mean, row.Slope, row.CV, row.Streak, row.Reason)
	}
	fmt.Fprintf(&b, "\n%s\n\n", legend)
	_, err = io.WriteString(w, b.String())
	return err
}

func RenderHTML(w io.Writer, p Policy, r Result) error {
	return Observation{Policy: p, Status: r.Decision.Status, Result: &r}.RenderHTML(w)
}

func (o Observation) RenderHTML(w io.Writer) error {
	view, err := o.report()
	if err != nil {
		return err
	}
	return htmlReport.Execute(w, view)
}

var htmlReport = template.Must(template.New("warmup").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'">
<title>Warmup diagnostic · PostgreSQL Experiment Workbench</title>
<style>
* {box-sizing:border-box}
body {margin:0; background:#f3f6f7; color:#152e3b; font:16px/1.5 system-ui,sans-serif}
main {max-width:76rem; margin:auto; padding:2rem clamp(1rem,4vw,3rem)}
header,.key {display:flex; flex-wrap:wrap; gap:.75rem; align-items:center}
header {justify-content:space-between}
h1,h2,p {margin:0 0 .75rem}
h1 {font-size:2rem; letter-spacing:-.04em}
h2 {font-size:1.15rem}
.label,th {font-size:.8rem; color:#47606c; font-weight:600}
.label {text-transform:uppercase; letter-spacing:.1em}
.state {border-radius:.5rem; padding:.4rem .8rem; font-weight:650; text-transform:capitalize}
.stable {background:#d8eee9; color:#065744}
.inconclusive {background:#fff0d9; color:#854203}{{if .Dataset}}
.failed {background:#fdeaea; color:#96241f}
.changes {font-weight:600; color:#96241f}
.dataset table {font-size:.875rem}
.dataset td:first-child,.dataset th:first-child {text-align:left}
.dataset code {overflow-wrap:anywhere}{{end}}
section {background:white; padding:1.15rem; border:1px solid #d5dfe3; border-radius:.75rem; margin:1rem 0}
.note,.key {font-size:.92rem; color:#47606c; overflow-wrap:anywhere}
.chart {height:7rem; display:flex; align-items:end; gap:.35%; border-bottom:1px solid #47606c; margin:1rem 0 .5rem}
.chart i {flex:1; min-height:1px; border-radius:.2rem .2rem 0 0}
.early {color:#47606c; --bar:#8298a7}
.pass {color:#065744; --bar:#19766b}
.miss {color:#854203; --bar:#bb6416}
.chart i,.key span:before {background:var(--bar)}
.key span:before {display:inline-block; content:""; width:.7rem; height:.7rem; margin-right:.35rem}
.scroll {overflow-x:auto}
table {width:100%; border-collapse:collapse; font-variant-numeric:tabular-nums; font-size:.92rem}
th,td {padding:.55rem .65rem; text-align:right; border-bottom:1px solid #dce5e9; white-space:nowrap}
th {background:#f3f6f7}
td:last-child,th:last-child {text-align:left; white-space:normal; min-width:11rem}
tbody tr:hover {background:#f2faf8}
section p:last-child {margin:1rem 0 0}
@media print {body {background:white} main {padding:0} .chart,.key {display:none} .scroll {overflow:visible} table {font-size:9pt} td,th {padding:.25rem}}
</style>
</head>
<body><main>
<p class="label">PostgreSQL Experiment Workbench</p>
<header><h1>Warmup diagnostic</h1><p class="state {{.Status}}">{{.Status}}</p></header>
<p>{{.Summary}}</p>
<p><strong>Measurement:</strong> {{.Measurement}}</p>
{{with .Dataset}}<section class="dataset">
<h2>Dataset · {{.Status}}</h2>
{{if .Changes}}<ul class="changes">{{range .Changes}}<li>{{.}}</li>{{end}}</ul>{{end}}
{{if .Checkpoints}}<div class="scroll"><table aria-label="Dataset checkpoints">
<thead><tr><th>Phase</th><th>Accounts</th><th>Branches</th><th>Tellers</th><th>History</th><th>Writes</th><th>DDL</th><th>Guard</th><th>Snapshot digest</th></tr></thead>
<tbody>{{range .Checkpoints}}
<tr><td>{{.PhaseLabel}}</td><td>{{.Snapshot.Accounts}}</td><td>{{.Snapshot.Branches}}</td><td>{{.Snapshot.Tellers}}</td><td>{{.Snapshot.History}}</td><td>{{.Writes}}</td><td>{{.DDL}}</td><td>{{.GuardLabel}}</td><td><code>{{.Digest}}</code></td></tr>{{end}}
</tbody></table></div>{{else}}<p>No checkpoint was recorded.</p>{{end}}
<p class="note">` + datasetNote + `</p>
</section>
{{end}}{{if .HostRows}}<section>
<h2>macOS host observations</h2>
<div class="scroll"><table aria-label="Host sampling by phase">
<thead><tr><th>Phase</th><th>Duration</th><th>Samples</th><th>Coverage</th><th>Gap upper bound</th><th>Longest read</th><th>Peak 1-minute load</th><th>Pageouts (pages)</th><th>Swapouts (pages)</th></tr></thead>
<tbody>{{range .HostRows}}
<tr><td>{{.Phase}}</td><td>{{.Duration}}</td><td>{{.Samples}}</td><td>{{.Coverage}}</td><td>{{.Gap}}</td><td>{{.ReadTime}}</td><td>{{.Load}}</td><td>{{.Pageouts}}</td><td>{{.Swapouts}}</td></tr>{{end}}
</tbody></table></div>
<p class="note">` + hostSamplingNote() + `</p>
<p class="note">` + hostNote + `</p>
<p class="note">{{.RecoveryText}}</p>
<h3>Host snapshots</h3>
<div class="scroll"><table aria-label="Host snapshots before and after the diagnostic">
<thead><tr><th>When</th><th>1-minute load</th><th>Total pageouts (pages)</th><th>Total swapouts (pages)</th></tr></thead>
<tbody>{{range .Bookends}}
<tr><td>{{.When}}</td><td>{{.Load}}</td><td>{{.Pageouts}}</td><td>{{.Swapouts}}</td></tr>{{end}}
</tbody></table></div>
<p class="note">` + bookendNote + `</p>
</section>
{{end}}{{if .Rows}}<p class="note">` + interpretation + `</p>
<section>
<h2>One-second probes</h2>
<p>{{.Rule}}</p>
<div class="chart" aria-hidden="true">{{range .Rows}}<i class="{{.State}}" style="height:{{.Height}}%" title="Probe {{.Probe}} · {{.TPS}} TPS · {{.Reason}}"></i>{{end}}</div>
<p class="key">TPS from zero, in probe order <span class="early">Before first check</span><span class="pass">Within limits</span><span class="miss">Streak reset</span></p>
<div class="scroll"><table aria-label="Warmup probes and rolling windows">
<thead><tr><th>Probe</th><th>TPS</th><th>Window</th><th>Mean TPS</th><th>Slope</th><th>CV</th><th>Streak</th><th>Check</th></tr></thead>
<tbody>{{range .Rows}}
<tr><td>{{.Probe}}</td><td>{{.TPS}}</td><td>{{.Bounds}}</td><td>{{.Mean}}</td><td>{{.Slope}}</td><td>{{.CV}}</td><td>{{.Streak}}</td><td class="{{.State}}">{{.Reason}}</td></tr>{{end}}
</tbody></table></div>
<p class="note">` + legend + `</p>
</section>
<p class="note">PostgreSQL {{.Server}} · ` + workload + `</p>
<p class="note">` + method + `</p>
{{end}}</main></body></html>
`))
