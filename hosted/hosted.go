// Package hosted is the hosted errand demo: one HTTP handler serves the two
// example realms as public A2A agents, /reader (async, with a worker) and
// /lookup (sync, answered by the realm). api/a2a.go mounts it as a Vercel
// function.
//
// It is errand-bridge without a process of its own. Tasks live in the
// realm under their A2A task ids, so any instance can answer GetTask,
// replies and cancellations, whichever instance took the message.
//
// Environment: ERRAND_KEY (errand-bridge -export-key output, a testnet key
// with a little GNOT), ERRAND_PUBLIC_URL (e.g. https://errand-a2a.vercel.app),
// ERRAND_READER and ERRAND_LOOKUP (realm paths). Realm Reader's worker runs
// here too when ERRAND_WORKER_KEY (a key registered with AddWorker),
// GEMINI_API_KEY and ERRAND_WORK_SECRET are set; see worker.go.
package hosted

import (
	"errors"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2asrv"

	"github.com/zzunkie/errand/internal/bridge"
	"github.com/zzunkie/errand/internal/errandrealm"
	"github.com/zzunkie/errand/internal/gnochain"
)

var (
	setupMu   sync.Mutex
	mux       http.Handler
	initErr   error
	lastSetup time.Time
)

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

// rpcTimeout bounds each RPC request of the hosted function, so a testnet
// node that stops answering fails the request instead of holding the
// function until Vercel's 60 s limit (vercel.json maxDuration). It leaves
// room for a node that waits up to 10 s for a block in BroadcastTxCommit.
const rpcTimeout = 15 * time.Second

func setup() {
	c, err := gnochain.Dial(gnochain.Config{
		RPC:     env("ERRAND_RPC", "https://rpc.onyx.testnets.gno.land:443"),
		ChainID: env("ERRAND_CHAIN_ID", "onyx-1"),
		PrivKey: os.Getenv("ERRAND_KEY"),
		Timeout: rpcTimeout,
	})
	if err != nil {
		initErr = err
		return
	}
	base := strings.TrimRight(env("ERRAND_PUBLIC_URL", "https://"+os.Getenv("VERCEL_PROJECT_PRODUCTION_URL")), "/")
	gnoweb := env("ERRAND_GNOWEB", "https://onyx.testnets.gno.land")
	wk, err := newWorker(os.Getenv("ERRAND_READER"), gnoweb)
	if err != nil {
		initErr = err
		return
	}
	s := &site{base: base, secret: strings.TrimSpace(os.Getenv("ERRAND_WORK_SECRET")), wk: wk, bridgeAddr: c.Address()}
	m := http.NewServeMux()
	m.HandleFunc("/work", s.work)
	m.HandleFunc("/reader/status", s.status)
	for _, a := range []struct{ prefix, path string }{
		{"/reader", os.Getenv("ERRAND_READER")},
		{"/lookup", os.Getenv("ERRAND_LOOKUP")},
	} {
		if a.path == "" {
			continue
		}
		r := &errandrealm.Realm{Path: a.path, Gnoweb: gnoweb, C: c}
		h, card, err := bridge.Handler(bridge.Options{
			Realm: r, Client: c, BaseURL: base + a.prefix,
			Poll: time.Second, MaxWait: 0, // no request outlives its response; GetTask reads the realm
			Streaming: false, Stateless: true,
		})
		if err != nil {
			initErr = err
			return
		}
		if a.prefix == "/reader" {
			s.reader = r
			h = s.hooks(h)
		}
		m.Handle(a.prefix+"/", http.StripPrefix(a.prefix, h))
		// a2a-go clients given an agent URL with a path fetch the card there
		m.Handle(a.prefix, a2asrv.NewStaticAgentCardHandler(card))
	}
	mux = bridge.CORS(bridge.Limit(m, 12, 10*time.Minute))
}

// Handler serves the agents under /reader and /lookup. It reads the realms'
// cards on first use. If that fails (the testnet RPC timed out, say), a
// later request tries again, so one slow start does not keep a warm
// instance answering errors.
func Handler(w http.ResponseWriter, r *http.Request) {
	setupMu.Lock()
	if mux == nil && time.Since(lastSetup) > 2*time.Second {
		lastSetup = time.Now()
		initErr = nil
		setup()
	}
	m, err := mux, initErr
	setupMu.Unlock()
	if m == nil {
		if err == nil {
			err = errors.New("starting up, try again in a few seconds")
		}
		http.Error(w, "errand demo is not ready: "+err.Error(), http.StatusServiceUnavailable)
		return
	}
	m.ServeHTTP(w, r)
}
