// Package benchmarkpaired contains the experiment-neutral mechanics shared by
// paired benchmark modes. It schedules two arms and assesses evidence without
// assigning a performance decision.
package benchmarkpaired

import (
	"errors"
	"fmt"

	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkrun"
)

const (
	OrderAB = "AB"
	OrderBA = "BA"
)

// ExecutionArm binds a role label to one trial executor. AfterAttempt, when
// present, runs after every attempted trial, including failed executions.
type ExecutionArm struct {
	Role         string
	Execute      func() (benchmarkrun.Trial, error)
	AfterAttempt func(benchmarkrun.Trial, error) error
}

// FixedOrders returns the deterministic alternating AB/BA schedule used by
// paired protocols.
func FixedOrders(blocks int) []string {
	if blocks < 0 {
		blocks = 0
	}
	orders := make([]string, blocks)
	for index := range orders {
		orders[index] = OrderAB
		if index%2 == 1 {
			orders[index] = OrderBA
		}
	}
	return orders
}

// ValidateFixedOrders verifies both the declared population and every fixed
// order position.
func ValidateFixedOrders(orders []string, blocks int) error {
	if blocks < 0 {
		return fmt.Errorf("fixed schedule block count must be non-negative")
	}
	if len(orders) != blocks {
		return fmt.Errorf("fixed schedule contains %d orders, want %d", len(orders), blocks)
	}
	for index, order := range orders {
		want := OrderAB
		if index%2 == 1 {
			want = OrderBA
		}
		if order != want {
			return fmt.Errorf("order %d is %q, want %q", index+1, order, want)
		}
	}
	return nil
}

// ExecuteSchedule executes each block in its declared arm order and stops at
// the first execution error or explicitly failed trial.
func ExecuteSchedule(orders []string, armA, armB ExecutionArm) error {
	if err := validateExecutionArm("A", armA); err != nil {
		return err
	}
	if err := validateExecutionArm("B", armB); err != nil {
		return err
	}
	for index, order := range orders {
		first, second := armA, armB
		switch order {
		case OrderAB:
		case OrderBA:
			first, second = second, first
		default:
			return fmt.Errorf("block %d has unsupported paired order %q", index+1, order)
		}
		for _, arm := range []ExecutionArm{first, second} {
			trial, executeErr := arm.Execute()
			if arm.AfterAttempt != nil {
				executeErr = errors.Join(executeErr, arm.AfterAttempt(trial, executeErr))
			}
			if executeErr != nil {
				return fmt.Errorf("block %d %s execution: %w", index+1, arm.Role, executeErr)
			}
			if trial.Status == "failed" {
				return fmt.Errorf("block %d %s execution failed", index+1, arm.Role)
			}
		}
	}
	return nil
}

func validateExecutionArm(name string, arm ExecutionArm) error {
	if arm.Role == "" {
		return fmt.Errorf("paired arm %s role is required", name)
	}
	if arm.Execute == nil {
		return fmt.Errorf("paired arm %s executor is required", name)
	}
	return nil
}
