// Command meridian validates, fingerprints and tests decision graphs.
//
//	meridian validate graph.json
//	meridian digest   graph.json
//	meridian test     graph.json cases.json
//	meridian eval     graph.json facts.json
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"

	"github.com/akhiljns/meridian/engine"
	"github.com/akhiljns/meridian/graph"
	"github.com/akhiljns/meridian/meridiantest"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "meridian:", err)
		os.Exit(1)
	}
}

func usage() error {
	return fmt.Errorf("usage: meridian validate|digest <graph> | test <graph> <cases> | eval <graph> <facts>")
}

func load(path string) (*graph.Document, *engine.Engine, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	doc, err := graph.Parse(f)
	if err != nil {
		return nil, nil, err
	}
	eng, err := engine.Compile(doc)
	return doc, eng, err
}

func run(args []string) error {
	if len(args) < 2 {
		return usage()
	}
	ctx := context.Background()
	switch args[0] {
	case "validate":
		_, eng, err := load(args[1])
		if err != nil {
			return err
		}
		fmt.Println("ok", eng.Digest())
	case "digest":
		doc, _, err := load(args[1])
		if err != nil {
			return err
		}
		d, err := doc.Digest()
		if err != nil {
			return err
		}
		fmt.Println(d)
	case "test":
		if len(args) != 3 {
			return usage()
		}
		_, eng, err := load(args[1])
		if err != nil {
			return err
		}
		cases, err := meridiantest.LoadCases(args[2])
		if err != nil {
			return err
		}
		failed := 0
		for _, c := range cases {
			fails := meridiantest.Check(ctx, eng, c)
			if len(fails) == 0 {
				fmt.Println("PASS", c.Name)
				continue
			}
			failed++
			fmt.Println("FAIL", c.Name)
			for _, f := range fails {
				fmt.Println("    ", f)
			}
		}
		if failed > 0 {
			return fmt.Errorf("%d of %d cases failed", failed, len(cases))
		}
	case "eval":
		if len(args) != 3 {
			return usage()
		}
		_, eng, err := load(args[1])
		if err != nil {
			return err
		}
		b, err := os.ReadFile(args[2])
		if err != nil {
			return err
		}
		var facts map[string]any
		if err := json.Unmarshal(b, &facts); err != nil {
			return err
		}
		res, err := eng.Evaluate(ctx, facts)
		if err != nil {
			return err
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(res)
	default:
		return usage()
	}
	return nil
}
