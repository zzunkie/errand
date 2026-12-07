// Command errand-bridge serves one errand realm as an A2A v1.0 agent.
//
// The realm is the source of truth: the bridge keeps tasks in memory only
// while a request is open, and reads any other task back from the realm
// (each task is filed with its A2A task id as ref), so a restarted bridge
// still serves GetTask, replies and cancellations. A message becomes a
// SubmitTask transaction, every state change the realm records becomes an
// A2A status update, and the realm's result becomes the task's artifact.
// Every update carries the gnoweb link of the task.
//
// Following the gnomcp a2a design note, the bridge runs in the foreground,
// listens on 127.0.0.1 by default and protects /invoke with a bearer token
// generated at each start.
package main

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2asrv"

	"github.com/zzunkie/errand/internal/bridge"
	"github.com/zzunkie/errand/internal/errandrealm"
	"github.com/zzunkie/errand/internal/gnochain"
)

func main() {
	var (
		realm   = flag.String("realm", "", "errand realm path, e.g. gno.land/r/<addr>/realmreader")
		rpc     = flag.String("rpc", "https://rpc.onyx.testnets.gno.land:443", "gno.land RPC endpoint")
		chainID = flag.String("chain-id", "onyx-1", "chain id")
		gnoweb  = flag.String("gnoweb", "https://onyx.testnets.gno.land", "gnoweb base URL for task links")
		home    = flag.String("home", defaultHome(), "gnokey home with the requester key")
		key     = flag.String("key", "", "gnokey key name the bridge signs SubmitTask/CancelTask/AnswerTask with")
		pwFile  = flag.String("password-file", "", "file holding the keybase password (first line)")
		listen  = flag.String("listen", "127.0.0.1:8090", "address to listen on")
		public  = flag.String("public-url", "", "URL clients use to reach the bridge (default: http://<listen>)")
		auth    = flag.String("auth", "token", `"token": require a bearer token generated at start; "none": no auth (only for public demos)`)
		poll    = flag.Duration("poll", 2*time.Second, "how often to read the task's state from the realm")
		waitFor = flag.Duration("max-wait", 30*time.Minute, "how long one request follows a task before handing back the current state")
		tokFile = flag.String("token-file", "", "write the bearer token to this file (mode 0600) instead of printing it")
	)
	flag.Parse()
	log.SetFlags(log.Ltime)
	log.SetPrefix("[bridge] ")
	if *realm == "" || *key == "" {
		fmt.Fprintln(os.Stderr, "usage: errand-bridge -realm <path> -key <gnokey name> [-password-file f]")
		os.Exit(2)
	}

	c, err := gnochain.Dial(gnochain.Config{RPC: *rpc, ChainID: *chainID, Home: *home, Key: *key, PasswordFile: *pwFile})
	if err != nil {
		log.Fatal(err)
	}
	r := &errandrealm.Realm{Path: *realm, Gnoweb: *gnoweb, C: c}
	card, err := r.ReadCard()
	if err != nil {
		log.Fatalf("read card from %s: %v", *realm, err)
	}

	base := *public
	if base == "" {
		base = "http://" + *listen
	}
	token := ""
	if *auth == "token" {
		token = newToken()
	}
	agentCard := bridge.AgentCard(card, r, base+"/invoke", token != "")
	exec := &bridge.Executor{Realm: r, Card: card, Poll: *poll, MaxWait: *waitFor}

	mux := http.NewServeMux()
	store := bridge.NewRealmStore(r, c.Address())
	handler := a2asrv.NewHandler(exec, a2asrv.WithTaskStore(store))
	mux.Handle("/invoke", requireToken(token, a2asrv.NewJSONRPCHandler(handler)))
	mux.Handle(a2asrv.WellKnownAgentCardPath, a2asrv.NewStaticAgentCardHandler(agentCard))

	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("errand-bridge: %s (%d skills) as A2A agent %q", *realm, len(card.Skills), card.Name)
	log.Printf("  agent card: %s%s", base, a2asrv.WellKnownAgentCardPath)
	log.Printf("  requester:  %s", c.Address())
	log.Printf("  realm page: %s", r.HomeURL())
	switch {
	case token != "" && *tokFile != "":
		if err := os.WriteFile(*tokFile, []byte(token+"\n"), 0o600); err != nil {
			log.Fatal(err)
		}
		log.Printf("  bearer token written to %s", *tokFile)
	case token != "":
		fmt.Fprintf(os.Stderr, "  bearer token for this run: %s\n", token)
	}
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	log.Fatal(srv.Serve(ln))
}

var _ a2asrv.AgentExecutor = (*bridge.Executor)(nil)

func requireToken(token string, next http.Handler) http.Handler {
	if token == "" {
		return next
	}
	want := []byte("Bearer " + token)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), want) != 1 {
			http.Error(w, "missing or wrong bearer token", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func newToken() string {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		log.Fatal(err)
	}
	return hex.EncodeToString(b)
}

func defaultHome() string {
	if h := os.Getenv("GNOHOME"); h != "" {
		return h
	}
	dir, _ := os.UserConfigDir()
	return dir + "/gno"
}
