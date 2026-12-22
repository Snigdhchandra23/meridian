// Command meridian validates, tests, draws and edits decision graphs.
//
//	meridian validate graph.json
//	meridian digest   graph.json
//	meridian eval     [-weights ws.json] graph.json facts.json
//	meridian test     [-weights ws.json] graph.json cases.json
//	meridian graph    [-format mermaid|dot] [-facts facts.json] [-weights ws.json] graph.json
//	meridian serve    [-addr 127.0.0.1:8787] [-store DIR] [-weights ws.json]... [-readonly] graph.json | name[@version]
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"github.com/akhiljns/meridian/engine"
	"github.com/akhiljns/meridian/graph"
	"github.com/akhiljns/meridian/meridiantest"
	"github.com/akhiljns/meridian/render"
	"github.com/akhiljns/meridian/store"
	"github.com/akhiljns/meridian/store/file"
	"github.com/akhiljns/meridian/viewer"
)

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "meridian:", err)
		os.Exit(1)
	}
}

const usage = `usage:
  meridian validate <graph>
  meridian digest   <graph>
  meridian eval     [-weights file] <graph> <facts>
  meridian test     [-weights file] <graph> <cases>
  meridian graph    [-format mermaid|dot] [-facts file] [-weights file] <graph>
  meridian serve    [-addr host:port] [-store dir] [-weights file]... [-readonly] <graph file | name[@version]>`

type multiFlag []string

func (m *multiFlag) String() string     { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error { *m = append(*m, v); return nil }

func loadDoc(path string) (*graph.Document, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return graph.Parse(f)
}

func loadWeightSet(path string) (*graph.WeightSet, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return graph.ParseWeightSet(f)
}

func compile(path, weights string) (*graph.Document, *engine.Engine, error) {
	doc, err := loadDoc(path)
	if err != nil {
		return nil, nil, err
	}
	eng, err := engine.Compile(doc)
	if err != nil {
		return nil, nil, err
	}
	if weights != "" {
		ws, err := loadWeightSet(weights)
		if err != nil {
			return nil, nil, err
		}
		if eng, err = eng.WithWeightSet(ws); err != nil {
			return nil, nil, err
		}
	}
	return doc, eng, nil
}

func readFacts(path string) (map[string]any, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var facts map[string]any
	if err := json.Unmarshal(b, &facts); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return facts, nil
}

func run(args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	cmd, rest := args[0], args[1:]
	ctx := context.Background()

	newFlags := func() *flag.FlagSet {
		fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		return fs
	}
	parse := func(fs *flag.FlagSet, nargs int) error {
		if err := fs.Parse(rest); err != nil {
			return fmt.Errorf("%v\n%s", err, usage)
		}
		if fs.NArg() != nargs {
			return fmt.Errorf("%s takes %d argument(s)\n%s", cmd, nargs, usage)
		}
		return nil
	}

	switch cmd {
	case "validate":
		fs := newFlags()
		if err := parse(fs, 1); err != nil {
			return err
		}
		_, eng, err := compile(fs.Arg(0), "")
		if err != nil {
			return err
		}
		fmt.Fprintln(out, "ok", eng.Digest())

	case "digest":
		fs := newFlags()
		if err := parse(fs, 1); err != nil {
			return err
		}
		doc, err := loadDoc(fs.Arg(0))
		if err != nil {
			return err
		}
		d, err := doc.Digest()
		if err != nil {
			return err
		}
		fmt.Fprintln(out, d)

	case "eval":
		fs := newFlags()
		weights := fs.String("weights", "", "weight set file")
		if err := parse(fs, 2); err != nil {
			return err
		}
		_, eng, err := compile(fs.Arg(0), *weights)
		if err != nil {
			return err
		}
		facts, err := readFacts(fs.Arg(1))
		if err != nil {
			return err
		}
		res, err := eng.Evaluate(ctx, facts)
		if err != nil {
			return err
		}
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(res)

	case "test":
		fs := newFlags()
		weights := fs.String("weights", "", "weight set file")
		if err := parse(fs, 2); err != nil {
			return err
		}
		_, eng, err := compile(fs.Arg(0), *weights)
		if err != nil {
			return err
		}
		cases, err := meridiantest.LoadCases(fs.Arg(1))
		if err != nil {
			return err
		}
		failed := 0
		for _, c := range cases {
			fails := meridiantest.Check(ctx, eng, c)
			if len(fails) == 0 {
				fmt.Fprintln(out, "PASS", c.Name)
				continue
			}
			failed++
			fmt.Fprintln(out, "FAIL", c.Name)
			for _, f := range fails {
				fmt.Fprintln(out, "    ", f)
			}
		}
		if failed > 0 {
			return fmt.Errorf("%d of %d cases failed", failed, len(cases))
		}

	case "graph":
		fs := newFlags()
		format := fs.String("format", "mermaid", "mermaid or dot")
		factsPath := fs.String("facts", "", "evaluate these facts and mark the nodes reached")
		weights := fs.String("weights", "", "weight set file (with -facts)")
		if err := parse(fs, 1); err != nil {
			return err
		}
		doc, eng, err := compile(fs.Arg(0), *weights)
		if err != nil {
			return err
		}
		var opt render.Options
		if *factsPath != "" {
			facts, err := readFacts(*factsPath)
			if err != nil {
				return err
			}
			if opt.Result, err = eng.Evaluate(ctx, facts); err != nil {
				return err
			}
		}
		switch *format {
		case "mermaid":
			fmt.Fprint(out, render.Mermaid(doc, opt))
		case "dot":
			fmt.Fprint(out, render.DOT(doc, opt))
		default:
			return fmt.Errorf("unknown format %q (mermaid or dot); for SVG use Export SVG in `meridian serve`", *format)
		}

	case "serve":
		fs := newFlags()
		addr := fs.String("addr", "127.0.0.1:8787", "address to listen on")
		storeDir := fs.String("store", filepath.Join(".meridian", "store"), "directory for saved versions")
		readonly := fs.Bool("readonly", false, "view only: no saving, no writing the file")
		remote := fs.Bool("allow-remote", false, "listen on a non-loopback address (there is no authentication)")
		var weightFiles multiFlag
		fs.Var(&weightFiles, "weights", "weight set file (repeatable)")
		if err := parse(fs, 1); err != nil {
			return err
		}
		return serve(ctx, out, fs.Arg(0), *addr, *storeDir, weightFiles, *readonly, *remote)

	default:
		return fmt.Errorf("unknown command %q\n%s", cmd, usage)
	}
	return nil
}

func serve(ctx context.Context, out io.Writer, target, addr, storeDir string, weightFiles []string, readonly, remote bool) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("-addr: %w", err)
	}
	if ip := net.ParseIP(host); !remote && host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return fmt.Errorf("-addr %q is not a loopback address; the viewer has no authentication. Use 127.0.0.1, or pass -allow-remote if you have put access control in front", addr)
	}

	st := file.New(storeDir)
	cfg := viewer.Config{Store: st, ReadOnly: readonly, AllowAnyHost: remote}

	if fi, err := os.Stat(target); err == nil && !fi.IsDir() {
		doc, err := loadDoc(target)
		if err != nil {
			return err
		}
		cfg.Initial = doc
		if abs, err := filepath.Abs(target); err == nil {
			cfg.FilePath = abs
		}
	} else {
		name, ref, _ := strings.Cut(target, "@")
		if ref == "" {
			versions, err := st.Versions(ctx, name)
			if err != nil {
				return fmt.Errorf("no graph file %q and no stored graph %q in %s: %w", target, name, storeDir, err)
			}
			ref = versions[len(versions)-1].Version
		}
		doc, err := st.Get(ctx, name, ref)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return fmt.Errorf("graph %q version %q not found in %s", name, ref, storeDir)
			}
			return err
		}
		cfg.Initial = doc
	}

	for _, p := range weightFiles {
		ws, err := loadWeightSet(p)
		if err != nil {
			return err
		}
		cfg.WeightSets = append(cfg.WeightSets, ws)
	}

	h, err := viewer.New(cfg)
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 5 * time.Second}

	mode := "editing enabled"
	if readonly {
		mode = "read only"
	}
	fmt.Fprintf(out, "Meridian viewer for %s v%s (%s)\n  http://%s\n  versions are saved under %s\n  Ctrl+C to stop\n",
		cfg.Initial.Name, cfg.Initial.Version, mode, ln.Addr(), storeDir)

	ctx, stop := signal.NotifyContext(ctx, os.Interrupt)
	defer stop()
	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		return srv.Shutdown(shutdown)
	}
}
