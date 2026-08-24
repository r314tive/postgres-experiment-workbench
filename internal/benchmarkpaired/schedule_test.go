package benchmarkpaired

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkrun"
)

func TestFixedOrdersAndValidation(t *testing.T) {
	want := []string{OrderAB, OrderBA, OrderAB, OrderBA, OrderAB, OrderBA}
	got := FixedOrders(len(want))
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("unexpected fixed schedule: %v", got)
	}
	if err := ValidateFixedOrders(got, len(want)); err != nil {
		t.Fatalf("fixed schedule did not validate: %v", err)
	}
	tampered := append([]string(nil), got...)
	tampered[2] = OrderBA
	if err := ValidateFixedOrders(tampered, len(want)); err == nil || !strings.Contains(err.Error(), "order 3") {
		t.Fatalf("tampered schedule was accepted: %v", err)
	}
	if err := ValidateFixedOrders(got[:5], len(want)); err == nil {
		t.Fatal("truncated schedule was accepted")
	}
}

func TestExecuteScheduleUsesDeclaredOrder(t *testing.T) {
	var calls []string
	arm := func(role string) ExecutionArm {
		return ExecutionArm{
			Role: role,
			Execute: func() (benchmarkrun.Trial, error) {
				calls = append(calls, role)
				return benchmarkrun.Trial{Status: "passed"}, nil
			},
		}
	}
	if err := ExecuteSchedule([]string{OrderAB, OrderBA}, arm("arm_a"), arm("arm_b")); err != nil {
		t.Fatal(err)
	}
	if want := []string{"arm_a", "arm_b", "arm_b", "arm_a"}; !reflect.DeepEqual(calls, want) {
		t.Fatalf("unexpected execution order: %v", calls)
	}
}

func TestExecuteScheduleRunsAfterAttemptAndStopsOnError(t *testing.T) {
	executeErr := errors.New("execute broke")
	afterErr := errors.New("cleanup broke")
	afterCalled := false
	armA := ExecutionArm{
		Role: "baseline",
		Execute: func() (benchmarkrun.Trial, error) {
			return benchmarkrun.Trial{}, executeErr
		},
		AfterAttempt: func(_ benchmarkrun.Trial, got error) error {
			afterCalled = true
			if !errors.Is(got, executeErr) {
				t.Fatalf("after-attempt hook did not receive execution error: %v", got)
			}
			return afterErr
		},
	}
	armBCalled := false
	armB := ExecutionArm{Role: "candidate", Execute: func() (benchmarkrun.Trial, error) {
		armBCalled = true
		return benchmarkrun.Trial{Status: "passed"}, nil
	}}

	err := ExecuteSchedule([]string{OrderAB}, armA, armB)
	if err == nil || !errors.Is(err, executeErr) || !errors.Is(err, afterErr) || !strings.Contains(err.Error(), "block 1 baseline execution") {
		t.Fatalf("execution errors were not retained: %v", err)
	}
	if !afterCalled || armBCalled {
		t.Fatalf("unexpected stop behavior: after=%t arm_b=%t", afterCalled, armBCalled)
	}
}

func TestExecuteScheduleStopsOnFailedTrial(t *testing.T) {
	armBCalled := false
	err := ExecuteSchedule([]string{OrderAB},
		ExecutionArm{Role: "baseline", Execute: func() (benchmarkrun.Trial, error) {
			return benchmarkrun.Trial{Status: "failed"}, nil
		}},
		ExecutionArm{Role: "candidate", Execute: func() (benchmarkrun.Trial, error) {
			armBCalled = true
			return benchmarkrun.Trial{Status: "passed"}, nil
		}},
	)
	if err == nil || err.Error() != "block 1 baseline execution failed" || armBCalled {
		t.Fatalf("failed trial did not stop the schedule: err=%v arm_b=%t", err, armBCalled)
	}
}
