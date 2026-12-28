package sqlreview

import (
	"encoding/json"
	"fmt"
	"maps"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/r314tive/postgres-experiment-workbench/internal/evidence"
	"github.com/r314tive/postgres-experiment-workbench/internal/strictjson"
)

// A plan is an object keyed by stable trial IDs. Trials never share state.
type Plan map[string]Input

const MaxTrials = 8

var trialID = regexp.MustCompile("^[a-z][a-z0-9_-]{0,47}$")

func ReadPlan(path string) (Plan, error) {
	var raw map[string]json.RawMessage
	if err := strictjson.LoadFile(path, MaxTrials*MaxInput, &raw); err != nil {
		return nil, err
	}
	if len(raw) < 1 || len(raw) > MaxTrials {
		return nil, fmt.Errorf("expected 1 to %d trials", MaxTrials)
	}
	p := Plan{}
	for id, data := range raw {
		if !trialID.MatchString(id) {
			return nil, fmt.Errorf("invalid trial ID %q", id)
		}
		in, err := ParseScenario(data, filepath.Dir(path))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", id, err)
		}
		p[id] = in
	}
	return p, p.validate()
}

func (p Plan) IDs() []string { return slices.Sorted(maps.Keys(p)) }

func (p Plan) validate() error {
	if len(p) < 1 || len(p) > MaxTrials {
		return fmt.Errorf("invalid trial count")
	}
	sources := map[string]string{}
	for id, in := range p {
		if !trialID.MatchString(id) || in.TrialBinding != "" {
			return fmt.Errorf("invalid trial declaration")
		}
		if err := in.Validate(); err != nil {
			return err
		}
		for _, s := range in.Steps {
			if s.Source != nil {
				name := s.Source.File
				if prev, ok := sources[name]; ok && prev != s.SQL {
					return fmt.Errorf("conflicting snapshots for %s", name)
				}
				sources[name] = s.SQL
			}
		}
	}
	return nil
}

// Bind each run's experiment spec to every declared check and a fresh batch
// identity, so a good trial from another rehearsal cannot fill a gap.
func (p Plan) Binding(batch, id string) string {
	data, _ := json.Marshal([]any{"review-handoff-v1", batch, id, p})
	return evidence.DigestBytes(data)
}

type Trial struct {
	Result  Result
	Status  string
	Version string
	Arch    string
	Commit  string
	// A workload, log scan or probe failure can coexist with a mismatch.
	FailedOutsideChecks bool
}

type Trials map[string]Trial

func (t Trials) Verify(batch string) (Plan, error) {
	if !evidence.IsDigest(batch) {
		return nil, fmt.Errorf("invalid batch ID")
	}
	p := Plan{}
	var version string
	for id, trial := range t {
		r := trial.Result
		match, err := r.Matches()
		if err != nil || (trial.Status != "passed" && trial.Status != "failed") ||
			(trial.Status == "passed" && (!match || trial.FailedOutsideChecks)) {
			return nil, fmt.Errorf("%s: invalid verdict or observations", id)
		}
		if trial.Version == "" || (version != "" && version != trial.Version) {
			return nil, fmt.Errorf("incompatible PostgreSQL versions")
		}
		version = trial.Version
		in := r.Input
		in.TrialBinding = ""
		p[id] = in
	}
	if err := p.validate(); err != nil {
		return nil, err
	}
	for id, in := range t {
		if in.Result.Input.TrialBinding != p.Binding(batch, id) {
			return nil, fmt.Errorf("%s: run does not belong to this handoff or plan", id)
		}
	}
	return p, nil
}

// Compare uses the execution order, not the step names, as the alignment.
// Both plans are validated before comparison. Never print SQL or check values.
func (p Plan) Compare(local Plan) error {
	return p.compare(local, nil)
}

// PlanMismatch keeps the fields safe for a receipt separate from the
// human-readable explanation, which may contain a private step name.
type PlanMismatch struct {
	lines  []string
	fields []string
}

func (m *PlanMismatch) Error() string { return strings.Join(m.lines, "\n") }

func (m *PlanMismatch) Fields() []string {
	fields := slices.Clone(m.fields)
	slices.Sort(fields)
	return slices.Compact(fields)
}

func (m *PlanMismatch) add(line string, fields ...string) {
	m.lines = append(m.lines, line)
	m.fields = append(m.fields, fields...)
}

// Project only differences allowed for a specific comparison. Never edit
// the slices shared by a verified plan and the underlying trial results.
func (p Plan) compare(local Plan, align func(i int, recorded, other Step) Step) error {
	var diff PlanMismatch
	for _, id := range p.IDs() {
		in := p[id]
		other, ok := local[id]
		if !ok {
			diff.add(id+": missing from local plan", "trials")
			continue
		}
		if in.Question != other.Question {
			diff.add(id+": question", "question")
		}
		if in.Limits != other.Limits {
			diff.add(id+": limits", "limits")
		}
		if len(in.Steps) != len(other.Steps) {
			diff.add(fmt.Sprintf("%s: step count (recorded %d, local %d)", id, len(in.Steps), len(other.Steps)), "steps")
		}
		for i := range min(len(in.Steps), len(other.Steps)) {
			s, l := in.Steps[i], other.Steps[i]
			if align != nil {
				l = align(i, s, l)
			}
			if !reflect.DeepEqual(s, l) {
				fields, detail := changedStepFields(s, l)
				diff.add(fmt.Sprintf("%s step %d %q: %s", id, i+1, s.Name, detail), fields...)
			}
		}
	}
	for _, id := range local.IDs() {
		if _, ok := p[id]; !ok {
			diff.add(id+": only in local plan", "trials")
		}
	}
	if len(diff.lines) > 0 {
		return &diff
	}
	return nil
}

// Explanations don't decide equality. In particular a file digest is derived
// from its SQL bytes; changing the contents alone is not a path change.
func changedStepFields(a, b Step) ([]string, string) {
	var fields, notes []string
	add := func(name string, changed bool) {
		if changed {
			fields = append(fields, name)
			notes = append(notes, name)
		}
	}
	add("name", a.Name != b.Name)
	add("sql", a.SQL != b.SQL)
	switch {
	case a.Source == nil && b.Source != nil:
		fields = append(fields, "sql_file")
		notes = append(notes, "sql_file (inline to file)")
	case a.Source != nil && b.Source == nil:
		fields = append(fields, "sql_file")
		notes = append(notes, "sql_file (file to inline)")
	case a.Source != nil && b.Source != nil:
		add("sql_file", a.Source.File != b.Source.File)
	}
	add("check", a.Check != b.Check)
	add("expected", a.Expected != b.Expected)
	add("expected_rows", !reflect.DeepEqual(a.ExpectedRows, b.ExpectedRows))
	add("probe_sql", a.ProbeSQL != b.ProbeSQL)
	add("expect_lock", a.ExpectLock != b.ExpectLock)
	add("measure_cost", a.MeasureCost != b.MeasureCost)
	if len(fields) == 0 {
		return []string{"step"}, "step declaration"
	}
	return fields, strings.Join(notes, ", ")
}

func (p Plan) Inline() Plan {
	out := Plan{}
	for id, in := range p {
		in.Steps = slices.Clone(in.Steps)
		for i := range in.Steps {
			in.Steps[i].Source = nil
		}
		out[id] = in
	}
	return out
}
