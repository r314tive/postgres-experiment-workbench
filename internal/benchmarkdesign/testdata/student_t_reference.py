#!/usr/bin/env python3
"""Independent Student-t planning reference; requires Python 3 and NumPy.

Run this file with --reference to reproduce student-t-reference.json; --simulate
prints the full, deterministic Monte Carlo results. No production code is read
or imported. The numerical oracle uses fixed Gauss-Legendre quadrature, not the
incomplete-beta/gamma inversion and adaptive integration used by the Go kernel.

The mean interval is documented at
https://www.itl.nist.gov/div898/handbook/eda/section3/eda352.htm
The one-sided sigma bound is documented at
https://www.itl.nist.gov/div898/handbook/prc/section2/prc231.htm
The noncentral-t representation used to derive the power integral is documented
at https://docs.scipy.org/doc/scipy/reference/generated/scipy.stats.nct.html

Power is conditional on the supplied population sigma. The 95% upper sigma
bound has its separate calibration coverage test; neither result guarantees
power for a particular estimated calibration or for non-normal/dependent units.
The source convention is positive improvement: regression is a negative effect
and an upper confidence bound below the negative practical threshold. The
noncentral-t integral uses the equivalent positive tail by normal symmetry.
"""

import argparse
import decimal
import functools
import json
import math

import numpy as np


SEED = 20260908
REPLICATES = 20000
CONFIDENCES = (0.8, 0.95, 0.99)
STANDARDIZED_EFFECTS = (0.0, 0.5, 1.0)
MC_STANDARD_ERRORS = 6
MC_COUNT_MARGIN = 2


class Reference:
    def __init__(self, order):
        self.order = order
        self.nodes, self.weights = np.polynomial.legendre.leggauss(order)

    @functools.lru_cache(maxsize=None)
    def critical(self, n, confidence):
        df = n - 1
        normalization = math.exp(
            math.lgamma((df + 1) / 2) - math.lgamma(df / 2)
        ) / math.sqrt(math.pi)

        def cdf(t):
            angle = math.atan(t / math.sqrt(df))
            theta = (self.nodes + 1) * angle / 2
            return 0.5 + normalization * angle / 2 * float(
                np.dot(self.weights, np.cos(theta) ** (df - 1))
            )

        lo, hi = 0.0, 16.0
        for _ in range(80):
            mid = (lo + hi) / 2
            if cdf(mid) < (1 + confidence) / 2:
                lo = mid
            else:
                hi = mid
        return (lo + hi) / 2

    def chi_cdf(self, q, df):
        radius = math.sqrt(q)
        r = (self.nodes + 1) * radius / 2
        log_density = (
            (1 - df / 2) * math.log(2) - math.lgamma(df / 2)
            + (df - 1) * np.log(r) - r * r / 2
        )
        return radius / 2 * float(np.dot(self.weights, np.exp(log_density)))

    @functools.lru_cache(maxsize=None)
    def chi_lower_05(self, n):
        df = n - 1
        lo, hi = 0.0, float(df)
        for _ in range(80):
            mid = (lo + hi) / 2
            if self.chi_cdf(mid, df) < 0.05:
                lo = mid
            else:
                hi = mid
        return (lo + hi) / 2

    @functools.lru_cache(maxsize=None)
    def power(self, n, confidence, effect):
        df = n - 1
        critical = self.critical(n, confidence)
        # At df<=49 the omitted chi-radius tail above 32 is negligible
        # relative to the oracle tolerance. The integral is over sqrt(V).
        r = (self.nodes + 1) * 16
        log_density = (
            (1 - df / 2) * math.log(2) - math.lgamma(df / 2)
            + (df - 1) * np.log(r) - r * r / 2
        )
        nc = effect * math.sqrt(n)
        conditional = np.array([
            0.5 * math.erfc((critical * value / math.sqrt(df) - nc) / math.sqrt(2))
            for value in r
        ])
        return float(np.dot(self.weights * 16, np.exp(log_density) * conditional))

    def effect_boundary(self, n, confidence=0.95, target=0.8):
        lo, hi = 0.0, 4.0
        for _ in range(60):
            mid = (lo + hi) / 2
            if self.power(n, confidence, mid) < target:
                lo = mid
            else:
                hi = mid
        return (lo + hi) / 2


def normals(seed, count):
    """SplitMix64 open-interval uniforms followed by paired Box-Muller.

    The Go test implements the same independent test generator. NumPy's vector
    transcendental functions can differ in final bits; assertions use Monte
    Carlo uncertainty, never a platform-specific digest of normal samples.
    """
    count_even = count + count % 2
    counter = np.arange(1, count_even + 1, dtype=np.uint64)
    with np.errstate(over="ignore"):
        bits = np.uint64(seed) + counter * np.uint64(0x9E3779B97F4A7C15)
        bits = (bits ^ (bits >> 30)) * np.uint64(0xBF58476D1CE4E5B9)
        bits = (bits ^ (bits >> 27)) * np.uint64(0x94D049BB133111EB)
        bits ^= bits >> 31
    uniform = ((bits >> 11).astype(np.float64) + 0.5) / 2**53
    radius = np.sqrt(-2 * np.log(uniform[0::2]))
    angle = 2 * math.pi * uniform[1::2]
    values = np.empty(count_even)
    values[0::2] = radius * np.cos(angle)
    values[1::2] = radius * np.sin(angle)
    return values[:count]


def mc_tolerance(expected):
    return (
        MC_STANDARD_ERRORS * math.sqrt(expected * (1 - expected) / REPLICATES)
        + MC_COUNT_MARGIN / REPLICATES
    )


def simulate(reference):
    z = normals(SEED, REPLICATES * 50).reshape(REPLICATES, 50)
    sums, squares = np.cumsum(z, axis=1), np.cumsum(z * z, axis=1)
    cells, sigma_bounds = [], []
    worst = (0.0, None)
    for n in range(5, 51):
        mean = sums[:, n - 1] / n
        sd = np.sqrt((squares[:, n - 1] - n * mean * mean) / (n - 1))
        se = sd / math.sqrt(n)
        bound_count = int(np.sum(sd * math.sqrt((n - 1) / reference.chi_lower_05(n)) >= 1))
        sigma_bounds.append([n, bound_count])
        assert abs(bound_count / REPLICATES - 0.95) <= mc_tolerance(0.95)
        for confidence in CONFIDENCES:
            critical = reference.critical(n, confidence)
            covered = int(np.sum(abs(mean) <= critical * se))
            counts = [int(np.sum(mean - d + critical * se < 0)) for d in STANDARDIZED_EFFECTS]
            cells.append([n, confidence, covered, *counts])
            expected = [confidence, *[reference.power(n, confidence, d) for d in STANDARDIZED_EFFECTS]]
            for label, count, probability in zip(("coverage", "power0", "power0.5", "power1"), [covered, *counts], expected):
                discrepancy = abs(count / REPLICATES - probability) / mc_tolerance(probability)
                assert discrepancy <= 1, (n, confidence, label, count, probability)
                if discrepancy > worst[0]:
                    worst = (discrepancy, [n, confidence, label])

    shifted = np.median(np.concatenate((z + 10, z - 10), axis=1), axis=1)
    controls = np.median(z, axis=1)
    center = ((z + 10) + (z - 10)) / 2
    legacy_variance_ratio = float(np.var(shifted, ddof=1) / (math.pi / 100))
    assert legacy_variance_ratio > 2.5
    assert np.max(abs(center - z)) < 2e-15

    # Explicitly outside the model: stationary AR(1) centers. A reproducible
    # coverage failure guards against accidentally promising iid behavior here.
    correlated = z.copy()
    for index in range(1, 50):
        correlated[:, index] = 0.7 * correlated[:, index - 1] + math.sqrt(0.51) * correlated[:, index]
    bad_coverage = float(np.mean(
        abs(correlated.mean(axis=1)) <= reference.critical(50, 0.95)
        * correlated.std(axis=1, ddof=1) / math.sqrt(50)
    ))
    assert bad_coverage < 0.8
    skewed = np.exp(z[:, :5]) - math.exp(0.5)
    skewed_coverage = float(np.mean(
        abs(skewed.mean(axis=1)) <= reference.critical(5, 0.95)
        * skewed.std(axis=1, ddof=1) / math.sqrt(5)
    ))
    assert skewed_coverage < 0.93
    return {
        "seed": SEED, "generator": "splitmix64-open-uniform-box-muller",
        "replicates": REPLICATES, "confidence_levels": CONFIDENCES,
        "standardized_effects": STANDARDIZED_EFFECTS,
        "tolerance": "6*sqrt(p*(1-p)/replicates)+2/replicates",
        "cells_columns": ["units", "confidence", "coverage_count", "power0_count", "power0.5_count", "power1_count"],
        "cells": cells, "sigma_bound_coverage_counts": sigma_bounds,
        "worst_fraction_of_tolerance": worst,
        "counterexample": {
            "center_mean_sd": float(center.mean(axis=1).std(ddof=1)),
            "control_mean_sd": float(z.mean(axis=1).std(ddof=1)),
            "center_median_sd": float(controls.std(ddof=1)),
            "flattened_block_median_sd": float(shifted.std(ddof=1)),
            "legacy_predicted_se": math.sqrt(math.pi / 100),
            "legacy_variance_ratio": legacy_variance_ratio,
        },
        "out_of_model_ar1_rho0.7_coverage": bad_coverage,
        "out_of_model_lognormal_n5_coverage": skewed_coverage,
    }


def fixture(reference):
    lower_order = Reference(128)
    t_values, chi_values, powers = [], [], []
    for n in range(5, 51):
        q = reference.chi_lower_05(n)
        assert abs(q - lower_order.chi_lower_05(n)) < 2e-10
        chi_values.append([n, q, math.sqrt((n - 1) / q)])
        for c in (*CONFIDENCES, 0.9):
            critical = reference.critical(n, c)
            assert abs(critical - lower_order.critical(n, c)) < 2e-10
            t_values.append([n, c, critical])
        for c in CONFIDENCES:
            for d in STANDARDIZED_EFFECTS:
                p = reference.power(n, c, d)
                assert abs(p - lower_order.power(n, c, d)) < 2e-10
                powers.append([n, c, d, p])
    for n, c, d in ((5, 0.95, 2), (50, 0.99, 0.5), (50, 0.95, 0.4)):
        powers.append([n, c, d, reference.power(n, c, d)])
    simulation = simulate(reference)
    return {
        "reference_method": "gauss-legendre-256-with-128-convergence-check",
        "reference_sources": [
            "https://www.itl.nist.gov/div898/handbook/eda/section3/eda352.htm",
            "https://www.itl.nist.gov/div898/handbook/prc/section2/prc231.htm",
            "https://docs.scipy.org/doc/scipy/reference/generated/scipy.stats.nct.html",
        ],
        "t_critical_columns": ["units", "confidence", "critical"], "t_critical": t_values,
        "sigma_bound_columns": ["calibration_units", "chi_square_lower_0.05", "upper_sigma_for_sample_sd_1"], "sigma_bound": chi_values,
        "power_columns": ["units", "confidence", "separation_over_sigma", "directional_power"], "power": powers,
        "effect_boundary_columns": ["units", "confidence", "power_target", "separation_over_sigma"],
        "effect_boundaries": [[n, 0.95, 0.8, reference.effect_boundary(n)] for n in range(5, 51)],
        "monte_carlo": simulation,
    }


def decimal_chi_reference():
    """80-digit cross-check of the downward, 12-place artifact quantiles.

    Gamma(integer/half-integer) is computed from factorials and a supplied
    high-precision pi, avoiding platform lgamma entirely. This additional
    reference is optional; it checks rounding near a decimal grid boundary.
    """
    D = decimal.Decimal
    result = []
    with decimal.localcontext() as context:
        context.prec = 80
        pi = D("3.141592653589793238462643383279502884197169399375105820974944592307816406286208998628")
        for df in range(4, 50):
            shape = D(df) / 2
            if df % 2 == 0:
                gamma = D(math.factorial(df // 2 - 1))
            else:
                k = (df - 1) // 2
                gamma = D(math.factorial(2 * k)) * pi.sqrt() / (D(4) ** k * D(math.factorial(k)))

            def cdf(q):
                x = q / 2
                term = total = 1 / shape
                for k in range(1, 1000):
                    term *= x / (shape + k)
                    total += term
                    if abs(term) < D("1e-75") * abs(total):
                        break
                else:
                    raise ArithmeticError("independent decimal gamma series did not converge")
                return (shape * x.ln() - x).exp() * total / gamma

            lo, hi = D(0), D(df)
            for _ in range(260):
                midpoint = (lo + hi) / 2
                if cdf(midpoint) < D(".05"):
                    lo = midpoint
                else:
                    hi = midpoint
            quantile = (lo + hi) / 2
            pinned = quantile.quantize(D("1e-12"), rounding=decimal.ROUND_FLOOR)
            result.append({"units": df + 1, "quantile_decimal80": str(quantile), "downward_decimal12": str(pinned)})
    return result


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--reference", action="store_true", help="print the complete checked golden fixture")
    parser.add_argument("--simulate", action="store_true", help="print independent Monte Carlo results")
    parser.add_argument("--decimal-check", action="store_true", help="print an independent 80-digit chi-square quantile check")
    options = parser.parse_args()
    oracle = Reference(256)
    if options.decimal_check:
        result = decimal_chi_reference()
    else:
        result = simulate(oracle) if options.simulate else fixture(oracle)
    print(json.dumps(result, indent=2, allow_nan=False))
