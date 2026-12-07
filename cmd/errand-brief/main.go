// Command errand-brief is a worker program for Realm Reader's "brief" skill
// that needs no agent CLI: it reads the package source from gno.land over RPC
// and has a Gemini model write the brief. Use it with errand-worker:
//
//	errand-worker -realm gno.land/r/<addr>/reader -key worker \
//	  -exec 'errand-brief -key-file ~/.gemini-key'
//
// It reads the task input JSON on stdin and ERRAND_QUESTION / ERRAND_REPLY
// from the environment, and follows errand-worker's exit codes: 0 prints the
// brief, 3 prints a question, 1 prints why it failed. The API key comes from
// GEMINI_API_KEY or -key-file.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/zzunkie/errand/internal/brief"
	"github.com/zzunkie/errand/internal/gnochain"
)

func main() {
	var (
		testnet = flag.String("testnet-rpc", "https://rpc.onyx.testnets.gno.land:443", "testnet RPC, searched first")
		mainnet = flag.String("mainnet-rpc", "https://rpc.gno.land:443", "mainnet RPC, searched when the path is not on testnet (empty: skip)")
		models  = flag.String("models", "gemini-4-hydrogen,gemini-3.5-flash-lite", "Gemini models, tried in order when one is out of quota")
		keyFile = flag.String("key-file", "", "file holding the Gemini API key (default: $GEMINI_API_KEY)")
	)
	flag.Parse()
	key := os.Getenv("GEMINI_API_KEY")
	if *keyFile != "" {
		b, err := os.ReadFile(*keyFile)
		if err != nil {
			fmt.Println("cannot read the API key file")
			os.Exit(1)
		}
		key = strings.TrimSpace(string(b))
	}
	in, err := io.ReadAll(os.Stdin)
	if err != nil {
		fmt.Println("cannot read the task input")
		os.Exit(1)
	}
	w := &brief.Writer{Model: &brief.Gemini{Key: key, Models: strings.Split(*models, ",")}}
	for _, ch := range []struct{ name, rpc string }{{"testnet", *testnet}, {"mainnet", *mainnet}} {
		if ch.rpc == "" {
			continue
		}
		c, err := gnochain.Dial(gnochain.Config{RPC: ch.rpc})
		if err != nil {
			fmt.Println("cannot reach " + ch.name)
			os.Exit(1)
		}
		w.Chains = append(w.Chains, brief.Chain{Name: ch.name, C: c})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	q, reply := os.Getenv("ERRAND_QUESTION"), os.Getenv("ERRAND_REPLY")
	if reply == "" {
		q = ""
	}
	res := w.Run(ctx, string(in), q, reply)
	fmt.Println(res.Text)
	switch res.Outcome {
	case brief.Ask:
		os.Exit(3)
	case brief.Fail:
		os.Exit(1)
	}
}
