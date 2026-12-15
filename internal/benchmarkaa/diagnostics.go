package benchmarkaa

import (
	"fmt"
	"math"
	"sort"

	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkcompare"
	"github.com/r314tive/postgres-experiment-workbench/internal/pgbenchresult"
)

func deriveDiagnostics(protocol Protocol, blocks []Block) Diagnostics {
	units := make([]benchmarkcompare.CounterbalanceUnit, 0, len(blocks)/2)
	for index := 0; index+1 < len(blocks); index += 2 {
		units = append(units, benchmarkcompare.CounterbalanceUnit{
			AB: diagnosticPairedBlock(blocks[index]),
			BA: diagnosticPairedBlock(blocks[index+1]),
		})
	}
	paired := benchmarkcompare.AnalyzePairedDiagnostics(units, benchmarkcompare.PairedDiagnosticOptions{
		Direction: protocol.Direction, MinUnits: protocol.MinValidUnits,
		BootstrapResamples: protocol.Analysis.BootstrapResamples,
		ConfidenceLevel:    protocol.Analysis.ConfidenceLevel, Seed: protocol.Analysis.Seed,
	})
	diagnostics := Diagnostics{
		AlgorithmVersion: protocol.Analysis.AlgorithmVersion,
		Status:           mapDiagnosticStatus(paired.Status), Design: paired.Design, Direction: paired.Direction,
		BootstrapMethod: paired.BootstrapMethod, BootstrapResamples: paired.BootstrapResamples,
		BootstrapSeed: paired.BootstrapSeed, ConfidenceLevel: paired.ConfidenceLevel,
		MinUnits: paired.MinUnits, TotalUnits: paired.TotalUnits, UnitsN: paired.UnitsN, BlocksN: paired.BlocksN,
		MedianEffectPct: cloneFloat(paired.MedianEffectPct), CILowPct: cloneFloat(paired.CILowPct),
		CIHighPct:         cloneFloat(paired.CIHighPct),
		DispersionMethod:  protocol.Analysis.DispersionMethod,
		OrderEffectMethod: protocol.Analysis.OrderEffectMethod,
		TimeTrendMethod:   protocol.Analysis.TimeTrendMethod,
		Missingness:       deriveMissingness(blocks), Reasons: append([]string(nil), paired.Reasons...),
	}
	if paired.CILowPct != nil && paired.CIHighPct != nil {
		width := *paired.CIHighPct - *paired.CILowPct
		diagnostics.CIWidthPct = &width
	}

	var effects, abEffects, baEffects, centers, centerIndexes []float64
	for _, block := range blocks {
		if block.Status != "complete" || block.ArmAValue == nil || block.ArmBValue == nil || block.EffectPct == nil {
			continue
		}
		effects = append(effects, *block.EffectPct)
		if block.PlannedOrder == "AB" {
			abEffects = append(abEffects, *block.EffectPct)
		} else if block.PlannedOrder == "BA" {
			baEffects = append(baEffects, *block.EffectPct)
		}
		centers = append(centers, stableMidpoint(*block.ArmAValue, *block.ArmBValue))
		centerIndexes = append(centerIndexes, float64(block.Number))
	}
	if len(effects) > 0 {
		effectMedian, err := median(effects)
		if err == nil {
			deviations := make([]float64, len(effects))
			for index, value := range effects {
				deviations[index] = math.Abs(value - effectMedian)
			}
			mad, madErr := median(deviations)
			if madErr == nil {
				diagnostics.DispersionMADPct = &mad
			}
		}
	}
	if len(abEffects) > 0 && len(baEffects) > 0 {
		abMedian, abErr := median(abEffects)
		baMedian, baErr := median(baEffects)
		if abErr == nil && baErr == nil {
			contrast := abMedian - baMedian
			diagnostics.OrderEffectPct = &contrast
		}
	}
	if len(centers) >= 2 {
		trend, trendErr := normalizedTimeTrendPct(centerIndexes, centers)
		if trendErr == nil {
			diagnostics.TimeTrendPctPerBlock = &trend
		}
	}
	if diagnostics.Status == "complete" && (diagnostics.MedianEffectPct == nil || diagnostics.CILowPct == nil || diagnostics.CIHighPct == nil || diagnostics.CIWidthPct == nil || diagnostics.DispersionMADPct == nil || diagnostics.OrderEffectPct == nil || diagnostics.TimeTrendPctPerBlock == nil) {
		diagnostics.Status = "partial"
		diagnostics.Reasons = append(diagnostics.Reasons, "complete A/A diagnostics could not be derived from the retained observations")
	}
	diagnostics.Reasons = uniqueSorted(diagnostics.Reasons)
	return diagnostics
}

func stableMidpoint(left, right float64) float64 {
	if math.Signbit(left) == math.Signbit(right) {
		return left + (right-left)/2
	}
	return (left + right) / 2
}

func normalizedTimeTrendPct(x, y []float64) (float64, error) {
	var scale float64
	for _, value := range y {
		if !finite(value) {
			return 0, fmt.Errorf("time trend observations must be finite")
		}
		if magnitude := math.Abs(value); magnitude > scale {
			scale = magnitude
		}
	}
	if scale == 0 {
		return 0, fmt.Errorf("time trend center must be non-zero")
	}
	scaled := make([]float64, len(y))
	for index, value := range y {
		scaled[index] = value / scale
	}
	centerMedian, err := median(scaled)
	if err != nil || centerMedian == 0 {
		return 0, fmt.Errorf("time trend median center must be non-zero")
	}
	slope, err := ordinaryLeastSquaresSlope(x, scaled)
	if err != nil {
		return 0, err
	}
	trend := 100 * slope / centerMedian
	if !finite(trend) {
		return 0, fmt.Errorf("time trend must be finite")
	}
	return trend, nil
}

func diagnosticPairedBlock(block Block) benchmarkcompare.PairedBlock {
	paired := benchmarkcompare.PairedBlock{Valid: block.Status == "complete" && block.ArmAValue != nil && block.ArmBValue != nil}
	if paired.Valid {
		paired.Baseline = *block.ArmAValue
		paired.Candidate = *block.ArmBValue
	}
	return paired
}

func mapDiagnosticStatus(status string) string {
	switch status {
	case "complete":
		return "complete"
	case "incomplete":
		return "partial"
	default:
		return "unavailable"
	}
}

func deriveMissingness(blocks []Block) MissingnessDiagnostics {
	missing := MissingnessDiagnostics{PlannedBlocks: len(blocks)}
	for _, block := range blocks {
		armAMissing := block.ArmAValue == nil
		armBMissing := block.ArmBValue == nil
		if !armAMissing && !armBMissing {
			missing.CompleteBlocks++
		}
		if armAMissing {
			missing.ArmAMissingBlocks++
		}
		if armBMissing {
			missing.ArmBMissingBlocks++
		}
		if armAMissing && armBMissing {
			missing.BothMissingBlocks++
		}
		firstMissing, secondMissing := armAMissing, armBMissing
		if block.PlannedOrder == "BA" {
			firstMissing, secondMissing = armBMissing, armAMissing
		}
		if firstMissing {
			missing.FirstMissingBlocks++
		}
		if secondMissing {
			missing.SecondMissingBlocks++
		}
		if armAMissing || armBMissing {
			if block.PlannedOrder == "AB" {
				missing.ABIncompleteBlocks++
			} else if block.PlannedOrder == "BA" {
				missing.BAIncompleteBlocks++
			}
		}
	}
	if missing.PlannedBlocks > 0 {
		denominator := float64(missing.PlannedBlocks)
		missing.ArmAMissingRate = float64(missing.ArmAMissingBlocks) / denominator
		missing.ArmBMissingRate = float64(missing.ArmBMissingBlocks) / denominator
		missing.FirstMissingRate = float64(missing.FirstMissingBlocks) / denominator
		missing.SecondMissingRate = float64(missing.SecondMissingBlocks) / denominator
		missing.RoleAsymmetryRate = missing.ArmAMissingRate - missing.ArmBMissingRate
		missing.PositionAsymmetryRate = missing.FirstMissingRate - missing.SecondMissingRate
	}
	return missing
}

func median(values []float64) (float64, error) {
	copy := append([]float64(nil), values...)
	sort.Float64s(copy)
	return pgbenchresult.PercentileType7(copy, 0.5)
}

func ordinaryLeastSquaresSlope(x, y []float64) (float64, error) {
	if len(x) != len(y) || len(x) < 2 {
		return 0, fmt.Errorf("time trend requires at least two complete blocks")
	}
	var xMean, yMean float64
	for index := range x {
		if !finite(x[index]) || !finite(y[index]) {
			return 0, fmt.Errorf("time trend observations must be finite")
		}
		xMean += x[index]
		yMean += y[index]
	}
	xMean /= float64(len(x))
	yMean /= float64(len(y))
	var numerator, denominator float64
	for index := range x {
		dx := x[index] - xMean
		numerator += dx * (y[index] - yMean)
		denominator += dx * dx
	}
	if denominator == 0 {
		return 0, fmt.Errorf("time trend block positions are degenerate")
	}
	slope := numerator / denominator
	if !finite(slope) {
		return 0, fmt.Errorf("time trend slope is not finite")
	}
	return slope, nil
}

func finite(value float64) bool { return !math.IsNaN(value) && !math.IsInf(value, 0) }
