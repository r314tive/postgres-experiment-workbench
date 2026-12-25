package sqlreview

import (
	"encoding/json"
	"fmt"
	"github.com/r314tive/postgres-experiment-workbench/internal/evidence"
	"github.com/r314tive/postgres-experiment-workbench/internal/strictjson"
	"maps"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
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
		if err != nil || (trial.Status != "passed" && trial.Status != "failed") || (!match && trial.Status == "passed") {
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

func (p Plan) Compare(local Plan) error {
	for _, id := range p.IDs() {
		in := p[id]
		other, ok := local[id]
		if !ok {
			return fmt.Errorf("missing trial %s", id)
		}
		if in.Question != other.Question || in.Limits != other.Limits || len(in.Steps) != len(other.Steps) {
			return fmt.Errorf("%s: question, limits or step count changed", id)
		}
		for i, s := range in.Steps {
			if !reflect.DeepEqual(s, other.Steps[i]) {
				if s.Source != nil {
					return fmt.Errorf("%s step %d (%s): SQL or declaration changed", id, i+1, s.Source.File)
				}
				return fmt.Errorf("%s step %d: SQL or declaration changed", id, i+1)
			}
		}
	}
	for _, id := range local.IDs() {
		if _, ok := p[id]; !ok {
			return fmt.Errorf("unexpected trial %s", id)
		}
	}
	return nil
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
