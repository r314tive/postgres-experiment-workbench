#!/usr/bin/env python3
"""Independent integer-arithmetic reference for the v1 unit schedule.

The implementation is standard-library-only and does not import or execute Go.
Emit the committed golden JSON on stdout, or pass --check to compare that JSON
with the adjacent fixture. Orientations encode 0=[AB,BA], 1=[BA,AB]; their string
positions are the eventual one-based execution positions.
"""

import argparse
import json
import pathlib


ALGORITHM = "balanced-unit-orientation-splitmix64-fisher-yates/v1"
MODULUS = 2**64
# Seed 2 covers a zero-valued odd-population orientation draw; the other four
# seeds cover public boundary/reference inputs but begin with odd next values.
SEEDS = [0, 1, 2, 42, 2**53 - 1]


def stream(seed):
    state = seed
    while True:
        state = (state + 0x9E3779B97F4A7C15) % MODULUS
        mixed = ((state ^ (state >> 30)) * 0xBF58476D1CE4E5B9) % MODULUS
        mixed = ((mixed ^ (mixed >> 27)) * 0x94D049BB133111EB) % MODULUS
        yield mixed ^ (mixed >> 31)


def sample_below(random_values, bound):
    # The accepted integer interval must have a length divisible by bound.
    discarded_prefix = MODULUS % bound
    for value in random_values:
        if value >= discarded_prefix:
            return value % bound
    raise AssertionError("random stream exhausted")


def orientations(seed, units):
    values = stream(seed)
    population = [0] * (units // 2) + [1] * (units // 2)
    if units % 2:
        population.append(sample_below(values, 2))
    for position in range(units - 1, 0, -1):
        other = sample_below(values, position + 1)
        population[position], population[other] = population[other], population[position]
    return "".join(map(str, population))


def fixture():
    vectors = []
    for seed in SEEDS:
        for units in range(5, 51):
            vectors.append({"seed": seed, "units": units, "orientations": orientations(seed, units)})
    streams = []
    for seed in SEEDS + [2**64 - 1]:
        values = stream(seed)
        streams.append({"seed": str(seed), "values": [f"{next(values):016x}" for _ in range(8)]})
    return {"algorithm": ALGORITHM, "vectors": vectors, "streams": streams}


def render(data):
    # Keep each independently generated case on one line for reviewable diffs.
    rows = ['{', '  "algorithm": ' + json.dumps(data["algorithm"]) + ',', '  "vectors": [']
    rows.extend('    ' + json.dumps(v, separators=(',', ':')) + (',' if i + 1 < len(data['vectors']) else '')
                for i, v in enumerate(data['vectors']))
    rows.append('  ],')
    rows.append('  "streams": [')
    rows.extend('    ' + json.dumps(v, separators=(',', ':')) + (',' if i + 1 < len(data['streams']) else '')
                for i, v in enumerate(data['streams']))
    rows.extend(['  ]', '}'])
    return '\n'.join(rows) + '\n'


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--check', action='store_true')
    args = parser.parse_args()
    output = render(fixture())
    if args.check:
        path = pathlib.Path(__file__).with_name('schedule_reference.json')
        if path.read_text() != output:
            raise SystemExit('schedule reference fixture differs from independent calculation')
        print('schedule reference: 230 schedules and 6 SplitMix64 streams verified')
    else:
        print(output, end='')


if __name__ == '__main__':
    main()
