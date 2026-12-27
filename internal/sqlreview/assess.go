package sqlreview

import (
	"fmt"
	"reflect"
	"strings"
)

// An assessment describes observations, not the success of the original run.
type Assessment struct {
	Changed             bool
	Differences         []Difference
	FailedOutsideChecks []string
	plan                Plan
	batch               string
	trials              Trials
}

type Difference struct {
	Trial                           string
	Index                           int
	Name, Field, Expected, Observed string
}

// Assess allows new answers to the same questions. Presence of a row count
// or lock probe affects how we run the SQL, so it must not change.
func (t Trials) Assess(batch string, local Plan) (Assessment, error) {
	recorded, err := t.Verify(batch)
	if err != nil {
		return Assessment{}, err
	}
	if err := local.validate(); err != nil {
		return Assessment{}, err
	}
	a := Assessment{plan: local, batch: batch, trials: t}
	err = recorded.compare(local, func(_ int, s, l Step) Step {
		a.Changed = a.Changed || !reflect.DeepEqual(s, l)
		l.Expected = s.Expected
		if s.ExpectedRows != nil && l.ExpectedRows != nil {
			l.ExpectedRows = s.ExpectedRows
		}
		if s.ExpectLock != "" && l.ExpectLock != "" {
			l.ExpectLock = s.ExpectLock
		}
		return l
	})
	if err != nil {
		return Assessment{}, err
	}
	for _, id := range local.IDs() {
		r := t[id].Result
		if t[id].Status == "failed" {
			// Verify has already checked that all observations are valid.
			if matched, _ := r.Matches(); matched {
				a.FailedOutsideChecks = append(a.FailedOutsideChecks, id)
			}
		}
		for i, s := range local[id].Steps {
			add := func(field, want, got string) {
				if want != got {
					a.Differences = append(a.Differences, Difference{id, i, s.Name, field, want, got})
				}
			}
			add("value", s.Expected, r.Actual[i])
			if s.ExpectedRows != nil {
				add("rows", fmt.Sprintf("%s %d", operation(s.SQL), *s.ExpectedRows), r.CommandTags[s.Name])
			}
			if s.ExpectLock != "" {
				add("lock", s.ExpectLock, r.Locks[s.Name].Outcome)
			}
		}
	}
	return a, nil
}

// Contrast requires a separate run of a known-bad migration. Only one
// counted migration file may vary. A failed setup, a different seed or
// a mismatch elsewhere must never count as detecting the mutation.
func (a Assessment) Contrast(control Assessment) (string, error) {
	if a.batch == control.batch {
		return "", fmt.Errorf("need two distinct batches")
	}
	var file string
	err := a.plan.compare(control.plan, func(i int, s, l Step) Step {
		if i == 0 || s.Source == nil || l.Source == nil || s.Source.File != l.Source.File ||
			s.SQL == l.SQL || s.ExpectedRows == nil || operation(s.SQL) != operation(l.SQL) {
			return l
		}
		if file == "" {
			file = s.Source.File
		}
		if file == s.Source.File {
			l.Source, l.SQL = s.Source, s.SQL
		}
		return l
	})
	if err != nil {
		return "", err
	}
	for _, id := range a.plan.IDs() {
		s, other := a.trials[id], control.trials[id]
		if s.Version != other.Version || s.Arch == "" || s.Arch != other.Arch ||
			s.Commit == "" || s.Commit == "unverified" || s.Commit != other.Commit {
			return "", fmt.Errorf("%s: need the same PostgreSQL version, architecture and known engine commit", id)
		}
	}
	if file == "" {
		return "", fmt.Errorf("change one counted migration file after the seed")
	}
	for _, d := range control.Differences {
		s := control.plan[d.Trial].Steps[d.Index]
		if s.Source == nil || s.Source.File != file {
			return "", fmt.Errorf("%s step %d: difference outside the control migration", d.Trial, d.Index+1)
		}
	}
	return file, nil
}

func (a Assessment) String() string {
	var b strings.Builder
	for _, d := range a.Differences {
		fmt.Fprintf(&b, "%s step %d %q: %s expected %q, observed %q\n", d.Trial, d.Index+1, d.Name, d.Field, d.Expected, d.Observed)
	}
	return b.String()
}
