package querycheck

import (
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"strconv"
	"strings"
)

// Use the original decimal representation, including zeros. Not all node
// types have a sort, disk or peak memory field.
type planNode struct {
	Kind       string      `json:"Node Type"`
	Relation   string      `json:"Relation Name"`
	Alias      string      `json:"Alias"`
	Role       string      `json:"Parent Relationship"`
	Index      string      `json:"Index Name"`
	Strategy   string      `json:"Strategy"`
	Join       string      `json:"Join Type"`
	SortKeys   []string    `json:"Sort Key"`
	Batches    json.Number `json:"Hash Batches"`
	AggBatches json.Number `json:"HashAgg Batches"`
	Estimated  json.Number `json:"Plan Rows"`
	Actual     json.Number `json:"Actual Rows"`
	Loops      json.Number `json:"Actual Loops"`
	Hit        json.Number `json:"Shared Hit Blocks"`
	Read       json.Number `json:"Shared Read Blocks"`
	TempRead   json.Number `json:"Temp Read Blocks"`
	TempWrite  json.Number `json:"Temp Written Blocks"`
	WAL        json.Number `json:"WAL Bytes"`
	Sort       string      `json:"Sort Method"`
	SpaceType  string      `json:"Sort Space Type"`
	SpaceUsed  json.Number `json:"Sort Space Used"`
	PeakMemory json.Number `json:"Peak Memory Usage"`
	DiskUsage  json.Number `json:"Disk Usage"`
	Children   []planNode  `json:"Plans"`
}

type planRow struct {
	Position, Name, Space                                         string
	Estimated, Actual, Loops, Hit, Read, TempRead, TempWrite, WAL json.Number
}

type variant struct {
	Setting, Value string
	Time           json.Number
	Rows           []planRow
}

func (n planNode) name() string {
	name := n.Kind
	if n.Strategy != "" {
		name += " (" + n.Strategy + ")"
	}
	if n.Join != "" {
		name += " (" + n.Join + ")"
	}
	if n.Index != "" {
		name += " using " + n.Index
	}
	if n.Relation != "" {
		name += " on " + n.Relation
	}
	if n.Alias != "" && n.Alias != n.Relation {
		name += " as " + n.Alias
	}
	return name
}

func (v *variant) addNode(n planNode, position string) {
	var space []string
	if n.Sort != "" {
		space = append(space, n.Sort)
	}
	if n.SpaceUsed != "" {
		space = append(space, fmt.Sprintf("%s %s kB", n.SpaceType, n.SpaceUsed))
	}
	if n.PeakMemory != "" {
		space = append(space, fmt.Sprintf("Peak memory %s kB", n.PeakMemory))
	}
	if n.DiskUsage != "" {
		space = append(space, fmt.Sprintf("Disk %s kB", n.DiskUsage))
	}
	if n.Batches != "" {
		space = append(space, "Hash batches "+n.Batches.String())
	}
	if n.AggBatches != "" {
		space = append(space, "HashAgg batches "+n.AggBatches.String())
	}
	v.Rows = append(v.Rows, planRow{
		Position: position, Name: n.name(), Space: strings.Join(space, ", "),
		Estimated: n.Estimated, Actual: n.Actual, Loops: n.Loops,
		Hit: n.Hit, Read: n.Read, TempRead: n.TempRead, TempWrite: n.TempWrite, WAL: n.WAL,
	})
	for i, child := range n.Children {
		v.addNode(child, position+"."+strconv.Itoa(i+1))
	}
}

type queryReport struct {
	SQL, Expected, Status, Failure string
	Variants                       []variant
	Environment                    string
	Comparison                     *Comparison
}

func prepareReport(r Result) (queryReport, error) {
	if err := r.validate(); err != nil {
		return queryReport{}, err
	}
	out := queryReport{SQL: r.Input.SQL, Expected: "Not specified", Status: "Observed", Failure: r.Failure}
	if r.Input.Expected != nil {
		out.Expected = strconv.Quote(*r.Input.Expected)
		out.Status = "Matched expected value"
	} else if len(r.Observations) == 2 {
		out.Status = "Same value at both settings"
	}
	if r.Failure != "" {
		out.Status = "Failed"
	}
	var roots []planNode
	for _, o := range r.Observations {
		var plans []struct {
			Plan planNode
			Time json.Number `json:"Execution Time"`
		}
		if err := json.Unmarshal(o.Plan, &plans); err != nil {
			return queryReport{}, fmt.Errorf("decode query plan: %w", err)
		}
		v := variant{Setting: fmt.Sprintf("%d kB", o.WorkMemKB), Value: strconv.Quote(o.Value), Time: plans[0].Time}
		v.addNode(plans[0].Plan, "1")
		roots = append(roots, plans[0].Plan)
		out.Variants = append(out.Variants, v)
	}
	if len(roots) == 2 {
		out.Comparison = comparePlans(r, roots[0], roots[1])
	}
	return out, nil
}

const diagnostic = "Each setting runs the query twice: once for the value and once for EXPLAIN ANALYZE. Execution time is diagnostic, not a benchmark."
const planLegend = "Actual rows are per loop. Shared and temporary counts are blocks. Parent counters include child work, so do not sum them."

// Backtick delimiters must not be closable by SQL, values or identifiers.
func fence(text string, minimum int) string {
	longest, run := minimum-1, 0
	for _, c := range text {
		if c == '`' {
			run++
			longest = max(longest, run)
		} else {
			run = 0
		}
	}
	return strings.Repeat("`", longest+1)
}

func code(text string) string {
	text = strings.NewReplacer("\r", "\\r", "\n", "\\n").Replace(text)
	delim := fence(text, 1)
	return delim + " " + text + " " + delim
}

func tableCode(text string) string {
	return code(strings.ReplaceAll(text, "|", "\\|"))
}

func RenderMarkdown(w io.Writer, r Result) error {
	view, err := prepareReport(r)
	if err != nil {
		return err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "## SQL check\n\n**%s**\n\n", view.Status)
	if view.Failure != "" {
		fmt.Fprintf(&b, "%s\n\n", code(view.Failure))
	}
	fmt.Fprintf(&b, "Expected: %s\n\n", code(view.Expected))
	delimiter := fence(view.SQL, 3)
	fmt.Fprintf(&b, "%ssql\n%s\n%s\n\n", delimiter, view.SQL, delimiter)
	if c := view.Comparison; c != nil {
		fmt.Fprintf(&b, "### What changed · %d kB → %d kB\n\n", c.FromKB, c.ToKB)
		for _, f := range c.Findings {
			fmt.Fprintf(&b, "- Node %s: %s\n", f.Node, code(f.Text))
		}
		if c.Omitted > 0 {
			fmt.Fprintf(&b, "- %d more changes. See the plans below.\n", c.Omitted)
		}
		fmt.Fprintln(&b)
	}
	if len(view.Variants) > 0 {
		fmt.Fprintf(&b, "%s\n\n%s\n\n", diagnostic, planLegend)
	} else {
		fmt.Fprintln(&b, "No observation was recorded.")
		fmt.Fprintln(&b)
	}
	for _, v := range view.Variants {
		fmt.Fprintf(&b, "### work_mem = %s\n\nActual: %s · Execution time: %s ms\n\n", v.Setting, code(v.Value), v.Time)
		fmt.Fprintln(&b, "| Node | Estimated rows | Actual rows | Loops | Shared hit / read | Temp read / written | WAL bytes | Sort / space |")
		fmt.Fprintln(&b, "| --- | ---: | ---: | ---: | ---: | ---: | ---: | --- |")
		for _, n := range v.Rows {
			space := "—"
			if n.Space != "" {
				space = tableCode(n.Space)
			}
			fmt.Fprintf(&b, "| %s %s | %s | %s | %s | %s / %s | %s / %s | %s | %s |\n", n.Position, tableCode(n.Name), n.Estimated, n.Actual, n.Loops, n.Hit, n.Read, n.TempRead, n.TempWrite, n.WAL, space)
		}
		fmt.Fprintln(&b)
	}
	_, err = io.WriteString(w, b.String())
	return err
}

func RenderHTML(w io.Writer, r Result, environment string) error {
	view, err := prepareReport(r)
	if err != nil {
		return err
	}
	view.Environment = environment
	return htmlReport.Execute(w, view)
}

var htmlReport = template.Must(template.New("query").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'">
<title>SQL check · PostgreSQL Experiment Workbench</title>
<style>
* {box-sizing:border-box}
body {margin:0; background:#f3f6f7; color:#152e3b; font:16px/1.5 system-ui,sans-serif}
main {max-width:76rem; margin:auto; padding:2rem clamp(1rem,4vw,3rem)}
header {display:flex; flex-wrap:wrap; gap:.75rem; align-items:center; justify-content:space-between}
h1,h2,p {margin:0 0 .75rem}
h1 {font-size:2rem; letter-spacing:-.04em}
h2 {font-size:1.15rem}
.label,th {font-size:.8rem; color:#47606c; font-weight:600}
.label {text-transform:uppercase; letter-spacing:.1em}
.state {border-radius:.5rem; padding:.4rem .8rem; background:#d8eee9; color:#065744; font-weight:650}
.failed {background:#ffe5dd; color:#822812}
section,pre {background:white; padding:1.15rem; border:1px solid #d5dfe3; border-radius:.75rem; margin:1rem 0}
pre,code {font: .92em/1.55 ui-monospace,monospace; white-space:pre-wrap; overflow-wrap:anywhere}
pre {background:#142e40; color:#ecf4f9; tab-size:4}
.note {font-size:.92rem; color:#47606c}
.changes {border-left:4px solid #19766b; background:#f7fffd}
.changes ol {list-style:none;padding:0;margin:0}
.changes li {display:flex;align-items:baseline;gap:1rem;padding:.35rem 0;overflow-wrap:anywhere}
.changes li code {flex:0 0 6rem;color:#37625e}
.scroll {overflow-x:auto}
table {width:100%; border-collapse:collapse; font-variant-numeric:tabular-nums; font-size:.92rem}
th,td {padding:.55rem .65rem; text-align:right; border-bottom:1px solid #dce5e9; vertical-align:top}
th {background:#f3f6f7}
td {white-space:nowrap}
td:first-child,th:first-child,.text {text-align:left; white-space:normal; overflow-wrap:anywhere}
.node {min-width:13rem}
.size {min-width:8rem}
tbody tr:last-child td {border:0}
tbody tr:hover {background:#f2faf8}
@media print {body {background:white} main {padding:0} .scroll {overflow:visible} table {font-size:9pt} td,th {padding:.25rem} .node,.size {min-width:0}}
</style>
</head>
<body><main>
<p class="label">PostgreSQL Experiment Workbench</p>
<header><h1>SQL check</h1><p class="state{{if .Failure}} failed{{end}}">{{.Status}}</p></header>
{{if .Environment}}<p class="note">{{.Environment}}</p>{{end}}
{{if .Failure}}<p class="failed"><code>{{.Failure}}</code></p>{{end}}
<pre><code>{{.SQL}}</code></pre>
{{with .Comparison}}
<section class="changes">
<h2>What changed · {{.FromKB}} kB → {{.ToKB}} kB</h2>
<ol>{{range .Findings}}<li><code>Node {{.Node}}</code><span>{{.Text}}</span></li>{{end}}</ol>
{{if .Omitted}}<p class="note">{{.Omitted}} more changes. See the plans below.</p>{{end}}
</section>
{{end}}
<section>
<p>Expected: <code>{{.Expected}}</code></p>
{{if .Variants}}
<div class="scroll"><table aria-label="Observed values">
<thead><tr><th>work_mem</th><th class="text">Actual</th><th>Execution time</th><th>Shared hit / read</th><th>Temp read / written</th><th>WAL bytes</th></tr></thead>
<tbody>{{range .Variants}}<tr><td>{{.Setting}}</td><td class="text"><code>{{.Value}}</code></td><td>{{.Time}} ms</td>
{{with index .Rows 0}}<td>{{.Hit}} / {{.Read}}</td><td>{{.TempRead}} / {{.TempWrite}}</td><td>{{.WAL}}</td>{{end}}</tr>{{end}}</tbody>
</table></div>
{{else}}<p>No observation was recorded.</p>{{end}}
</section>
{{if .Variants}}<p class="note">` + diagnostic + ` ` + planLegend + `</p>{{end}}
{{range .Variants}}
<section>
<h2>Plan · work_mem = {{.Setting}}</h2>
<div class="scroll"><table aria-label="Plan at {{.Setting}}">
<thead><tr><th>Node</th><th>Estimated rows</th><th>Actual rows</th><th>Loops</th><th>Shared hit / read</th><th>Temp read / written</th><th>WAL bytes</th><th class="text">Sort / space</th></tr></thead>
<tbody>{{range .Rows}}<tr>
<td class="node"><span class="note">{{.Position}}</span> <code>{{.Name}}</code></td>
<td>{{.Estimated}}</td><td>{{.Actual}}</td><td>{{.Loops}}</td><td>{{.Hit}} / {{.Read}}</td>
<td>{{.TempRead}} / {{.TempWrite}}</td><td>{{.WAL}}</td><td class="text size">{{if .Space}}{{.Space}}{{else}}—{{end}}</td>
</tr>{{end}}</tbody>
</table></div></section>{{end}}
</main></body></html>
`))
