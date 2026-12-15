package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkstudy"
	"github.com/r314tive/postgres-experiment-workbench/internal/speccatalog"
)

func runBenchmarkStudyPreflight(root string, catalog speccatalog.Catalog, args []string) error {
	values := map[string]string{}
	jsonOutput := false
	seen := map[string]bool{}
	for index := 0; index < len(args); index++ {
		option := args[index]
		if seen[option] {
			return fmt.Errorf("duplicate option %s", option)
		}
		seen[option] = true
		switch option {
		case "--json":
			jsonOutput = true
		case "--design", "--baseline", "--candidate":
			if index+1 >= len(args) || strings.HasPrefix(args[index+1], "--") || strings.TrimSpace(args[index+1]) == "" {
				return fmt.Errorf("%s requires a value", option)
			}
			index++
			values[option] = args[index]
		default:
			return fmt.Errorf("unknown option %s; usage: pgworkbench benchmark study-preflight [--json] --design <design> --baseline <benchmark-spec> --candidate <benchmark-spec>", option)
		}
	}
	for _, option := range []string{"--design", "--baseline", "--candidate"} {
		if !seen[option] {
			return fmt.Errorf("required option %s is missing", option)
		}
	}
	preview, err := benchmarkstudy.Preflight(root, catalog, values["--design"], values["--baseline"], values["--candidate"])
	if err != nil {
		return err
	}
	if jsonOutput {
		return benchmarkstudy.RenderJSON(os.Stdout, preview)
	}
	return benchmarkstudy.Render(os.Stdout, preview)
}
